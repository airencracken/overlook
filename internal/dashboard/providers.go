// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const openMeteo = "open-meteo"
const providerOff = "off"

type ProviderPreferences struct {
	Weather  string `json:"weather,omitempty"`
	Places   string `json:"places,omitempty"`
	Map      string `json:"map,omitempty"`
	MapURL   string `json:"mapUrl,omitempty"`
	Route    string `json:"route,omitempty"`
	RouteURL string `json:"routeUrl,omitempty"`
}

type ProviderProfile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ForecastURL string `json:"forecastUrl,omitempty"`
	PlacesURL   string `json:"placesUrl,omitempty"`
	SiteURL     string `json:"siteUrl,omitempty"`
}

type providerChoice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Weather bool   `json:"weather"`
	Places  bool   `json:"places"`
	SiteURL string `json:"siteUrl,omitempty"`
}

func (p ProviderPreferences) validate() error {
	for _, selection := range []string{p.Weather, p.Places} {
		if selection != "" && !idPattern.MatchString(selection) {
			return errors.New("choose a valid weather or place search provider")
		}
	}
	if !mapProvider(p.Map) || !mapProvider(p.Route) {
		return errors.New("choose a map and directions provider")
	}
	if p.Map == "custom" || p.MapURL != "" {
		if !providerTemplate(p.MapURL, []string{"latitude", "longitude"}, nil) {
			return errors.New("use an HTTPS map address containing {latitude} and {longitude}")
		}
	}
	if p.Route == "custom" || p.RouteURL != "" {
		if !providerTemplate(p.RouteURL, []string{"origin", "destination"}, []string{"mode"}) {
			return errors.New("use an HTTPS directions address containing {origin} and {destination}")
		}
	}
	return nil
}

func mapProvider(s string) bool {
	return s == "" || s == "osm" || s == "google" || s == "custom" || s == providerOff
}

func providerTemplate(raw string, required, optional []string) bool {
	const scheme = "https://"
	if len(raw) > 2048 || !strings.HasPrefix(raw, scheme) {
		return false
	}
	address := strings.TrimPrefix(raw, scheme)
	endOfAuthority := strings.IndexAny(address, "/?#")
	if endOfAuthority < 1 || strings.ContainsAny(address[:endOfAuthority], "{}") {
		return false
	}
	for _, variable := range required {
		token := "{" + variable + "}"
		if !strings.Contains(raw, token) {
			return false
		}
		raw = strings.ReplaceAll(raw, token, "value")
	}
	for _, variable := range optional {
		raw = strings.ReplaceAll(raw, "{"+variable+"}", "value")
	}
	if strings.ContainsAny(raw, "{}") {
		return false
	}
	_, err := webURL(raw)
	return err == nil
}

// ReadProviderProfiles loads trusted operator configuration. The browser gets
// provider choices and attribution links, while service endpoints stay on the
// server. Operators may point the API endpoints at their own local services.
func ReadProviderProfiles(path string) ([]ProviderProfile, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	const maxBytes = 64 << 10
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxBytes {
		return nil, errors.New("the provider file must be private, regular, and at most 64 KiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var profiles []ProviderProfile
	decoder := json.NewDecoder(io.LimitReader(file, maxBytes+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&profiles); err != nil || len(profiles) > 32 || profiles == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("provide a JSON list with up to 32 connector profiles")
	}
	ids := map[string]bool{openMeteo: true, providerOff: true}
	for i, profile := range profiles {
		if !idPattern.MatchString(profile.ID) || ids[profile.ID] || !textOK(profile.Name, 64, false, false) ||
			(profile.ForecastURL == "" && profile.PlacesURL == "") {
			return nil, fmt.Errorf("invalid or duplicate provider at position %d", i+1)
		}
		for _, address := range []string{profile.ForecastURL, profile.PlacesURL, profile.SiteURL} {
			if address == "" {
				continue
			}
			parsed, err := webURL(address)
			if err != nil || parsed.Fragment != "" {
				return nil, fmt.Errorf("invalid provider address at position %d", i+1)
			}
		}
		ids[profile.ID] = true
	}
	return profiles, nil
}

func (c *connectorService) publicChoices() []providerChoice {
	choices := make([]providerChoice, 0, len(c.order))
	for _, id := range c.order {
		profile := c.profiles[id]
		choices = append(choices, providerChoice{profile.ID, profile.Name, profile.ForecastURL != "", profile.PlacesURL != "", profile.SiteURL})
	}
	return choices
}

func (c *connectorService) provider(id string) ProviderProfile {
	if id == "" {
		id = openMeteo
	}
	return c.profiles[id]
}
