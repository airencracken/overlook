// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderTemplatesAndPreferences(t *testing.T) {
	for _, invalid := range []ProviderPreferences{
		{Weather: "https://example.net/"}, {Places: "../example"}, {Map: "wrong"}, {Route: "wrong"},
		{Map: "custom", MapURL: "http://maps.example/?x={latitude}&y={longitude}"},
		{Map: "custom", MapURL: "https://{latitude}.maps.example/?y={longitude}"},
		{Map: "custom", MapURL: "https://person@maps.example/?x={latitude}&y={longitude}"},
		{Map: "custom", MapURL: "https://maps.example/?x={latitude}&y={longitude}&bad={extra}"},
		{Map: "custom", MapURL: "https://maps.example/?x={latitude}"},
		{Route: "custom", RouteURL: "javascript:{origin}+{destination}"},
		{Route: "custom", RouteURL: "https://routes.example/?from={origin}"},
	} {
		if err := invalid.validate(); err == nil {
			t.Errorf("accepted invalid preferences %#v", invalid)
		}
	}
	for _, valid := range []ProviderPreferences{
		{}, {Weather: "office-weather", Places: "off", Map: "google", Route: "osm"},
		{Map: "off", MapURL: "https://maps.example/#13/{latitude}/{longitude}"},
		{Map: "custom", MapURL: "https://maps.example/?x={latitude}&y={longitude}"},
		{Route: "custom", RouteURL: "https://routes.example/?from={origin}&to={destination}&travel={mode}"},
	} {
		if err := valid.validate(); err != nil {
			t.Errorf("valid preferences %#v failed: %v", valid, err)
		}
	}
}

func TestReadProviderProfiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "providers.json")
	for _, test := range []struct {
		content string
		mode    os.FileMode
		valid   bool
	}{
		{`[]`, 0600, true},
		{`[{"id":"local","name":"Local","forecastUrl":"http://127.0.0.1:3000/forecast?name=fixture"}]`, 0600, true},
		{`[{"id":"local","name":"Local","placesUrl":"http://places.example/"}]`, 0644, false},
		{`[{"id":"open-meteo","name":"Shadowed","forecastUrl":"http://weather.example/"}]`, 0600, false},
		{`[{"id":"off","name":"Off","forecastUrl":"http://weather.example/"}]`, 0600, false},
		{`[{"id":"local","name":"Local","forecastUrl":"file:///etc/passwd"}]`, 0600, false},
		{`[{"id":"local","name":"Local","forecastUrl":"https://name:password@weather.example/"}]`, 0600, false},
		{`[{"id":"local","name":"Local","placesUrl":"https://places.example/#fragment"}]`, 0600, false},
		{`[{"id":"local","name":"Local","unknown":"https://places.example/"}]`, 0600, false},
		{`[{"id":"local","name":"Local"}]`, 0600, false},
		{`[] []`, 0600, false},
	} {
		if err := os.WriteFile(file, []byte(test.content), test.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, test.mode); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadProviderProfiles(file); (err == nil) != test.valid {
			t.Errorf("expected valid=%t for %s at %o, got %v", test.valid, test.content, test.mode, err)
		}
	}
}

func TestProviderSelectionAndSecrets(t *testing.T) {
	store, err := openTestDashboard(t, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	data := store.Snapshot()
	data.Pages[0].Widgets = append(data.Pages[0].Widgets, Widget{
		ID: "weather", Kind: "weather", Title: "Weather", Place: &Place{"Anywhere", 0, 0}, Units: "celsius",
	})
	if _, err := store.Save(data); err != nil {
		t.Fatal(err)
	}
	connectors := newConnectorService(ProviderProfile{
		ID: "my-backend", Name: "My backend", ForecastURL: "http://127.0.0.1:3000/forecast?apikey=fixture-only",
		PlacesURL: "http://127.0.0.1:3000/places?apikey=fixture-only", SiteURL: "https://weather.example/credits",
	})
	calls := map[string]int{}
	connectors.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls[r.URL.Path]++
		body := exampleForecast
		if r.URL.Hostname() == "127.0.0.1" {
			if r.URL.Query().Get("apikey") != "fixture-only" {
				t.Fatal("operator's fixed endpoint parameters were discarded")
			}
			body = strings.Replace(exampleForecast, "12.5", "19.5", 1)
		}
		if r.URL.Path == "/places" {
			if r.URL.Query().Get("name") != "Singapore & Johor" {
				t.Fatal("geocoding query was not encoded as data")
			}
			body = `{"results":[{"name":"Singapore","latitude":1.28,"longitude":103.85}]}`
		}
		return &http.Response{StatusCode: 200, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	handler := newHandler(store, Config{}, connectors)
	do := func(method, path, payload string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(payload))
		req.Header.Set("X-Dashboard-Request", "1")
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != code {
			t.Fatalf("%s %s got %d, want %d (%s)", method, path, response.Code, code, response.Body)
		}
		return response.Body.String()
	}
	setProviders := func(prefs ProviderPreferences) {
		t.Helper()
		updated := store.Snapshot()
		updated.Providers = prefs
		encoded, err := json.Marshal(updated)
		if err != nil {
			t.Fatal(err)
		}
		do("PUT", "/api/dashboard", string(encoded), 200)
	}
	choices := do("GET", "/api/providers", "", 200)
	for _, hidden := range []string{"fixture-only", "127.0.0.1", "forecastUrl", "placesUrl"} {
		if strings.Contains(choices, hidden) {
			t.Fatal("provider catalog exposed private endpoint configuration")
		}
	}
	if !strings.Contains(choices, `"id":"my-backend"`) || !strings.Contains(choices, "https://weather.example/credits") {
		t.Fatal("provider catalog omitted the custom choice or its public attribution")
	}
	forecastPath := "/api/weather/weather?provider=my-backend"
	if want := do("GET", forecastPath, "", 200); !strings.Contains(want, `"temperature":12.5`) {
		t.Fatal("the request can override the saved weather provider")
	}
	setProviders(ProviderPreferences{Weather: "my-backend", Places: "my-backend"})
	for range 2 {
		if want := do("GET", forecastPath, "", 200); !strings.Contains(want, `"temperature":19.5`) {
			t.Fatal("weather provider switch reused the previous provider's cache")
		}
	}
	if want := do("GET", "/api/places?q=Singapore+%26+Johor", "", 200); !strings.Contains(want, "Singapore") {
		t.Fatal("custom place provider was not used")
	}
	if backup := do("GET", "/api/export", "", 200); !strings.Contains(backup, `"weather":"my-backend"`) || strings.Contains(backup, "fixture-only") {
		t.Fatal("backup should contain the selected provider ID without its secret details")
	}
	for _, unavailable := range []string{"off", "missing-profile"} {
		setProviders(ProviderPreferences{Weather: unavailable, Places: unavailable})
		do("GET", forecastPath, "", 503)
		do("GET", "/api/places?q=Singapore", "", 503)
	}
	if len(calls) != 3 || calls["/v1/forecast"] != 1 || calls["/forecast"] != 1 || calls["/places"] != 1 {
		t.Fatalf("unexpected outbound calls: %+v", calls)
	}
}

func FuzzProviderTemplateKeepsTheHostFixed(f *testing.F) {
	f.Add("https://map.example/?lat={latitude}&lon={longitude}")
	f.Add("https://{latitude}.map.example/{longitude}")
	f.Fuzz(func(t *testing.T, template string) {
		if !providerTemplate(template, []string{"latitude", "longitude"}, nil) {
			return
		}
		filled := strings.NewReplacer("{latitude}", "-1.25", "{longitude}", "23.7").Replace(template)
		original, originalErr := url.Parse(template)
		parsed, err := url.Parse(filled)
		if originalErr != nil || err != nil || parsed.Scheme != "https" || parsed.User != nil || original.Host != parsed.Host {
			t.Fatalf("accepted a template with a mutable or invalid authority: %q", template)
		}
	})
}
