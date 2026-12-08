// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const exampleForecast = `{"current":{"temperature_2m":12.5,"weather_code":2},"daily":{"time":["2026-12-01","2026-12-02","2026-12-03"],"temperature_2m_max":[18,19,null],"temperature_2m_min":[10,12,8],"weather_code":[2,61,3],"sunrise":["2026-12-01T07:01",null,"2026-12-03T07:03"],"sunset":["2026-12-01T16:49",2,"2026-12-03T16:49"]}}`

func TestPlaceAndConnectorValidation(t *testing.T) {
	valid := Place{"Singapore", 1.2897, 103.8501}
	for _, invalid := range []string{
		`{"label":"Zero","longitude":0}`,
		`{"label":"Zero","latitude":0,"longitude":null}`,
		`{"label":"Zero","latitude":0,"longitude":0,"url":"http://localhost"}`,
	} {
		var place Place
		if err := json.Unmarshal([]byte(invalid), &place); err == nil {
			t.Errorf("accepted invalid place %s", invalid)
		}
	}
	var zero Place
	if err := json.Unmarshal([]byte(`{"label":"At sea","latitude":0,"longitude":0}`), &zero); err != nil || !zero.valid() {
		t.Fatalf("zero coordinates should be valid: %v", err)
	}
	for _, lat := range []float64{-90.1, 90.1, math.NaN(), math.Inf(1)} {
		p := Place{"Anywhere", lat, 0}
		if p.valid() {
			t.Errorf("accepted invalid latitude %v", lat)
		}
	}
	for _, lon := range []float64{-180.1, 180.1, math.NaN(), math.Inf(1)} {
		p := Place{"Anywhere", 0, lon}
		if p.valid() {
			t.Errorf("accepted invalid longitude %v", lon)
		}
	}
	for _, test := range []struct {
		name   string
		widget Widget
		valid  bool
	}{
		{"weather", Widget{Kind: "weather", Place: &valid, Units: "fahrenheit"}, true},
		{"no units", Widget{Kind: "weather", Place: &valid}, false},
		{"no place", Widget{Kind: "weather", Units: "celsius"}, false},
		{"map", Widget{Kind: "map", Place: &valid}, true},
		{"map near pole", Widget{Kind: "map", Place: &Place{"North Pole", 90, 0}}, false},
		{"walk", Widget{Kind: "route", Place: &valid, Origin: &zero, Provider: "osm", Mode: "walking"}, true},
		{"unknown provider", Widget{Kind: "route", Place: &valid, Origin: &zero, Provider: "other", Mode: "walking"}, false},
		{"transit", Widget{Kind: "route", Place: &valid, Origin: &zero, Provider: "google", Mode: "transit"}, true},
		{"transit without support", Widget{Kind: "route", Place: &valid, Origin: &zero, Provider: "osm", Mode: "transit"}, false},
		{"invalid mode", Widget{Kind: "route", Place: &valid, Origin: &zero, Provider: "google", Mode: "swimming"}, false},
		{"missing origin", Widget{Kind: "route", Place: &valid, Provider: "osm", Mode: "driving"}, false},
		{"leap day", Widget{Kind: "countdown", Date: "2028-02-29"}, true},
		{"invalid day", Widget{Kind: "countdown", Date: "2027-02-29"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := validateWidget(test.widget); (err == nil) != test.valid {
				t.Fatalf("valid=%t, got %v", test.valid, err)
			}
		})
	}
	state := initial(nil)
	state.Palette = "neon"
	if err := validate(state); err == nil {
		t.Fatal("accepted a palette outside Comfylib")
	}
	state.Palette = "slate"
	if err := validate(state); err != nil {
		t.Fatal(err)
	}
}

func TestConnectorRoutesAndCache(t *testing.T) {
	store, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	data := store.Snapshot()
	data.Pages[0].Widgets = append(data.Pages[0].Widgets, Widget{
		ID: "weather", Kind: "weather", Title: "Forecast", Place: &Place{"Singapore", 1.2897, 103.8501}, Units: "celsius",
	})
	if _, err := store.Save(data); err != nil {
		t.Fatal(err)
	}
	var forecasts, searches int
	connectors := newConnectorService()
	connectors.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Hostname() {
		case "api.open-meteo.com":
			forecasts++
			if got := r.URL.Query().Get("daily"); !strings.Contains(got, "sunrise,sunset") {
				t.Error("weather query did not request daylight information", got)
			}
			expected := map[string]string{"latitude": "1.2897", "longitude": "103.8501", "temperature_unit": "celsius", "forecast_days": "3", "timezone": "auto"}
			for key, value := range expected {
				if actual := r.URL.Query().Get(key); actual != value {
					t.Errorf("forecast query %s=%q, want %q", key, actual, value)
				}
			}
			body = exampleForecast
		case "geocoding-api.open-meteo.com":
			searches++
			if query := r.URL.Query(); query.Get("name") != "Paris & Lyon" || query.Get("count") != "6" || len(query) != 2 {
				t.Errorf("unexpected geocoding query %v", query)
			}
			body = `{"results":[{"name":"Paris","admin1":"Île-de-France","country":"France","latitude":48.85,"longitude":2.35},{"name":"Missing longitude","latitude":2}]}`
		default:
			t.Fatalf("unexpected connector host %q", r.URL.Host)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	handler := newHandler(store, Config{Password: "test password"}, connectors)
	for _, route := range []struct {
		path, expected string
		password       bool
		code           int
	}{
		{"/", `data-palette="sage"`, true, 200},
		{"/api/weather/weather", `"temperature":12.5`, true, 200},
		{"/api/weather/weather?latitude=90", `"days":`, true, 200},
		{"/api/weather/clock", "Weather widget not found", true, 404},
		{"/api/weather/weather", "Sign in", false, 401},
		{"/api/places?q=P", "Enter a city", true, 400},
		{"/api/places?q=%00x", "Enter a city", true, 400},
		{"/api/places?q=Paris+%26+Lyon", "Paris, Île-de-France, France", true, 200},
		{"/api/places?q=Paris+%26+Lyon", "Sign in", false, 401},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://localhost"+route.path, nil)
		if route.password {
			req.SetBasicAuth("owner", "test password")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != route.code || !strings.Contains(response.Body.String(), route.expected) {
			t.Fatalf("%s: got %d %s, want %d containing %q", route.path, response.Code, response.Body, route.code, route.expected)
		}
		if route.path == "/api/weather/weather" && route.code == 200 {
			var result forecast
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.Days) != 2 {
				t.Fatalf("bad forecast payload %+v, %v", result, err)
			}
			if result.Days[0].Sunrise != "07:01" || result.Days[0].Sunset != "16:49" || result.Days[1].Sunrise != "" || result.Days[1].Sunset != "" {
				t.Fatal("invalid or missing provider daylight values changed the forecast", result.Days)
			}
			terminal := widgetLines(widgetData{Data: weatherData{forecast: result}})
			if !strings.Contains(terminal, "Sunrise 07:01 local") || !strings.Contains(terminal, "Sunset  16:49 local") {
				t.Fatal("terminal lost the normalized forecast times", terminal)
			}
		}
	}
	if forecasts != 1 || searches != 1 {
		t.Fatalf("got %d forecast requests and %d searches, want one of each", forecasts, searches)
	}
}

func TestForecastProviderFailures(t *testing.T) {
	connectors := newConnectorService()
	for _, data := range []struct {
		status int
		body   string
	}{
		{302, ""}, {429, "{}"}, {200, `{}`}, {200, `{"current":{"temperature_2m":null,"weather_code":0}}`},
		{200, strings.Repeat("z", 131073)},
	} {
		connectors.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: data.status, Body: io.NopCloser(strings.NewReader(data.body)), Request: r}, nil
		})
		if _, err := connectors.weather(context.Background(), connectors.provider(""), Place{"Town", 0, 0}, "celsius"); err == nil {
			t.Fatalf("expected provider failure for status %d, body size %d", data.status, len(data.body))
		}
	}
}

func TestForecastRetries(t *testing.T) {
	for _, test := range []struct {
		name    string
		status  int
		failure error
		retry   bool
	}{
		{"timeout", 0, context.DeadlineExceeded, true},
		{"connection reset", 0, io.ErrUnexpectedEOF, true},
		{"unavailable", http.StatusServiceUnavailable, nil, true},
		{"rate limit", http.StatusTooManyRequests, nil, false},
		{"access denied", http.StatusForbidden, nil, false},
		{"invalid forecast", http.StatusOK, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			connectors := newConnectorService()
			requests := 0
			connectors.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				if requests > 1 {
					return forecastResponse(r, http.StatusOK, exampleForecast), nil
				}
				if test.failure != nil {
					return nil, test.failure
				}
				return forecastResponse(r, test.status, `{}`), nil
			})
			data, err := connectors.weather(context.Background(), connectors.provider(""), Place{"Town", 0, 0}, "celsius")
			if test.retry {
				if err != nil || requests != 2 || data.Temperature != 12.5 || data.UpdatedAt.IsZero() || data.Warning != "" {
					t.Fatalf("retry failed after %d requests: %+v, %v", requests, data, err)
				}
			} else if err == nil || requests != 1 {
				t.Fatalf("expected failure without retry, got %d requests and %v", requests, err)
			}
		})
	}
}

func forecastResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func TestForecastFailureContract(t *testing.T) {
	store, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	dashboard := store.Snapshot()
	place := Place{"Public fixture", 1.2897, 103.8501}
	dashboard.Pages[0].Widgets = append(dashboard.Pages[0].Widgets, Widget{
		ID: "weather", Kind: "weather", Title: "Forecast", Place: &place, Units: "fahrenheit",
	})
	if _, err := store.Save(dashboard); err != nil {
		t.Fatal(err)
	}
	connectors := newConnectorService()
	status := http.StatusOK
	body := exampleForecast
	timeout := false
	connectors.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if timeout {
			return nil, context.DeadlineExceeded
		}
		return forecastResponse(r, status, body), nil
	})
	handler := newHandler(store, Config{Password: "test password"}, connectors)
	request := func(wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost/api/weather/weather", nil)
		req.SetBasicAuth("owner", "test password")
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, req)
		if result.Code != wantStatus || result.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("forecast returned %d %q, expected %d JSON", result.Code, result.Body, wantStatus)
		}
		return result
	}
	var fresh forecast
	if err := json.Unmarshal(request(http.StatusOK).Body.Bytes(), &fresh); err != nil || fresh.UpdatedAt.IsZero() || fresh.Warning != "" {
		t.Fatalf("unexpected fresh forecast: %+v, %v", fresh, err)
	}
	key := forecastKey{openMeteo, place.Latitude, place.Longitude, "fahrenheit"}
	expired := connectors.cache[key]
	expired.Until = time.Now().Add(-time.Minute)
	connectors.cache[key] = expired
	status, body = http.StatusBadGateway, `{"reason":"private-key=secret; latitude=1.2897"}`
	var stale forecast
	result := request(http.StatusOK)
	if err := json.Unmarshal(result.Body.Bytes(), &stale); err != nil || !stale.UpdatedAt.Equal(fresh.UpdatedAt) ||
		stale.Temperature != fresh.Temperature || len(stale.Days) != len(fresh.Days) || stale.Warning != "Open-Meteo returned HTTP 502 for the forecast." {
		t.Fatalf("unexpected stale forecast: %+v, %v", stale, err)
	}
	if strings.Contains(result.Body.String(), "secret") || connectors.cache[key].Value.Warning != "" {
		t.Fatal("stale response exposed provider details or changed the cached forecast")
	}
	status, body = http.StatusOK, strings.Replace(exampleForecast, "12.5", "19.5", 1)
	var refreshed forecast
	if err := json.Unmarshal(request(http.StatusOK).Body.Bytes(), &refreshed); err != nil || refreshed.Warning != "" || refreshed.Temperature != 19.5 {
		t.Fatalf("unexpected recovered forecast: %+v, %v", refreshed, err)
	}
	for _, test := range []struct {
		status, responseStatus int
		timeout                bool
		message                string
	}{
		{0, http.StatusGatewayTimeout, true, "Open-Meteo took too long to respond."},
		{429, http.StatusServiceUnavailable, false, "Open-Meteo is limiting forecast requests. Try again later."},
		{403, http.StatusBadGateway, false, "Open-Meteo denied the forecast request. Check the weather provider in Settings."},
		{200, http.StatusBadGateway, false, "Open-Meteo returned an invalid forecast."},
	} {
		expired.Value.UpdatedAt = time.Now().Add(-forecastMaxAge - time.Minute)
		connectors.cache[key] = expired
		status, timeout, body = test.status, test.timeout, `{"reason":"https://upstream.example/?key=secret"}`
		var response map[string]string
		result := request(test.responseStatus)
		if err := json.Unmarshal(result.Body.Bytes(), &response); err != nil || len(response) != 1 || response["error"] != test.message {
			t.Fatalf("unexpected failure response %s: %v", result.Body, err)
		}
	}
}

func TestClockTimeZonesAndFormat(t *testing.T) {
	for _, clock := range []Widget{
		{TimeZone: "Asia/Tokyo"},
		{Zones: []string{"local", "Europe/Helsinki", "UTC"}, TimeFormat: "24"},
		{TimeFormat: "12"},
	} {
		if err := validateClock(clock); err != nil {
			t.Errorf("valid clock settings were rejected: %v", err)
		}
	}
	for _, clock := range []Widget{
		{Zones: []string{"UTC", "UTC"}},
		{Zones: []string{"../../etc/passwd"}},
		{Zones: []string{""}},
		{Zones: []string{"UTC"}, TimeZone: "Asia/Tokyo"},
		{Zones: make([]string, 9)},
		{TimeFormat: "25"},
	} {
		if err := validateClock(clock); err == nil {
			t.Error("invalid clock settings were accepted")
		}
	}
}
