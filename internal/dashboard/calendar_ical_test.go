// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func calendarFixture(events string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Overlook//Calendar test//EN\r\nX-WR-TIMEZONE:America/Los_Angeles\r\n" +
		strings.ReplaceAll(strings.TrimSpace(events), "\n", "\r\n") + "\r\nEND:VCALENDAR\r\n"
}

func TestCalendarFeedTimeZonesExceptionsAndSanitization(t *testing.T) {
	const events = `BEGIN:VEVENT
UID:weekly
SUMMARY:Team\, plus guests
DTSTART;TZID=America/Los_Angeles:20270304T090000
RRULE:FREQ=WEEKLY;COUNT=5
EXDATE;TZID=America/Los_Angeles:20270311T090000
RDATE;TZID=America/Los_Angeles:20270401T100000
END:VEVENT
BEGIN:VEVENT
UID:weekly
RECURRENCE-ID;TZID=America/Los_Angeles:20270325T090000
DTSTART;TZID=America/Los_Angeles:20270326T100000
SUMMARY:Team moved
END:VEVENT
BEGIN:VEVENT
UID:weekly
RECURRENCE-ID;TZID=America/Los_Angeles:20270401T090000
STATUS:CANCELLED
END:VEVENT
BEGIN:VEVENT
UID:annual
DTSTART;VALUE=DATE:20200317
RRULE:FREQ=YEARLY
SUMMARY:Local anniversary
END:VEVENT
BEGIN:VEVENT
UID:other
DTSTART:20270318T010000Z
SUMMARY:Long\\ title\nwith a folded string
 continuing here
DESCRIPTION:Private event notes must stay out of the agenda
URL:https://calendar.example/private-link
END:VEVENT
BEGIN:VEVENT
UID:floating
DTSTART:20270318T094500
SUMMARY:Floating
END:VEVENT`
	document, err := parseCalendarFeed(strings.NewReader(calendarFixture(events)))
	if err != nil {
		t.Fatal(err)
	}
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	got, partial := document.upcoming(time.Date(2027, 3, 1, 0, 0, 0, 0, zone), zone)
	if partial {
		t.Fatal("ordinary provider dates reported partial")
	}
	summaries := make([]string, 0, len(got))
	for _, item := range got {
		when := item.Date
		if item.StartsAt != nil {
			when = item.StartsAt.Format(time.RFC3339)
		}
		summaries = append(summaries, when+" "+item.Label)
	}
	slices.Sort(summaries)
	want := []string{
		"2027-03-04T12:00:00-05:00 Team, plus guests",
		"2027-03-17 Local anniversary",
		"2027-03-17T21:00:00-04:00 Long\\ title with a folded stringcontinuing here",
		"2027-03-18T12:00:00-04:00 Team, plus guests",
		"2027-03-18T12:45:00-04:00 Floating",
		"2027-03-26T13:00:00-04:00 Team moved",
		"2027-04-01T13:00:00-04:00 Team, plus guests",
	}
	if !slices.Equal(summaries, want) {
		t.Fatalf("unexpected calendar occurrences:\n%v\nwant:\n%v", summaries, want)
	}
	if got := terminalText("Check\x1b[31m\u202eevent", false); got != "Checkevent" {
		t.Fatalf("unsafe title was not stripped: %q", got)
	}
}

func TestCalendarFeedRejectsMalformedOrOversizedInput(t *testing.T) {
	for _, fixture := range []string{
		"<html>Sign in</html>",
		"BEGIN:VCALENDAR\nBEGIN:VEVENT\nEND:VCALENDAR",
		"BEGIN:VCALENDAR\nEND:VCALENDAR\ntrailing bytes",
		calendarFixture(strings.Repeat("x", 2<<20)),
		calendarFixture("SUMMARY:\xff"),
	} {
		if _, err := parseCalendarFeed(strings.NewReader(fixture)); err == nil {
			t.Fatal("accepted an invalid calendar response")
		}
	}
	document, err := parseCalendarFeed(strings.NewReader(calendarFixture(`BEGIN:VEVENT
UID:fast
SUMMARY:Fast recurrence
DTSTART:20270318T000000Z
RRULE:FREQ=SECONDLY;COUNT=2147483647
END:VEVENT
BEGIN:VEVENT
UID:unsupported-zone
SUMMARY:Unknown timezone
DTSTART;TZID=Not/A_Time_Zone:20270318T000000
END:VEVENT`)))
	if err != nil {
		t.Fatal(err)
	}
	if events, partial := document.upcoming(time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC), time.UTC); !partial || len(events) != 1 {
		t.Fatalf("unsafe rules or unknown time zones should give partial data, got %d, %t", len(events), partial)
	}
}

func TestCalendarAllDayDatesAreIndependentOfDashboardTimeZone(t *testing.T) {
	for _, zone := range []*time.Location{time.FixedZone("West", -11*3600), time.UTC, time.FixedZone("East", 14*3600)} {
		for day := 1; day <= 31; day++ {
			date := fmt.Sprintf("2027-03-%02d", day)
			doc, err := parseCalendarFeed(strings.NewReader(calendarFixture("BEGIN:VEVENT\nUID:day\nDTSTART;VALUE=DATE:" +
				strings.ReplaceAll(date, "-", "") + "\nSUMMARY:All day\nEND:VEVENT")))
			if err != nil {
				t.Fatal(err)
			}
			events, partial := doc.upcoming(time.Date(2027, 3, 1, 0, 0, 0, 0, zone), zone)
			if partial || len(events) != 1 || events[0].Date != date || events[0].StartsAt != nil {
				t.Fatalf("zone %s moved all-day date %s: %+v, partial %t", zone, date, events, partial)
			}
		}
	}
}
