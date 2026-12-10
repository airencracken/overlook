// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type Place struct {
	Label     string  `json:"label"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

func (p *Place) UnmarshalJSON(data []byte) error {
	var position struct {
		Label     string   `json:"label"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&position); err != nil {
		return err
	}
	if position.Latitude == nil || position.Longitude == nil {
		return errors.New("place coordinates are required")
	}
	*p = Place{position.Label, *position.Latitude, *position.Longitude}
	return nil
}

func (p *Place) valid() bool {
	return p != nil && textOK(p.Label, 140, false, false) &&
		p.Latitude >= -90 && p.Latitude <= 90 && p.Longitude >= -180 && p.Longitude <= 180
}

func validateConnector(w Widget) error {
	if (!w.UsePagePlace && !w.Place.valid()) || (w.UsePagePlace && w.Place != nil) {
		return errors.New("choose or enter valid coordinates for this place")
	}
	switch w.Kind {
	case "weather":
		if w.Units != "celsius" && w.Units != "fahrenheit" {
			return errors.New("choose Celsius or Fahrenheit")
		}
	case "map":
		if w.Place != nil && math.Abs(w.Place.Latitude) > 85 {
			return errors.New("choose a latitude between -85 and 85 for the map")
		}
	case "route":
		if !w.Origin.valid() {
			return errors.New("choose or enter valid coordinates for the start of the route")
		}
		if w.Provider != "default" && w.Provider != "osm" && w.Provider != "google" {
			return errors.New("choose a directions provider")
		}
		if w.Mode != "driving" && w.Mode != "walking" && w.Mode != "bicycling" && !(w.Mode == "transit" && w.Provider != "osm") {
			return errors.New("choose a supported travel mode")
		}
	}
	return nil
}

const (
	geocodingURL    = "https://geocoding-api.open-meteo.com/v1/search"
	forecastURL     = "https://api.open-meteo.com/v1/forecast"
	forecastTTL     = 15 * time.Minute
	forecastMaxAge  = 6 * time.Hour
	forecastTimeout = 15 * time.Second
	// maxCachedForecasts bounds the forecast cache, at well under 1 KiB a
	// forecast. It used to hold 96 and dropped a random one, often still
	// fresh, once a household's widgets named more places than that.
	maxCachedForecasts = 1024
)

type forecast struct {
	Temperature float64       `json:"temperature"`
	Code        int           `json:"code"`
	Days        []forecastDay `json:"days"`
	UpdatedAt   time.Time     `json:"updatedAt"`
	Warning     string        `json:"warning,omitempty"`
}

type forecastDay struct {
	Date    string  `json:"date"`
	High    float64 `json:"high"`
	Low     float64 `json:"low"`
	Code    int     `json:"code"`
	Sunrise string  `json:"sunrise,omitempty"`
	Sunset  string  `json:"sunset,omitempty"`
}

type forecastKey struct {
	Provider  string
	Latitude  float64
	Longitude float64
	Units     string
}

type cachedForecast struct {
	Value forecast
	Until time.Time
}

type connectorStatusError int

func (status connectorStatusError) Error() string {
	return fmt.Sprintf("connector returned HTTP %d", status)
}

type connectorService struct {
	client   *http.Client
	profiles map[string]ProviderProfile
	order    []string
	mu       sync.Mutex
	cache    map[forecastKey]cachedForecast
	fetches  singleflight.Group
}

func newConnectorService(additional ...ProviderProfile) *connectorService {
	defaultProfile := ProviderProfile{openMeteo, "Open-Meteo", forecastURL, geocodingURL, "https://open-meteo.com/"}
	profiles := map[string]ProviderProfile{openMeteo: defaultProfile}
	order := []string{openMeteo}
	for _, profile := range additional {
		profiles[profile.ID] = profile
		order = append(order, profile.ID)
	}
	return &connectorService{
		cache:    make(map[forecastKey]cachedForecast),
		profiles: profiles, order: order,
		client: &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *connectorService) fetch(ctx context.Context, endpoint string, query url.Values, result any) error {
	target, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	params := target.Query()
	for key, values := range query {
		params[key] = values
	}
	target.RawQuery = params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Overlook")
	req.Header.Set("Accept", "application/json")
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return connectorStatusError(res.StatusCode)
	}
	const limit = 128 << 10
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return fmt.Errorf("read connector response: %w", err)
	}
	if len(data) > limit {
		return errors.New("connector response exceeded size limit")
	}
	return json.Unmarshal(data, result)
}

type placeMatch struct {
	Place
	TimeZone string `json:"timeZone,omitempty"`
}

func (c *connectorService) places(ctx context.Context, provider ProviderProfile, query string) ([]placeMatch, error) {
	var results struct {
		Places []struct {
			Name      string   `json:"name"`
			Region    string   `json:"admin1"`
			Country   string   `json:"country"`
			TimeZone  string   `json:"timezone"`
			Latitude  *float64 `json:"latitude"`
			Longitude *float64 `json:"longitude"`
		} `json:"results"`
	}
	if err := c.fetch(ctx, provider.PlacesURL, url.Values{"name": {query}, "count": {"6"}}, &results); err != nil {
		return nil, err
	}
	places := make([]placeMatch, 0, 6)
	seen := make(map[Place]bool)
	for _, raw := range results.Places {
		if raw.Latitude == nil || raw.Longitude == nil || !textOK(raw.Name, 100, false, false) {
			continue
		}
		parts := []string{raw.Name}
		for _, part := range []string{raw.Region, raw.Country} {
			if part != "" && !strings.EqualFold(part, parts[len(parts)-1]) {
				parts = append(parts, part)
			}
		}
		place := Place{strings.Join(parts, ", "), *raw.Latitude, *raw.Longitude}
		if place.valid() && !seen[place] {
			seen[place] = true
			match := placeMatch{Place: place}
			if validPageTimeZone(raw.TimeZone) {
				match.TimeZone = raw.TimeZone
			}
			places = append(places, match)
		}
		if len(places) == cap(places) {
			break
		}
	}
	return places, nil
}

func (c *connectorService) weather(ctx context.Context, provider ProviderProfile, place Place, units string) (forecast, error) {
	key := forecastKey{provider.ID, place.Latitude, place.Longitude, units}
	return joinFetch(ctx, &c.fetches, fmt.Sprint(key), func(ctx context.Context) (forecast, error) {
		return c.loadWeather(ctx, provider, key)
	})
}

func (c *connectorService) loadWeather(ctx context.Context, provider ProviderProfile, key forecastKey) (forecast, error) {
	c.mu.Lock()
	cached, exists := c.cache[key]
	c.mu.Unlock()
	if exists && time.Now().Before(cached.Until) {
		return cached.Value, nil
	}
	request, cancel := context.WithTimeout(ctx, forecastTimeout)
	defer cancel()
	data, err := c.fetchForecast(request, provider.ForecastURL, key)
	if request.Err() == nil && retryForecast(err) {
		data, err = c.fetchForecast(request, provider.ForecastURL, key)
	}
	now := time.Now()
	if err != nil {
		if ctx.Err() == nil && exists && now.Before(cached.Value.UpdatedAt.Add(forecastMaxAge)) {
			_, cached.Value.Warning = forecastFailure(provider.Name, err)
			return cached.Value, nil
		}
		return forecast{}, err
	}
	data.UpdatedAt = now
	c.mu.Lock()
	if _, alreadyCached := c.cache[key]; len(c.cache) >= maxCachedForecasts && !alreadyCached {
		c.makeRoom(now)
	}
	c.cache[key] = cachedForecast{Value: data, Until: now.Add(forecastTTL)}
	c.mu.Unlock()
	return data, nil
}

// makeRoom drops forecasts too old to show even as a fallback, then, while the
// cache is still full, the one that expires first. The caller holds c.mu.
func (c *connectorService) makeRoom(now time.Time) {
	for key, entry := range c.cache {
		if !now.Before(entry.Value.UpdatedAt.Add(forecastMaxAge)) {
			delete(c.cache, key)
		}
	}
	for len(c.cache) >= maxCachedForecasts {
		var victim forecastKey
		var soonest time.Time
		first := true
		for key, entry := range c.cache {
			if first || entry.Until.Before(soonest) {
				victim, soonest, first = key, entry.Until, false
			}
		}
		delete(c.cache, victim)
	}
}

func retryForecast(err error) bool {
	var status connectorStatusError
	if errors.As(err, &status) {
		switch int(status) {
		case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
	}
	var network *net.OpError
	var dns *net.DNSError
	return forecastTimedOut(err) || errors.As(err, &network) || errors.As(err, &dns) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func forecastTimedOut(err error) bool {
	var timeout net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout())
}

func forecastFailure(provider string, err error) (int, string) {
	var status connectorStatusError
	var request *url.Error
	switch {
	case forecastTimedOut(err):
		return http.StatusGatewayTimeout, provider + " took too long to respond."
	case errors.As(err, &status):
		switch int(status) {
		case http.StatusTooManyRequests:
			return http.StatusServiceUnavailable, provider + " is limiting forecast requests. Try again later."
		case http.StatusUnauthorized, http.StatusForbidden:
			return http.StatusBadGateway, provider + " denied the forecast request. Check the weather provider in Settings."
		default:
			return http.StatusBadGateway, fmt.Sprintf("%s returned HTTP %d for the forecast.", provider, status)
		}
	case errors.As(err, &request) || retryForecast(err):
		return http.StatusBadGateway, "Could not reach " + provider + "."
	default:
		return http.StatusBadGateway, provider + " returned an invalid forecast."
	}
}

func (c *connectorService) fetchForecast(ctx context.Context, endpoint string, key forecastKey) (forecast, error) {
	var data struct {
		Current struct {
			Temperature *float64 `json:"temperature_2m"`
			Code        *int     `json:"weather_code"`
		} `json:"current"`
		Daily struct {
			Dates []string        `json:"time"`
			Highs []*float64      `json:"temperature_2m_max"`
			Lows  []*float64      `json:"temperature_2m_min"`
			Codes []*int          `json:"weather_code"`
			Rise  json.RawMessage `json:"sunrise"`
			Set   json.RawMessage `json:"sunset"`
		} `json:"daily"`
	}
	query := url.Values{
		"latitude":         {strconv.FormatFloat(key.Latitude, 'f', -1, 64)},
		"longitude":        {strconv.FormatFloat(key.Longitude, 'f', -1, 64)},
		"temperature_unit": {key.Units},
		"timezone":         {"auto"},
		"forecast_days":    {"3"},
		"current":          {"temperature_2m,weather_code"},
		"daily":            {"temperature_2m_max,temperature_2m_min,weather_code,sunrise,sunset"},
	}
	err := c.fetch(ctx, endpoint, query, &data)
	var status connectorStatusError
	if errors.As(err, &status) && status == http.StatusBadRequest && key.Provider != "open-meteo" {
		// Older compatible endpoints may support the original weather fields only.
		query.Set("daily", "temperature_2m_max,temperature_2m_min,weather_code")
		err = c.fetch(ctx, endpoint, query, &data)
	}
	if err != nil {
		return forecast{}, err
	}
	if data.Current.Temperature == nil || data.Current.Code == nil {
		return forecast{}, errors.New("connector returned incomplete current conditions")
	}
	current := forecast{Temperature: *data.Current.Temperature, Code: *data.Current.Code, Days: make([]forecastDay, 0, 3)}
	d := data.Daily
	var rise, set []json.RawMessage
	_ = json.Unmarshal(d.Rise, &rise)
	_ = json.Unmarshal(d.Set, &set)
	for i := range min(len(d.Dates), len(d.Highs), len(d.Lows), len(d.Codes), 3) {
		if _, err := time.Parse(time.DateOnly, d.Dates[i]); err == nil && d.Highs[i] != nil && d.Lows[i] != nil && d.Codes[i] != nil {
			current.Days = append(current.Days, forecastDay{
				Date: d.Dates[i], High: *d.Highs[i], Low: *d.Lows[i], Code: *d.Codes[i],
				Sunrise: forecastSunTime(rise, i, d.Dates[i]), Sunset: forecastSunTime(set, i, d.Dates[i]),
			})
		}
	}
	return current, nil
}

func forecastSunTime(times []json.RawMessage, index int, date string) string {
	var clock string
	if index >= len(times) || json.Unmarshal(times[index], &clock) != nil {
		return ""
	}
	stamp, err := time.Parse("2006-01-02T15:04", clock)
	if err != nil || stamp.Format(time.DateOnly) != date {
		return ""
	}
	return stamp.Format("15:04")
}
