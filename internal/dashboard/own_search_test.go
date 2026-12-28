// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/quick"
	"time"
)

type planHarness struct {
	*appsHarness
	fetches atomic.Int32
	// feed answers for the calendar's address.
	feed func(*http.Request) (string, error)
}

// newPlanHarness is a household with a linked calendar each, a task list only
// owner may read, and the shared page.
func newPlanHarness(t *testing.T) *planHarness {
	t.Helper()
	h, _ := searchHarness(t)
	p := &planHarness{appsHarness: h, feed: func(*http.Request) (string, error) { return calendarFixture(""), nil }}
	h.service.calendarConnections = h.settings.CalendarConnections()
	h.service.calendars.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		p.fetches.Add(1)
		body, err := p.feed(r)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	path := filepath.Join(t.TempDir(), "todo.txt")
	if err := os.WriteFile(path, []byte("(A) Order Mum's cake due:2099-01-02\nx Buy Mum's card\nPay rent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.service.taskSources = []TaskSource{{ID: "chores", Name: "Chores", Path: path, Format: "todo.txt", Users: []string{"owner"}}}
	return p
}

// link connects a calendar for user and returns its ID.
func (p *planHarness) link(user, label string) string {
	p.t.Helper()
	ctx, calendars := p.t.Context(), p.settings.CalendarConnections()
	if err := calendars.update(ctx, user, "save", "", label, "https://calendar.example/"+user+"/"+strings.ReplaceAll(label, " ", "-")); err != nil {
		p.t.Fatal(err)
	}
	choices, err := calendars.choices(ctx, user)
	if err != nil {
		p.t.Fatal(err)
	}
	i := slices.IndexFunc(choices, func(c calendarChoice) bool { return c.Label == label })
	return choices[i].ID
}

func (p *planHarness) show(user string, widgets ...Widget) {
	p.t.Helper()
	store := p.accounts.users[user].store
	d := store.Snapshot()
	d.Pages[0].Widgets = widgets
	if _, err := store.Save(d); err != nil {
		p.t.Fatal(err)
	}
}

func daysAhead(n int) time.Time { return time.Now().UTC().AddDate(0, 0, n) }

func TestSearchFindsYourOwnPlans(t *testing.T) {
	p := newPlanHarness(t)
	id := p.link("owner", "Family")
	born := daysAhead(200).AddDate(-60, 0, 0)
	next := daysAhead(200)
	p.feed = func(*http.Request) (string, error) {
		return calendarFixture("BEGIN:VEVENT\nUID:mum\nDTSTART;VALUE=DATE:" + born.Format("20060102") + "\nRRULE:FREQ=YEARLY\nSUMMARY:Mum’s Birthday\nDESCRIPTION:secret surprise\nEND:VEVENT\n" +
			"BEGIN:VEVENT\nUID:tea\nDTSTART:" + daysAhead(3).Format("20060102") + "T200000Z\nSUMMARY:Tea at mum's\nEND:VEVENT\n" +
			"BEGIN:VEVENT\nUID:old\nDTSTART:20200101T200000Z\nSUMMARY:Mum's old visit\nEND:VEVENT"), nil
	}
	yearly := daysAhead(10)
	p.show("owner",
		Widget{ID: "dates", Kind: "agenda", Title: "Upcoming", TimeZone: "UTC", Calendars: []string{id}, Events: []AgendaEvent{
			{Label: "Mum's & Dad's anniversary", Date: yearly.AddDate(-30, 0, 0).Format(time.DateOnly), Yearly: true}, {Label: "Mum's past", Date: "2020-01-01"}, {Label: "Dentist", Date: "2099-01-01"}}},
		Widget{ID: "count", Kind: "countdown", Title: "Until Mum's trip", Date: "2098-05-04"},
		Widget{ID: "list", Kind: "tasks", Title: "Checklist", Tasks: []Task{{Text: "Call mum's doctor", Done: true}, {Text: "Wrap Mum's present"}, {Text: "Buy milk"}}},
	)
	page := p.find("owner", "mum's")
	day := func(at time.Time) string { return at.Format("Mon, Jan 2, 2006") }
	want := []string{
		"/#page-home Tea at mum's |  | Family on Home · " + day(daysAhead(3)) + " at 8:00 PM",
		"/#page-home Mum's & Dad's anniversary |  | Upcoming on Home · " + day(yearly),
		"/#page-home Mum’s Birthday |  | Family on Home · " + day(next),
		"/#page-home Until Mum's trip |  | Countdown on Home · Sun, May 4, 2098",
		"/#page-home Wrap Mum's present |  | To do in Checklist on Home",
	}
	if got := shownResults(page); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(page, `<h2 id="in-dashboard">Your dashboard</h2>`) || !strings.Contains(page, "More on your dashboard matches.") || !strings.Contains(page, `datetime="`+next.Format(time.DateOnly)+`"`) ||
		strings.Index(page, "Your dashboard</h2>") > strings.Index(page, "Nothing found in Tidings") || strings.Contains(page, "secret surprise") {
		t.Error(page)
	}
	for query, title := range map[string]string{
		"MUM’S birthday":    "Mum’s Birthday",
		"birthday mum":      "Mum’s Birthday", // any order
		"doctor":            "Call mum's doctor",
		"anniversary dad's": "Mum's & Dad's anniversary",
	} {
		if got := shownResults(p.find("owner", query)); len(got) != 1 || !strings.Contains(got[0], title) {
			t.Errorf("%q found %q", query, got)
		}
	}
	if got := shownResults(p.find("owner", "doctor")); !strings.HasSuffix(got[0], "Done, in Checklist on Home") {
		t.Errorf("a finished item reads %q", got)
	}
	for _, query := range []string{"past", "old visit", "secret", "mum's zebra"} {
		if got := shownResults(p.find("owner", query)); len(got) != 0 {
			t.Errorf("%q found %q", query, got)
		}
	}
	if n := p.fetches.Load(); n != 1 {
		t.Errorf("the calendar was fetched %d times", n)
	}
}

// Each person finds only what their own pages and the shared page show them.
func TestOwnSearchIsPrivate(t *testing.T) {
	p := newPlanHarness(t)
	id, unused := p.link("owner", "Family"), p.link("owner", "Work")
	p.feed = func(r *http.Request) (string, error) {
		if strings.HasSuffix(r.URL.Path, "Work") {
			t.Error("a calendar on no page was fetched")
		}
		return calendarFixture("BEGIN:VEVENT\nUID:a\nDTSTART;VALUE=DATE:" + daysAhead(2).Format("20060102") + "\nSUMMARY:Lake party\nEND:VEVENT"), nil
	}
	_ = unused
	widgets := []Widget{
		{ID: "dates", Kind: "agenda", Title: "Upcoming", Calendars: []string{id}},
		{ID: "chores", Kind: "task-list", Title: "Chores", Provider: "chores"},
	}
	p.show("owner", append(widgets, Widget{ID: "list", Kind: "tasks", Title: "Mine", Tasks: []Task{{Text: "Lake secret"}}})...)
	p.show("guest", widgets...) // naming another's calendar and list gets nothing
	shared := openTestSharedPage(t, p.settings)
	enableShared(t, shared)
	if _, err := shared.AddWidget(t.Context(), "owner", Widget{ID: "together", Kind: "tasks", Title: "Household", Tasks: []Task{{Text: "Lake towels"}}}); err != nil {
		t.Fatal(err)
	}
	p.service.shared = shared
	if got := shownResults(p.find("owner", "lake")); len(got) != 3 || !strings.HasPrefix(got[0], "/#page-home Lake party") || !strings.HasPrefix(got[1], "/#page-home Lake secret") || !strings.HasPrefix(got[2], "/#shared Lake towels") {
		t.Errorf("owner: %q", got)
	}
	if got := shownResults(p.find("owner", "cake")); len(got) != 1 || got[0] != "/#page-home Order Mum's cake |  | To do in Chores on Home · due Jan 2, 2099" {
		t.Errorf("owner's task list: %q", got)
	}
	if got := shownResults(p.find("guest", "lake")); len(got) != 1 || !strings.HasPrefix(got[0], "/#shared Lake towels") {
		t.Errorf("guest: %q", got)
	}
	page := p.find("guest", "cake")
	if len(shownResults(page)) != 0 || !strings.Contains(page, "Could not read Chores, so it was not searched.") || strings.Contains(page, "Mum") {
		t.Error("guest's task list:", page)
	}
}

// A slow or broken calendar costs one line, not the page or the other plans.
func TestOwnSearchWithCalendarsThatDoNotAnswer(t *testing.T) {
	for name, feed := range map[string]func(*http.Request) (string, error){
		"slow":   func(r *http.Request) (string, error) { <-r.Context().Done(); return "", r.Context().Err() },
		"broken": func(*http.Request) (string, error) { return "", errors.New("no route to calendar.example/secret") },
		"junk":   func(*http.Request) (string, error) { return "<html>", nil },
	} {
		// A read goes on after the page stops waiting, so each case has its own.
		p := newPlanHarness(t)
		p.service.searchTime, p.service.searchPause = 300*time.Millisecond, 20*time.Millisecond
		p.feed = feed
		id := p.link("owner", "Slow <b>calendar</b>")
		p.show("owner", Widget{ID: "dates", Kind: "agenda", Title: "Upcoming", Calendars: []string{id}, Events: []AgendaEvent{{Label: "Lake day", Date: "2099-01-01"}}})
		started := time.Now()
		page := p.find("owner", "lake")
		if got := shownResults(page); len(got) != 1 || !strings.Contains(got[0], "Lake day") || !strings.Contains(page, "Could not read Slow &lt;b&gt;calendar&lt;/b&gt;, so it was not searched.") || strings.Contains(page, "secret") {
			t.Errorf("%s: %s", name, page)
		}
		if took := time.Since(started); took > 2*time.Second {
			t.Errorf("%s took %s", name, took)
		}
		if name == "slow" && !strings.Contains(page, "Still waiting for your dashboard.") {
			t.Error("a slow calendar held up the apps")
		}
	}
}

func TestOwnSearchLogsNoWords(t *testing.T) {
	p := newPlanHarness(t)
	id := p.link("owner", "Family")
	p.show("owner", Widget{ID: "dates", Kind: "agenda", Title: "Upcoming", Calendars: []string{id}})
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	p.feed = func(*http.Request) (string, error) { return "", errors.New("down") }
	p.find("owner", "quincewood")
	if _, err := p.settings.db.ExecContext(t.Context(), "DROP TABLE calendar_connections"); err != nil {
		t.Fatal(err)
	}
	p.find("owner", "quincewood")
	if !strings.Contains(log.String(), "search: load calendar connections") || strings.Contains(log.String(), "quincewood") {
		t.Error(log.String())
	}
}

// The search asks before it reads: a held or refused search touches nothing.
func TestOwnSearchDoesNotRunWhenHeld(t *testing.T) {
	p := newPlanHarness(t)
	id := p.link("owner", "Family")
	p.show("owner", Widget{ID: "dates", Kind: "agenda", Title: "Upcoming", Calendars: []string{id}, Events: []AgendaEvent{{Label: "Lake day", Date: "2099-01-01"}}})
	for _, w := range []*httptest.ResponseRecorder{
		p.send("owner", http.MethodGet, "/search?q=lake", nil, "Sec-Fetch-Site", "cross-site"),
		p.send("owner", http.MethodHead, "/search?q=lake", nil),
		p.send("owner", http.MethodGet, "/search?q=lake&q=day", nil),
		p.send("owner", http.MethodGet, "/search", nil),
	} {
		if strings.Contains(w.Body.String(), "Lake day") {
			t.Error("searched:", w.Body)
		}
	}
	if p.fetches.Load() != 0 {
		t.Error("the calendar was read")
	}
}

func TestCalendarFind(t *testing.T) {
	t.Parallel()
	today := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	event := func(lines string) string { return "BEGIN:VEVENT\n" + lines + "\nEND:VEVENT\n" }
	for name, tc := range map[string]struct{ events, words, want string }{
		"next of a repeating event": {event("UID:a\nDTSTART;VALUE=DATE:20200106\nRRULE:FREQ=WEEKLY\nSUMMARY:Choir"), "choir", "2026-12-28 Choir"},
		"skips a canceled day": {event("UID:a\nDTSTART;VALUE=DATE:20200106\nRRULE:FREQ=WEEKLY\nSUMMARY:Choir") +
			event("UID:a\nRECURRENCE-ID;VALUE=DATE:20261228\nSTATUS:CANCELLED\nSUMMARY:Choir"), "choir", "2027-01-04 Choir"},
		"one renamed day": {event("UID:a\nDTSTART;VALUE=DATE:20200106\nRRULE:FREQ=WEEKLY\nSUMMARY:Choir") +
			event("UID:a\nRECURRENCE-ID;VALUE=DATE:20270111\nDTSTART;VALUE=DATE:20270112\nSUMMARY:Concert"), "concert", "2027-01-12 Concert"},
		"leap day":          {event("UID:a\nDTSTART;VALUE=DATE:20240229\nRRULE:FREQ=YEARLY\nSUMMARY:Leap"), "leap", "2028-02-29 Leap"},
		"over":              {event("UID:a\nDTSTART;VALUE=DATE:20261227\nSUMMARY:Party"), "party", ""},
		"too far off":       {event("UID:a\nDTSTART;VALUE=DATE:20350101\nSUMMARY:Party"), "party", ""},
		"canceled":          {event("UID:a\nDTSTART;VALUE=DATE:20270101\nSTATUS:CANCELLED\nSUMMARY:Party"), "party", ""},
		"without UIDs":      {event("DTSTART;VALUE=DATE:20270101\nSUMMARY:Party") + event("DTSTART;VALUE=DATE:20270102\nSUMMARY:Party"), "party", "2027-01-01 Party,2027-01-02 Party"},
		"only its title":    {event("UID:a\nDTSTART;VALUE=DATE:20270101\nSUMMARY:Party\nLOCATION:Lake"), "lake", ""},
		"the day in a zone": {event("UID:a\nDTSTART:20270102T030000Z\nSUMMARY:Party"), "party", "2027-01-02 Party"},
	} {
		document, err := parseCalendarFeed(strings.NewReader(calendarFixture(tc.events)))
		if err != nil {
			t.Fatal(name, err)
		}
		var got []string
		for _, entry := range document.find(t.Context(), strings.Fields(tc.words), today, time.UTC) {
			got = append(got, entry.Date+" "+entry.Label)
		}
		if strings.Join(got, ",") != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A calendar built to be slow is given up on.
func TestCalendarFindIsBounded(t *testing.T) {
	t.Parallel()
	var events strings.Builder
	for i := range 1900 {
		events.WriteString("BEGIN:VEVENT\nUID:" + strings.Repeat("u", i%7) + time.Unix(int64(i), 0).Format("150405") + "\nDTSTART;VALUE=DATE:19000101\nRRULE:FREQ=DAILY\nSUMMARY:Lake\nEND:VEVENT\n")
	}
	document, err := parseCalendarFeed(strings.NewReader(calendarFixture(events.String())))
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if found := document.find(t.Context(), []string{"lake"}, daysAhead(0), time.UTC); len(found) != maxSearchSeries || time.Since(started) > 5*time.Second {
		t.Errorf("found %d in %s", len(found), time.Since(started))
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if found := document.find(gone, []string{"lake"}, daysAhead(0), time.UTC); len(found) != 0 {
		t.Error("it went on after the page was closed")
	}
}

func TestOwnResultsProperty(t *testing.T) {
	t.Parallel()
	check := func(seeds []uint8) bool {
		var matches []ownMatch
		for i, seed := range seeds {
			m := ownMatch{rank: int(seed % 3), searchResult: searchResult{Title: string(rune('a' + seed%5)), URL: "/#page-" + string(rune('a'+i%26))}}
			if m.rank == 0 {
				m.date(agendaEntry{AgendaEvent: AgendaEvent{Date: daysAhead(int(seed)).Format(time.DateOnly)}})
			}
			matches = append(matches, m)
		}
		results, more := ownResults(matches)
		if len(results) > searchLimit || more && len(results) != searchLimit || len(results) == 0 && len(seeds) > 0 {
			return false
		}
		seen := map[string]bool{}
		dated := true
		for i, r := range results {
			key := r.Title + r.When
			if r.When != "" && (!dated || seen[key] || i > 0 && r.At.Before(results[i-1].At)) {
				return false
			}
			dated, seen[key] = r.When != "", true
		}
		return true
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

func TestOwnSearchSkipsAPastCountdown(t *testing.T) {
	p := newPlanHarness(t)
	for day, want := range map[int]int{-1: 0, 0: 1, 1: 1} {
		p.show("owner", Widget{ID: "count", Kind: "countdown", Title: "Lake trip", Date: daysAhead(day).Format(time.DateOnly)})
		if got := shownResults(p.find("owner", "lake")); len(got) != want {
			t.Errorf("%d days ahead: %q", day, got)
		}
	}
}
