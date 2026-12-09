// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAgendaDatesAndAnniversaries(t *testing.T) {
	widget := Widget{Kind: "agenda", TimeZone: "America/Los_Angeles", Events: []AgendaEvent{
		{Label: "Next week", Date: "2026-12-15"},
		{Label: "Already happened", Date: "2026-12-07"},
		{Label: "A birthday", Date: "1996-12-08", Yearly: true},
		{Label: "Another event", Date: "2026-12-08"},
		{Label: "Leap birthday", Date: "2000-02-29", Yearly: true},
	}}
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	got := readAgenda(widget, now)
	want := []agendaEntry{
		{AgendaEvent: AgendaEvent{Label: "A birthday", Date: "2026-12-08", Yearly: true}},
		{AgendaEvent: AgendaEvent{Label: "Another event", Date: "2026-12-08"}},
		{AgendaEvent: AgendaEvent{Label: "Next week", Date: "2026-12-15"}},
		{AgendaEvent: AgendaEvent{Label: "Leap birthday", Date: "2028-02-29", Yearly: true}},
	}
	if got.Today != "2026-12-08" || !reflect.DeepEqual(got.Events, want) {
		t.Fatalf("agenda = %#v, want local December 8 and %v", got, want)
	}
	if widget.Events[2].Date != "1996-12-08" {
		t.Fatal("reading the agenda changed the saved event")
	}
	leap := time.Date(2000, 2, 29, 0, 0, 0, 0, time.UTC)
	now = time.Date(2099, 12, 1, 0, 0, 0, 0, time.UTC)
	next, ok := nextAnniversary(leap, now)
	if !ok || next.Format(time.DateOnly) != "2104-02-29" {
		t.Fatalf("found %v after the leap-century boundary", next)
	}
}

func TestTimerUsesAnAbsoluteDeadline(t *testing.T) {
	start := time.Date(2026, 12, 8, 8, 35, 0, 0, time.UTC)
	for _, sample := range []struct {
		at             time.Time
		end, remaining int64
	}{
		{start, 0, 300},
		{start, start.Unix() + 300, 300},
		{start.Add(45 * time.Second), start.Unix() + 300, 255},
		{start.Add(5 * time.Minute), start.Unix() + 300, 0},
		{start.Add(24 * time.Hour), start.Unix() + 300, 0},
		{start, start.Unix() + 500, 300},
	} {
		got := readTimer(Timer{Minutes: 5, EndsAt: sample.end}, sample.at)
		if got.SecondsRemaining != sample.remaining || got.EndsAt != sample.end {
			t.Errorf("timer at %v = %+v, want %d seconds", sample.at, got, sample.remaining)
		}
	}
}

func TestNewWidgetSchemaAndAtomicSaves(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestDashboard(t, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := store.Snapshot()
	next := store.Snapshot()
	next.Pages[0].Widgets = append(next.Pages[0].Widgets,
		Widget{ID: "digest", Title: "Morning", Kind: "headlines", Limit: 4, Links: []Link{{"News", "https://example.org/feed"}}},
		Widget{ID: "agenda", Title: "Dates", Kind: "agenda", TimeZone: "UTC", Events: []AgendaEvent{{Label: "Radio club", Date: "2028-02-29"}}},
		Widget{ID: "timer", Title: "Kitchen", Kind: "timer", Timer: &Timer{Minutes: 4}},
		Widget{ID: "photo", Title: "Winter", Kind: "photo", Photo: &Photo{ImageURL: "https://photos.example/a.jpg", Description: "Snow"}},
	)
	saved, err := store.Save(next)
	if err != nil || saved.Revision != first.Revision+1 {
		t.Fatalf("save = revision %d, %v", saved.Revision, err)
	}
	for _, sample := range []struct {
		name   string
		widget Widget
	}{
		{"nonpublic publisher", Widget{Kind: "headlines", Limit: 4, Links: []Link{{"Local", "http://127.0.0.1/"}}}},
		{"repeated publisher", Widget{Kind: "headlines", Limit: 4, Links: []Link{{"News", "https://example.org/feed"}, {"Repeat", "https://EXAMPLE.org/feed#part"}}}},
		{"invalid headline count", Widget{Kind: "headlines", Limit: 13, Links: []Link{{"News", "https://example.org/feed"}}}},
		{"invalid date", Widget{Kind: "agenda", Events: []AgendaEvent{{Label: "Invalid leap day", Date: "2026-02-29"}}}},
		{"invalid time zone", Widget{Kind: "agenda", TimeZone: "../local"}},
		{"unsupported calendar reference", Widget{Kind: "agenda", Calendars: []string{"https://example.org/secret"}}},
		{"repeated calendar reference", Widget{Kind: "agenda", Calendars: []string{"calendar-a", "calendar-a"}}},
		{"invalid duration", Widget{Kind: "timer", Timer: &Timer{Minutes: -1}}},
		{"invalid deadline", Widget{Kind: "timer", Timer: &Timer{Minutes: 4, EndsAt: -1}}},
		{"script URL", Widget{Kind: "photo", Photo: &Photo{Description: "Photo", ImageURL: "javascript:alert(1)"}}},
		{"cleartext image", Widget{Kind: "photo", Photo: &Photo{Description: "Photo", ImageURL: "http://example.org/a.jpg"}}},
		{"credentialed link", Widget{Kind: "photo", Photo: &Photo{Description: "Photo", ImageURL: "https://photos.example/a.jpg", LinkURL: "https://user:secret@example.org/gallery"}}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			state := store.Snapshot()
			state.Pages[0].Name = "Should not change"
			widget := sample.widget
			widget.ID, widget.Title = "invalid-fixture", "Invalid widget"
			state.Pages[0].Widgets = append(state.Pages[0].Widgets, widget)
			if _, err := store.Save(state); err == nil {
				t.Fatal("invalid edit succeeded")
			}
			if got := store.Snapshot(); !reflect.DeepEqual(got, saved) {
				t.Fatal("failed update changed other dashboard settings")
			}
		})
	}
	mutated := store.Snapshot()
	mutated.Pages[0].Widgets[len(mutated.Pages[0].Widgets)-2].Timer.EndsAt = 1800000000
	if _, err := store.Save(mutated); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(saved); !errors.Is(err, errConflict) {
		t.Fatalf("stale copy overwrote the timer: %v", err)
	}
	reloaded, err := openTestDashboard(t, dir, nil)
	if err != nil || !reflect.DeepEqual(reloaded.Snapshot(), store.Snapshot()) {
		t.Fatalf("saved widget settings did not survive reopen: %v", err)
	}
	raw, _ := json.Marshal(store.Snapshot())
	badSchema := bytes.Replace(raw, []byte(`"minutes":4`), []byte(`"minutes":4,"shell":"unexpected"`), 1)
	if _, err := decode(bytes.NewReader(badSchema)); err == nil {
		t.Fatal("unknown nested timer field was accepted")
	}
}

func FuzzNextAnniversary(f *testing.F) {
	f.Add("2000-02-29", "2100-03-01")
	f.Add("0001-01-01", "2026-12-08")
	f.Add("9996-02-29", "9999-01-01")
	f.Fuzz(func(t *testing.T, birthday, day string) {
		date, err := time.Parse(time.DateOnly, birthday)
		today, dayErr := time.Parse(time.DateOnly, day)
		if err != nil || dayErr != nil || date.Year() < 1 || today.Year() < 1 {
			return
		}
		next, ok := nextAnniversary(date, today)
		if ok && (next.Before(date) || next.Before(today) || next.Month() != date.Month() || next.Day() != date.Day()) {
			t.Fatalf("invalid annual date %s for %s after %s", next, date, today)
		}
		if !ok && today.Year() <= 9995 && date.Year() <= 9995 {
			t.Fatalf("no anniversary for %s after %s", date, today)
		}
		if ok && next.Year() > date.Year() {
			previous := time.Date(next.Year()-1, date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
			if previous.Month() == date.Month() && !previous.Before(today) {
				t.Fatalf("skipped the earlier occurrence %s", previous)
			}
		}
	})
}

func TestTimerAndPhotoTerminalOutput(t *testing.T) {
	for _, sample := range []struct {
		data any
		want string
	}{
		{timerData{Timer: Timer{Minutes: 30}, SecondsRemaining: 1800}, "Ready  30m0s"},
		{timerData{Timer: Timer{Minutes: 1, EndsAt: 1800000000}}, "Finished  0s"},
		{Photo{Description: "Snow \x1b[31m on the ridge", ImageURL: "https://photos.example/snow.jpg", LinkURL: "https://photos.example/a/winter"}, "Open  https://photos.example/a/winter"},
	} {
		got := widgetLines(widgetData{Data: sample.data}, 80)
		if !strings.Contains(got, sample.want) || strings.Contains(got, "\x1b") {
			t.Errorf("terminal rendered %q, want %q", got, sample.want)
		}
	}
}
