// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	ical "github.com/aanelson/iCalendar"
	"github.com/aanelson/iCalendar/recur"
	"github.com/airencracken/comfylib/plaintext"
)

const calendarHorizonDays = 90

type calendarDocument struct {
	calendar *ical.Calendar
	floating *time.Location
	partial  bool
}

func parseCalendarFeed(body io.Reader) (*calendarDocument, error) {
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil || len(raw) > limit || !utf8.Valid(raw) {
		return nil, errCalendarFeed
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	envelope := bytes.TrimSpace(raw)
	first, _, _ := bytes.Cut(envelope, []byte("\n"))
	last := envelope[bytes.LastIndexByte(envelope, '\n')+1:]
	if !bytes.EqualFold(bytes.TrimSpace(first), []byte("BEGIN:VCALENDAR")) || !bytes.EqualFold(last, []byte("END:VCALENDAR")) {
		return nil, errCalendarFeed
	}
	document := &calendarDocument{}
	decoder := ical.NewDecoder(bytes.NewReader(raw))
	decoder.MaxLineLength = 64 << 10
	decoder.MaxDepth = 8
	decoder.Warn = func(error) { document.partial = true }
	cal, err := decoder.Decode()
	if err != nil || cal.Version() != "2.0" || len(cal.Children) > 5000 {
		return nil, errCalendarFeed
	}
	if _, err := decoder.Decode(); err != io.EOF {
		return nil, errCalendarFeed
	}
	if property := cal.Get("X-WR-TIMEZONE"); property != nil && len(property.Value) <= 80 && property.Value != "Local" {
		document.floating, _ = time.LoadLocation(property.Value)
	}

	// Keep only fields needed for the agenda. Limit time zone and recurrence
	// work before expansion, even when a calendar is under the byte limit.
	cal.Props = nil
	cal.Children = slices.DeleteFunc(cal.Children, func(c *ical.Component) bool { return c.Name != "VEVENT" })
	budget := 200_000
	for _, event := range cal.Children {
		if trimAgendaEvent(event, &budget) {
			document.partial = true
		}
	}
	document.calendar = cal
	return document, nil
}

func trimAgendaEvent(event *ical.Component, budget *int) (partial bool) {
	const maxExceptionDates = 256
	var exceptionDates int
	event.Children = nil
	event.Props = slices.DeleteFunc(event.Props, func(p *ical.Property) bool {
		switch p.Name {
		case "UID", "SUMMARY", "DTSTART", "STATUS", "SEQUENCE":
			return false
		case "RECURRENCE-ID":
			partial = partial || p.Params.Has("RANGE")
			return false
		case "RRULE", "EXRULE":
			if supportedCalendarRule(p.Value, budget) {
				return false
			}
		case "RDATE", "EXDATE":
			exceptionDates += strings.Count(p.Value, ",") + 1
			if exceptionDates <= maxExceptionDates {
				return false
			}
		default:
			return true
		}
		partial = true
		return true
	})
	// A canceled exception may omit DTSTART. Keep its recurrence ID
	// available to suppress the original occurrence without showing a row.
	if event.Get("DTSTART") == nil {
		status, original := event.Get("STATUS"), event.Get("RECURRENCE-ID")
		if status != nil && strings.EqualFold(status.Value, "CANCELLED") && original != nil {
			event.Props.Add(&ical.Property{Name: "DTSTART", Value: original.Value, Params: original.Params})
		}
	}
	return partial
}

func supportedCalendarRule(raw string, budget *int) bool {
	if len(raw) > 512 {
		return false
	}
	rule, err := recur.ParseRule(raw)
	// A widget shows dates and at most one recurrence per day for a series.
	// COUNT rules can require scanning before the requested time window.
	if err != nil || rule.Freq < recur.Daily || rule.Interval > 366 || rule.Count > 10_000 ||
		len(rule.ByHour)+len(rule.ByMinute)+len(rule.BySecond) != 0 {
		return false
	}
	cost := max(100, rule.Count)
	if cost > *budget {
		return false
	}
	*budget -= cost
	return true
}

func (d *calendarDocument) upcoming(today time.Time, zone *time.Location) ([]agendaEntry, bool) {
	floating := d.floating
	if floating == nil {
		floating = zone
	}
	expander := ical.Expander{Floating: floating}
	start, end := today.Format(time.DateOnly), today.AddDate(0, 0, calendarHorizonDays).Format(time.DateOnly)
	partial := d.partial
	var entries []agendaEntry
	// Read a margin for all-day dates, which may be compared in the feed's
	// floating zone. Filter each event in the widget's zone below.
	for occurrence, err := range expander.Occurrences(d.calendar, today.AddDate(0, 0, -2), today.AddDate(0, 0, calendarHorizonDays+2)) {
		if err != nil {
			partial = true
			continue
		}
		entry, ok := d.entry(occurrence, floating, zone)
		if !ok || entry.Date < start || entry.Date >= end {
			continue
		}
		entries = append(entries, entry)
		// Only the first 40 aggregate dates are displayed. These come in
		// chronological order apart from small differences between zones.
		if len(entries) >= 128 {
			break
		}
	}
	return entries, partial
}

// entry is an occurrence as a widget shows it, in the widget's zone, unless it
// was canceled.
func (d *calendarDocument) entry(occurrence ical.Occurrence, floating, zone *time.Location) (agendaEntry, bool) {
	event := ical.Item{Component: occurrence.Component, Calendar: d.calendar}
	if event.Status() == "CANCELLED" {
		return agendaEntry{}, false
	}
	date := occurrence.Start.Date.String()
	var startsAt *time.Time
	if !occurrence.Start.IsDate {
		local := occurrence.Start.In(floating).In(zone)
		date, startsAt = local.Format(time.DateOnly), &local
	}
	label := plaintext.Line(terminalText(event.Summary(), false), 160)
	if label == "" {
		label = "Untitled event"
	}
	return agendaEntry{AgendaEvent: AgendaEvent{Label: label, Date: date}, StartsAt: startsAt}, true
}
