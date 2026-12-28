// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"errors"
	"sort"
	"time"
)

type AgendaEvent struct {
	Label  string `json:"label"`
	Date   string `json:"date"`
	Yearly bool   `json:"yearly,omitempty"`
}

type agendaEntry struct {
	AgendaEvent
	StartsAt *time.Time `json:"startsAt,omitempty"`
	Calendar string     `json:"calendar,omitempty"`
	// link is where the Sunday paper sends a reader for more.
	link string
}

type agendaData struct {
	Today    string        `json:"today"`
	TimeZone string        `json:"timeZone"`
	Events   []agendaEntry `json:"events"`
	Warnings []string      `json:"warnings,omitempty"`
	More     bool          `json:"more,omitempty"`
}

func agendaZone(w Widget) string {
	if w.TimeZone == "" {
		return "UTC"
	}
	return w.TimeZone
}

func validateAgenda(w Widget) error {
	if len(w.Events) > 20 {
		return errors.New("use up to 20 dates per agenda")
	}
	if len(w.Calendars) > maxCalendarSources {
		return errCalendarLimit
	}
	seen := make(map[string]bool, len(w.Calendars))
	for _, id := range w.Calendars {
		if !ValidDashboardID(id) || seen[id] {
			return errors.New("choose distinct calendar connections")
		}
		seen[id] = true
	}
	zone := agendaZone(w)
	if zone == "Local" || !textOK(zone, 80, false, false) {
		return errors.New("choose an IANA time zone for the agenda")
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return errors.New("choose an IANA time zone for the agenda")
	}
	for _, event := range w.Events {
		if err := checkText(event.Label, 80, false, false, "the date name", "name each date using up to 80 characters"); err != nil {
			return err
		}
		if _, err := time.Parse(time.DateOnly, event.Date); err != nil || len(event.Date) != 10 || event.Date < "0001-01-01" {
			return errors.New("choose a valid date for each event")
		}
	}
	return nil
}

func nextAnniversary(original, today time.Time) (time.Time, bool) {
	for year := max(original.Year(), today.Year()); year <= 9999; year++ {
		date := time.Date(year, original.Month(), original.Day(), 0, 0, 0, 0, time.UTC)
		if date.Month() == original.Month() && !date.Before(today) {
			return date, true
		}
	}
	return time.Time{}, false
}

func readAgenda(w Widget, now time.Time) agendaData {
	name := agendaZone(w)
	location, err := time.LoadLocation(name)
	if err != nil {
		name, location = "UTC", time.UTC
	}
	today, _ := time.Parse(time.DateOnly, now.In(location).Format(time.DateOnly))
	data := agendaData{Today: today.Format(time.DateOnly), TimeZone: name, Events: make([]agendaEntry, 0, len(w.Events))}
	for _, event := range w.Events {
		date, _ := time.Parse(time.DateOnly, event.Date)
		if event.Yearly {
			var ok bool
			date, ok = nextAnniversary(date, today)
			if !ok {
				continue
			}
			event.Date = date.Format(time.DateOnly)
		}
		if !date.Before(today) {
			data.Events = append(data.Events, agendaEntry{AgendaEvent: event})
		}
	}
	sort.SliceStable(data.Events, func(i, j int) bool { return data.Events[i].Date < data.Events[j].Date })
	return data
}

type Timer struct {
	Minutes int   `json:"minutes"`
	EndsAt  int64 `json:"endsAt,omitempty"`
}

type timerData struct {
	Timer
	SecondsRemaining int64 `json:"secondsRemaining"`
}

func validateTimer(timer *Timer) error {
	if timer == nil || timer.Minutes < 1 || timer.Minutes > 24*60 || timer.EndsAt < 0 || timer.EndsAt > 253402300799 {
		return errors.New("choose a timer between 1 and 1,440 minutes")
	}
	return nil
}

func readTimer(timer Timer, now time.Time) timerData {
	duration := int64(timer.Minutes) * 60
	left := duration
	if timer.EndsAt != 0 {
		left = min(duration, max(0, timer.EndsAt-now.Unix()))
	}
	return timerData{Timer: timer, SecondsRemaining: left}
}

type Photo struct {
	ImageURL    string `json:"imageUrl"`
	Description string `json:"description"`
	LinkURL     string `json:"linkUrl,omitempty"`
	AutoLoad    bool   `json:"autoLoad,omitempty"`
}

func validatePhoto(photo *Photo) error {
	if photo == nil {
		return errors.New("describe the photo using up to 200 characters")
	}
	if err := checkText(photo.Description, 200, false, false, "the photo description", "describe the photo using up to 200 characters"); err != nil {
		return err
	}
	address, err := webURL(photo.ImageURL)
	if err != nil || address.Scheme != "https" {
		return errors.New("enter an HTTPS image address")
	}
	if photo.LinkURL != "" {
		_, err := webURL(photo.LinkURL)
		return err
	}
	return nil
}
