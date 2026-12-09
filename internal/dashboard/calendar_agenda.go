// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

func (s *Service) readUpcomingDates(ctx context.Context, v viewer, w Widget, now time.Time) agendaData {
	data := readAgenda(w, now)
	if len(w.Calendars) == 0 {
		return data
	}
	account := s.authenticatedAccountKey(v)
	if s.calendarConnections == nil || account == "" {
		data.Warnings = []string{"Calendar connections are unavailable."}
		return data
	}
	sources, err := s.calendarConnections.sources(ctx, account)
	if err != nil {
		data.Warnings = []string{"Could not load calendar connections."}
		return data
	}
	zone, _ := time.LoadLocation(data.TimeZone)
	today, _ := time.ParseInLocation(time.DateOnly, data.Today, zone)

	type calendarRead struct {
		events  []agendaEntry
		warning string
	}
	results := make([]calendarRead, len(w.Calendars))
	var reads sync.WaitGroup
	for i, id := range w.Calendars {
		index := slices.IndexFunc(sources, func(source calendarSource) bool { return source.ID == id })
		if index == -1 {
			results[i].warning = "A selected calendar is disconnected."
			continue
		}
		source := sources[index]
		reads.Go(func() {
			document, err := s.calendars.read(ctx, account, source)
			if err != nil {
				results[i].warning = "Could not load " + source.Label + "."
				return
			}
			events, partial := document.upcoming(today, zone)
			if partial {
				results[i].warning = "Some events from " + source.Label + " could not be shown."
			}
			for j := range events {
				events[j].Calendar = source.Label
			}
			results[i].events = events
		})
	}
	reads.Wait()
	for _, result := range results {
		if result.warning != "" && !slices.Contains(data.Warnings, result.warning) {
			data.Warnings = append(data.Warnings, result.warning)
		}
		data.Events = append(data.Events, result.events...)
	}
	slices.SortStableFunc(data.Events, func(a, b agendaEntry) int {
		if day := strings.Compare(a.Date, b.Date); day != 0 {
			return day
		}
		if a.StartsAt == nil {
			if b.StartsAt == nil {
				return 0
			}
			return -1
		}
		if b.StartsAt == nil {
			return 1
		}
		return a.StartsAt.Compare(*b.StartsAt)
	})
	const limit = 40
	if len(data.Events) > limit {
		data.Events, data.More = data.Events[:limit], true
	}
	return data
}
