// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPageContextPersistsAndRejectsInvalidChanges(t *testing.T) {
	dir := t.TempDir()
	settings, err := OpenSettings(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = settings.Close() })
	s, err := settings.Owner(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	data := s.Snapshot()
	data.Pages[0].Place = &Place{"Tokyo", 35.68, 139.69}
	data.Pages[0].TimeZone = "Asia/Tokyo"
	data.Pages[0].Widgets = append(data.Pages[0].Widgets, Widget{ID: "forecast", Kind: "weather", Title: "Forecast", UsePagePlace: true, Units: "celsius"})
	if _, err := s.Save(data); err != nil {
		t.Fatal(err)
	}
	before, err := s.load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []func(*Page){
		func(p *Page) { p.TimeZone = "Local" },
		func(p *Page) { p.TimeZone = "../../etc/passwd" },
		func(p *Page) { p.TimeZone = "\x1b" },
		func(p *Page) { p.Place.Latitude = 91 },
		func(p *Page) { p.Widgets[len(p.Widgets)-1].Place = &Place{"Conflicting", 0, 0} },
		func(p *Page) { p.Widgets[0].UsePagePlace = true },
	} {
		state := s.Snapshot()
		invalid(&state.Pages[0])
		if _, err := s.Save(state); err == nil {
			t.Fatal("invalid page context saved")
		}
		if done, err := s.load(t.Context()); err != nil || !bytes.Equal(before, done) {
			t.Fatal("failed save changed persisted state", err)
		}
	}
	restart, err := OpenSettings(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restart.Close() })
	reopened, err := restart.Owner(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p := reopened.Snapshot().Pages[0]
	if p.TimeZone != "Asia/Tokyo" || p.Place.Label != "Tokyo" || !p.Widgets[len(p.Widgets)-1].UsePagePlace ||
		p.Widgets[len(p.Widgets)-1].Place != nil {
		t.Fatal("page defaults did not round-trip separately from the widgets", p)
	}
}

func TestPageContextControlsDatesAndKeepsOverrides(t *testing.T) {
	page := Page{TimeZone: "Asia/Tokyo"}
	now := time.Date(2026, 12, 13, 16, 50, 0, 0, time.UTC)
	service := &Service{}
	view := func(kind string, w Widget) any {
		w.Kind = kind
		return service.readWidget(t.Context(), viewer{}, Dashboard{}, page, w, now).Data
	}
	if d := view("calendar", Widget{}).(dateData); d.Today != "2026-12-14" {
		t.Fatal("calendar ignored day boundary", d)
	}
	if d := view("countdown", Widget{Date: "2026-12-14"}).(dateData); *d.DaysRemaining != 0 {
		t.Fatal("countdown ignored day boundary", d)
	}
	base := view("clock", Widget{}).(clockData)
	if len(base.Clocks) != 1 || base.Clocks[0].Zone != page.TimeZone || base.Clocks[0].Time.Hour() != 1 {
		t.Fatal("clock ignored the page timezone", base)
	}
	override := view("clock", Widget{Zones: []string{"UTC", "America/Los_Angeles"}}).(clockData)
	if len(override.Clocks) != 2 || override.Clocks[0].Zone != "UTC" || override.Clocks[0].Time.Hour() != 16 {
		t.Fatal("page context replaced explicit clock zones", override)
	}
	if agenda := view("agenda", Widget{}).(agendaData); agenda.Today != "2026-12-14" || agenda.TimeZone != page.TimeZone {
		t.Fatal("agenda ignored page timezone", agenda)
	}
	if agenda := view("agenda", Widget{TimeZone: "UTC"}).(agendaData); agenda.Today != "2026-12-13" {
		t.Fatal("agenda lost an explicit timezone", agenda)
	}
}

func TestPageContextReachesWidgetRoutesAndSharesWeatherCache(t *testing.T) {
	store := terminalStore(t, "local")
	data := store.Snapshot()
	data.Pages = append(data.Pages, Page{ID: "trip", Name: "Trip", Columns: 2, TimeZone: "Asia/Tokyo", Place: &Place{"Tokyo", 35.68, 139.69}, Widgets: []Widget{
		{ID: "trip-forecast", Kind: "weather", Title: "Trip forecast", UsePagePlace: true, Units: "celsius"},
		{ID: "trip-clock", Kind: "clock", Title: "Trip clock"},
		{ID: "trip-map", Kind: "map", Title: "Trip map", UsePagePlace: true},
		{ID: "trip-route", Kind: "route", Title: "Airport", UsePagePlace: true, Origin: &Place{"Airport", 35.54, 139.78}, Provider: "default", Mode: "driving"},
		{ID: "other-forecast", Kind: "weather", Title: "Weather back home", Place: &Place{"Home", 1.3, 103.8}, Units: "celsius"},
	}})
	if _, err := store.Save(data); err != nil {
		t.Fatal(err)
	}
	var seen []string
	connectors := newConnectorService()
	connectors.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		seen = append(seen, req.URL.Query().Get("latitude"))
		return forecastResponse(req, http.StatusOK, exampleForecast), nil
	})
	service := newHandler(store, Config{}, connectors)
	request := func(path string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		service.ServeHTTP(response, httptest.NewRequest("GET", "http://localhost"+path, nil))
		return response
	}
	for _, tc := range []struct{ path, expected string }{
		{"/api/weather/trip-forecast", `"temperature":12.5`},
		{"/terminal/widgets/trip-forecast?format=json", `"place":"Tokyo"`},
		{"/terminal/widgets/trip-clock?format=text", "Asia/Tokyo"},
		{"/terminal/widgets/trip-map?format=json", `"label":"Tokyo"`},
		{"/terminal/widgets/trip-route?format=json", `"origin":{"label":"Airport"`},
		{"/terminal/widgets/other-forecast?format=json", `"place":"Home"`},
		{"/terminal/pages/trip?format=text", "Tokyo"},
	} {
		got := request(tc.path)
		if got.Code != 200 || !strings.Contains(got.Body.String(), tc.expected) {
			t.Fatalf("%s: got %d %s", tc.path, got.Code, got.Body)
		}
	}
	if fmt.Sprint(seen) != "[35.68 1.3]" {
		t.Fatal("weather requests did not share cache or resolve explicit overrides", seen)
	}
	cleared := store.Snapshot()
	cleared.Pages[2].Place = nil
	if _, err := store.Save(cleared); err != nil {
		t.Fatal(err)
	}
	got := request("/api/weather/trip-forecast")
	if got.Code != 422 || !strings.Contains(got.Body.String(), "Choose a location in Page settings.") {
		t.Fatal("removing the page location did not leave a recoverable widget", got.Code, got.Body)
	}
}
