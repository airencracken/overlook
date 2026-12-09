// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPageTemplateExportsOnlyLayoutAndWidgetKinds(t *testing.T) {
	store := terminalStore(t, "private thoughts")
	data := store.Snapshot()
	page := &data.Pages[0]
	page.Name, page.Columns = "Secret page title", 4
	page.Widgets = append(page.Widgets,
		Widget{ID: "feed1", Kind: "feed", Title: "Private newsletter", FeedURL: "https://example.test/feed?private-key=private"},
		Widget{ID: "agenda1", Kind: "agenda", Title: "Private agenda", Calendars: []string{"cal-secret"},
			Events: []AgendaEvent{{Date: "2030-01-02", Label: "Doctor visit"}}, Wide: true},
	)
	if _, err := store.Save(data); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, Config{Password: "fixture password"})
	request := func(route string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "https://overlook.example"+route, nil)
		if auth {
			r.SetBasicAuth("owner", "fixture password")
		}
		w := httptest.NewRecorder()
		service.ServeHTTP(w, r)
		return w
	}
	const route = "/api/pages/home/template"
	if w := request(route, false); w.Code != 401 {
		t.Fatal("page template exported without login")
	}
	if w := request("/api/pages/unknown/template", true); w.Code != 404 {
		t.Fatal("unknown page template was not rejected")
	}
	w := request(route, true)
	var result pageTemplate
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Version != 1 || result.Columns != 4 ||
		result.Widgets[len(result.Widgets)-1] != (templateWidget{"agenda", true}) {
		t.Fatalf("template lost layout: %d %s", w.Code, w.Body)
	}
	for _, text := range []string{"Secret page title", "private thoughts", "Private newsletter", "private-key", "cal-secret", "Doctor visit", "feed1"} {
		if strings.Contains(w.Body.String(), text) {
			t.Fatalf("shareable template contained %q", text)
		}
	}
	widget := Widget{ID: "weather-slot", Kind: "weather", Title: "Weather", NeedsSetup: true}
	if err := validateWidget(widget); err != nil {
		t.Fatal(err)
	}
	view := service.readWidget(t.Context(), viewer{Store: store}, data, data.Pages[0], widget, time.Now())
	if view.Data != nil || view.Error == "" {
		t.Fatal("empty weather slot tried to load data")
	}
	widget.Kind = "unknown"
	if err := validateWidget(widget); err == nil {
		t.Fatal("a template introduced a widget kind the dashboard cannot edit")
	}
}
