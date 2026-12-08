// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestHeadlineAndAgendaWidgetRoutes(t *testing.T) {
	const (
		a       = "https://example.org/a"
		b       = "https://example.org/b"
		missing = "https://example.org/unavailable"
	)
	owner := terminalStore(t, "owner bookmark")
	guest := terminalStore(t, "guest bookmark")
	for _, fixture := range []struct {
		store   *Store
		widgets []Widget
	}{
		{owner, []Widget{
			{ID: "digest", Kind: "headlines", Title: "Morning", Limit: 3, Links: []Link{{"Library", a}, {"Club", b}, {"Offline", missing}}},
			{ID: "single", Kind: "feed", Title: "Library", FeedURL: a},
			{ID: "agenda", Kind: "agenda", Title: "Dates", Events: []AgendaEvent{{Label: "Owner appointment", Date: "2098-12-27"}}},
			{ID: "photo", Kind: "photo", Title: "Gift", Photo: &Photo{ImageURL: "https://image.example/gift.jpg", Description: "An owner-only photo"}},
		}},
		{guest, []Widget{{ID: "digest", Kind: "headlines", Title: "Guest links", Limit: 1, Links: []Link{{"Guest", b}}}}},
	} {
		state := fixture.store.Snapshot()
		state.Pages[0].Widgets = append(state.Pages[0].Widgets, fixture.widgets...)
		if _, err := fixture.store.Save(state); err != nil {
			t.Fatal(err)
		}
	}

	accounts := &Accounts{
		users:    map[string]account{"owner": {store: owner}, "guest": {store: guest}},
		sessions: make(map[string]accountSession),
	}
	service := NewService(owner, Config{Accounts: accounts})
	calls := make(map[string]int)
	var mu sync.Mutex
	service.feeds.client.Transport = transportFunc(func(request *http.Request) (*http.Response, error) {
		if request.Header.Get("Authorization") != "" || request.Header.Get("Cookie") != "" {
			t.Error("publisher request forwarded account credentials")
		}
		address := request.URL.String()
		mu.Lock()
		calls[address]++
		mu.Unlock()
		var items string
		code := http.StatusOK
		switch address {
		case a:
			items = `<item><title>Library story</title><link>/shared</link></item><item><title>Second story</title><link>/second</link></item>`
		case b:
			items = `<item><title>Club story</title><link>/club</link></item><item><title>Duplicate</title><link>/shared#part</link></item>`
		case missing:
			code = http.StatusServiceUnavailable
		default:
			return nil, fmt.Errorf("unexpected access to %s", address)
		}
		return &http.Response{
			StatusCode: code, Request: request,
			Body: io.NopCloser(strings.NewReader("<rss><channel>" + items + "</channel></rss>")),
		}, nil
	})
	const site = "https://overlook.example"
	session := func(user string) *http.Cookie {
		t.Helper()
		w := httptest.NewRecorder()
		if !accounts.issue(w, httptest.NewRequest(http.MethodGet, site+"/", nil), user) {
			t.Fatal("could not create a web session")
		}
		return w.Result().Cookies()[0]
	}
	first, second := session("owner"), session("guest")
	get := func(path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, site+path, nil)
		if cookie != nil {
			request.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		service.ServeHTTP(w, request)
		return w
	}
	for _, route := range []struct {
		path, part string
		cookie     *http.Cookie
		status     int
	}{
		{"/api/headlines/digest", "", nil, 401},
		{"/api/agenda/agenda", "", nil, 401},
		{"/api/agenda/agenda", "Upcoming dates widget not found", second, 404},
		{"/api/headlines/agenda", "Headlines widget not found", first, 404},
		{"/api/feeds/single", "Library story", first, 200},
		{"/api/agenda/agenda", "Owner appointment", first, 200},
		{"/terminal/widgets/digest?format=text", "Club story [Club]", first, 200},
		{"/terminal/widgets/digest?format=json", "Guest", second, 200},
		{"/terminal/widgets/photo?format=text", "An owner-only photo", first, 200},
		{"/terminal/widgets/photo?format=json", "Widget not found", second, 404},
	} {
		w := get(route.path, route.cookie)
		if w.Code != route.status || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), route.part) {
			t.Errorf("%s = %d %q", route.path, w.Code, w.Body.String())
		}
	}
	for _, sample := range []struct {
		cookie *http.Cookie
		labels []string
	}{
		{first, []string{"Library", "Club", "Library"}},
		{second, []string{"Guest"}},
	} {
		w := get("/api/headlines/digest", sample.cookie)
		var got headlinesData
		if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "application/json") ||
			json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Headlines) != len(sample.labels) {
			t.Fatalf("digest = %d %s", w.Code, w.Body)
		}
		for i, label := range sample.labels {
			if got.Headlines[i].Source != label {
				t.Fatalf("headline %d source = %s, want %s", i, got.Headlines[i].Source, label)
			}
		}
		if sample.cookie == first && (len(got.Unavailable) != 1 || got.Unavailable[0] != "Offline") {
			t.Fatalf("missing partial-failure status: %v", got.Unavailable)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 3 || calls[a] != 1 || calls[b] != 1 || calls[missing] != 1 {
		t.Fatalf("widget interfaces did not share only the public publisher cache: %v", calls)
	}
}

func TestHeadlinesInterleaveAndDeduplicate(t *testing.T) {
	sources := []Link{{Label: "Library"}, {Label: "City"}, {Label: "School"}}
	results := []feedResult{
		{Headlines: []Headline{{"One", "https://example.org/one"}, {"Three", "https://example.org/three"}}},
		{Headlines: []Headline{{"Two", "https://example.org/two"}, {"Duplicate", "https://example.org/one#republished"}}},
		{Error: "publisher unavailable"},
	}
	got := mergeHeadlines(sources, results, 12)
	if len(got.Headlines) != 3 || got.Headlines[0].Title != "One" || got.Headlines[1].Title != "Two" ||
		got.Headlines[2].Title != "Three" || len(got.Unavailable) != 1 || got.Unavailable[0] != "School" {
		t.Fatalf("wrong headlines order or duplicates: %+v", got)
	}
}
