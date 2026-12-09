// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airencracken/comfylib/token"
)

func TestCalendarConnectionsRemainPrivateAcrossInterfaces(t *testing.T) {
	const (
		site        = "https://overlook.example"
		address     = "https://calendar.example/private-fixture-token/events.ics"
		rotated     = "https://calendar.example/replacement-secret/events.ics"
		unavailable = "https://calendar.example/offline"
	)
	owner, guest := terminalStore(t, "owner data"), terminalStore(t, "guest data")
	accounts := &Accounts{
		users:    map[string]account{"renamed-owner": {store: owner, key: "owner"}, "guest": {store: guest}},
		sessions: make(map[string]accountSession),
	}
	connections := openTestSettings(t, t.TempDir()).CalendarConnections()
	access, err := OpenTerminalAccess(t.Context(), t.TempDir(), "", accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = access.Close() })
	bearer, hash := token.New()
	if added, err := access.enroll(t.Context(), "owner", "token", "test", hash); err != nil || !added {
		t.Fatalf("terminal token: %t %v", added, err)
	}

	s := NewService(owner, Config{Accounts: accounts, Calendars: connections, Terminal: access})
	var fetches, failures atomic.Int32
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format("20060102")
	s.calendars.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" {
			t.Error("calendar request forwarded viewer credentials")
		}
		if r.URL.String() == unavailable {
			failures.Add(1)
			return nil, errors.New("upstream error containing a replacement-secret")
		}
		if r.URL.String() != address && r.URL.String() != rotated {
			t.Errorf("unexpected calendar host %q", r.URL.Host)
		}
		fetches.Add(1)
		title := "Calendar appointment"
		if r.URL.String() == rotated {
			title = "New calendar appointment"
		}
		fixture := calendarFixture("BEGIN:VEVENT\nUID:date\nDTSTART:" + tomorrow + "T121500Z\nSUMMARY:" +
			title + "\nDESCRIPTION:Private details\nURL:" + address + "\nEND:VEVENT")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(fixture)), Request: r}, nil
	})
	session := func(user string) *http.Cookie {
		t.Helper()
		w := httptest.NewRecorder()
		if !accounts.issue(w, httptest.NewRequest("GET", site+"/", nil), user) {
			t.Fatalf("could not sign in %s", user)
		}
		return w.Result().Cookies()[0]
	}
	alice, bob := session("renamed-owner"), session("guest")
	request := func(method, path string, cookie *http.Cookie, form url.Values, auth, origin string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, site+path, strings.NewReader(form.Encode()))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		for _, secret := range []string{"private-fixture-token", "replacement-secret", "Private details"} {
			if strings.Contains(w.Body.String(), secret) || strings.Contains(w.Header().Get("Location"), secret) {
				t.Fatalf("response to %s exposed calendar credentials or details: %q", path, secret)
			}
		}
		return w
	}
	const settings = "/settings/calendars"
	const choicesPath = "/api/calendar-sources"
	form := func(cookie *http.Cookie, label, address string) url.Values {
		return url.Values{"csrf": {token.SessionCSRF(cookie.Value, "overlook-calendar-connections")}, "label": {label}, "address": {address}}
	}
	if w := request("GET", choicesPath, nil, nil, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated calendar choices: %d", w.Code)
	}
	if w := request("GET", settings, alice, nil, "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Connect a calendar") {
		t.Fatalf("calendar configuration route: %d", w.Code)
	}
	invalid := form(alice, "Personal", address)
	invalid.Del("csrf")
	if w := request("POST", settings+"/save", alice, invalid, "", ""); w.Code != 403 {
		t.Fatalf("calendar write without CSRF proof: %d", w.Code)
	}
	if w := request("POST", settings+"/save", alice, form(alice, "Personal", address), "", "https://other.example"); w.Code != 403 {
		t.Fatalf("cross-site calendar write: %d", w.Code)
	}
	if w := request("POST", settings+"/save", alice, form(alice, "Personal", address), "", site); w.Code != 303 {
		t.Fatalf("connect calendar: %d %s", w.Code, w.Body)
	}
	if w := request("POST", settings+"/save", alice, form(alice, "Offline", unavailable), "", site); w.Code != 303 {
		t.Fatalf("connect second calendar: %d", w.Code)
	}
	if w := request("GET", choicesPath, bob, nil, "", ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("another account saw the calendar connection: %d %s", w.Code, w.Body)
	}
	w := request("GET", choicesPath, alice, nil, "", "")
	var choices []calendarChoice
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &choices) != nil || len(choices) != 2 || choices[1].Label != "Personal" {
		t.Fatalf("calendar choices contract: %d %s", w.Code, w.Body)
	}
	if fetches.Load() != 0 {
		t.Fatal("adding or listing calendars fetched the feed")
	}
	personal, offline := choices[1].ID, choices[0].ID
	for _, store := range []*Store{owner, guest} {
		d := store.Snapshot()
		d.Pages[0].Widgets = append(d.Pages[0].Widgets, Widget{ID: "agenda", Kind: "agenda", Title: "Dates",
			Calendars: []string{personal, offline}, Events: []AgendaEvent{{Label: "Manual date", Date: "2099-12-01"}}})
		if _, err := store.Save(d); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/api/dashboard", "/api/export", settings} {
		if w := request("GET", path, alice, nil, "", ""); w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	const agenda = "/api/agenda/agenda"
	const terminal = "/terminal/widgets/agenda"
	w = request("GET", agenda, alice, nil, "", "")
	var data agendaData
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Events) != 2 || len(data.Warnings) != 1 ||
		data.Events[0].Label != "Calendar appointment" || data.Events[0].Calendar != "Personal" ||
		data.Events[0].StartsAt == nil || data.Events[1].Label != "Manual date" {
		t.Fatalf("agenda API: %d %s", w.Code, w.Body)
	}
	for _, format := range []string{"text", "ansi", "json"} {
		w = request("GET", terminal+"?format="+format, nil, nil, bearer, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Calendar appointment") || !strings.Contains(w.Body.String(), "Could not load Offline.") {
			t.Fatalf("terminal %s: %d %s", format, w.Code, w.Body)
		}
	}
	for _, path := range []string{agenda, terminal + "?format=json"} {
		w = request("GET", path, bob, nil, "", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "Calendar appointment") || !strings.Contains(w.Body.String(), "Manual date") {
			t.Fatalf("forged calendar selection accessed another account's feed: %d %s", w.Code, w.Body)
		}
	}
	if fetches.Load() != 1 || failures.Load() != 1 {
		t.Fatal("web and terminal did not share calendar results")
	}
	edit := form(bob, "Forged name", rotated)
	edit.Set("id", personal)
	if w := request("POST", settings+"/save", bob, edit, "", site); w.Code != 404 {
		t.Fatalf("guest edited owner calendar: %d", w.Code)
	}
	if w := request("POST", settings+"/remove", bob, edit, "", site); w.Code != 404 {
		t.Fatalf("guest disconnected owner calendar: %d", w.Code)
	}
	edit = form(alice, "Personal", rotated)
	edit.Set("id", personal)
	if w := request("POST", settings+"/save", alice, edit, "", site); w.Code != 303 {
		t.Fatalf("replace calendar URL: %d", w.Code)
	}
	if w := request("GET", agenda, alice, nil, "", ""); !strings.Contains(w.Body.String(), "New calendar appointment") || fetches.Load() != 2 {
		t.Fatalf("URL replacement did not invalidate the cached feed: %d %s", w.Code, w.Body)
	}
	if w := request("POST", settings+"/remove", alice, edit, "", site); w.Code != 303 {
		t.Fatalf("disconnect calendar: %d", w.Code)
	}
	if w := request("GET", agenda, alice, nil, "", ""); strings.Contains(w.Body.String(), "Calendar appointment") || fetches.Load() != 2 {
		t.Fatalf("disconnected calendar still rendered: %d %s", w.Code, w.Body)
	}
}

func TestCalendarConnectionLimitIsAtomicAndPersists(t *testing.T) {
	dir := t.TempDir()
	settings := openTestSettings(t, dir)
	c := settings.CalendarConnections()
	var writes sync.WaitGroup
	var added atomic.Int32
	for i := range 2 * maxCalendarSources {
		writes.Go(func() {
			err := c.update(t.Context(), "owner", "save", "", fmt.Sprintf("Feed %d", i), "webcal://calendar.example/private.ics")
			if err == nil {
				added.Add(1)
			} else if !errors.Is(err, errCalendarLimit) {
				t.Error(err)
			}
		})
	}
	writes.Wait()
	if added.Load() != maxCalendarSources {
		t.Fatalf("added %d calendars", added.Load())
	}
	if _, err := c.db.Exec("UPDATE calendar_connections SET address='http://calendar.example/cleartext'"); err == nil {
		t.Fatal("schema accepted a non-HTTPS credential")
	}
	path := filepath.Join(dir, "settings.db")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("settings database is not private: %v %v", info, err)
	}
	if err := settings.Close(); err != nil {
		t.Fatal(err)
	}
	c = openTestSettings(t, dir).CalendarConnections()
	sources, err := c.sources(t.Context(), "owner")
	if err != nil || len(sources) != maxCalendarSources {
		t.Fatalf("settings did not survive reopen: %d %v", len(sources), err)
	}
	for _, source := range sources {
		if source.Address != "https://calendar.example/private.ics" {
			t.Fatal("webcal address was not normalized")
		}
	}
}

func TestCalendarFeedAddressesAndRedirects(t *testing.T) {
	for _, address := range []string{
		"http://calendar.example/private.ics", "https://localhost/cal", "https://127.0.0.1/cal",
		"https://[::ffff:127.0.0.1]/cal", "https://calendar.example:80/cal", "https://calendar.example:8080/cal",
		"https://user:pass@calendar.example/cal", "https://calendar.example/cal#fragment", "file:///etc/passwd",
	} {
		if _, err := calendarAddress(address); err == nil {
			t.Errorf("accepted an unsafe calendar URL %q", address)
		}
	}
	first := httptest.NewRequest("GET", "https://calendar.example/secret", nil)
	client := newCalendarFeeds().client
	for _, address := range []string{"https://other.example/cal", "http://calendar.example/cal", "https://localhost/cal"} {
		if err := client.CheckRedirect(httptest.NewRequest("GET", address, nil), []*http.Request{first}); err == nil {
			t.Errorf("calendar followed unexpected redirect to %s", address)
		}
	}
	next := httptest.NewRequest("GET", "https://calendar.example/another.ics", nil)
	next.Header.Set("Referer", first.URL.String())
	if err := client.CheckRedirect(next, []*http.Request{first}); err != nil || next.Header.Get("Referer") != "" {
		t.Fatal("same-origin redirect should work without forwarding the secret URL")
	}
}

func TestCalendarCacheCoalescesWithinAccount(t *testing.T) {
	const address = "https://calendar.example/shared.ics"
	c := newCalendarFeeds()
	var calls atomic.Int32
	c.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		fixture := calendarFixture("BEGIN:VEVENT\nUID:day\nDTSTART;VALUE=DATE:20301208\nSUMMARY:One date\nEND:VEVENT")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(fixture)), Request: r}, nil
	})
	source := calendarSource{calendarChoice{"cal-same-id", "One calendar"}, address}
	var reads sync.WaitGroup
	for _, account := range []string{"alice", "bob"} {
		for range 8 {
			reads.Go(func() {
				if _, err := c.read(t.Context(), account, source); err != nil {
					t.Error(err)
				}
			})
		}
	}
	reads.Wait()
	if calls.Load() != 2 {
		t.Fatalf("expected a separate coalesced fetch per account, got %d requests", calls.Load())
	}
}
