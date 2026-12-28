// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	ical "github.com/aanelson/iCalendar"
)

// Search also looks through the viewer's own dashboard and the shared page:
// their dates, the calendars and task lists their widgets show, and their
// checklists. It reads what those widgets read, through the same checks and
// caches, and nothing a widget does not show, so a calendar connected but on
// no page is not fetched.

const (
	// ownSearch is the dashboard's place among the apps on the search page.
	ownSearch = "dashboard"
	// searchHorizon is how far ahead a calendar is searched. The widget lists
	// only the next 90 days, but a yearly date can be 11 months away.
	searchHorizon = 2 * 366
	// maxSearchSeries bounds the events expanded from one calendar.
	maxSearchSeries = 500
)

// ownMatch is one match with what orders it.
type ownMatch struct {
	searchResult
	rank int    // dates, then things to do, then done
	at   string // sorts within dates
}

// foldWords is text as search compares it: without case, and with the curly
// apostrophes and quotes phones type made plain.
func foldWords(text string) string {
	return strings.NewReplacer("’", "'", "‘", "'", "“", `"`, "”", `"`).Replace(strings.ToLower(text))
}

// hasWords reports whether every word of the query is somewhere in the texts.
func hasWords(words []string, texts ...string) bool {
	all := foldWords(strings.Join(texts, " "))
	return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(all, word) })
}

func pageAddress(page Page) string {
	if page.shared {
		return "/#shared"
	}
	return "/#page-" + page.ID
}

func (m *ownMatch) date(entry agendaEntry) bool {
	day, err := time.Parse(time.DateOnly, entry.Date)
	if err != nil {
		return false
	}
	m.At, m.When, m.at = day, day.Format("Mon, Jan 2, 2006"), entry.Date
	if entry.StartsAt != nil {
		m.When += " at " + entry.StartsAt.Format("3:04 PM")
		m.at += entry.StartsAt.Format(" 15:04")
	}
	return true
}

// searchOwn finds what matches on the viewer's pages. Calendars that did not
// answer in time are named, and the rest is still shown.
func (s *Service) searchOwn(ctx context.Context, v viewer, query string, now time.Time) searchGroup {
	ctx, cancel := context.WithTimeout(ctx, s.searchTime)
	defer cancel()
	group := searchGroup{ID: ownSearch, Name: searchName(ownSearch), State: searchFound}
	words := strings.Fields(foldWords(query))
	var matches []ownMatch
	missed := map[string]bool{}
	var mu sync.Mutex
	var reads sync.WaitGroup
	add := func(found ...ownMatch) {
		mu.Lock()
		defer mu.Unlock()
		matches = append(matches, found...)
	}
	sources := sync.OnceValue(func() []calendarSource { return s.searchCalendars(ctx, v) })
	for _, page := range s.viewDashboard(v).Pages {
		for _, widget := range page.Widgets {
			if widget.NeedsSetup || page.shared && !sharedWidgetKind(widget.Kind) {
				continue
			}
			widget = pageWidget(page, widget)
			match := func(title, meta string) ownMatch {
				return ownMatch{searchResult: searchResult{URL: pageAddress(page), Title: title, Meta: meta + " on " + page.Name}}
			}
			switch widget.Kind {
			case "agenda":
				dates := readAgenda(widget, now)
				for _, entry := range dates.Events {
					if m := match(entry.Label, widget.Title); hasWords(words, entry.Label) && m.date(entry) {
						add(m)
					}
				}
				zone, _ := time.LoadLocation(dates.TimeZone)
				today, _ := time.ParseInLocation(time.DateOnly, dates.Today, zone)
				for _, id := range widget.Calendars {
					i := slices.IndexFunc(sources(), func(source calendarSource) bool { return source.ID == id })
					if i < 0 {
						continue // the widget says it is disconnected
					}
					source := sources()[i]
					reads.Go(func() {
						document, err := s.calendars.read(ctx, s.authenticatedAccountKey(v), source)
						if err != nil {
							mu.Lock()
							defer mu.Unlock()
							missed[source.Label] = true
							return
						}
						for _, entry := range document.find(ctx, words, today, zone) {
							if m := match(entry.Label, source.Label); m.date(entry) {
								add(m)
							}
						}
					})
				}
			case "countdown":
				if m := match(widget.Title, "Countdown"); hasWords(words, widget.Title) && m.date(agendaEntry{AgendaEvent: AgendaEvent{Date: widget.Date}}) && widget.Date >= pageDay(page, now).Format(time.DateOnly) {
					add(m)
				}
			case "tasks":
				for _, task := range widget.Tasks {
					if !hasWords(words, task.Text) {
						continue
					}
					m := match(task.Text, "To do in "+widget.Title)
					m.rank = 1
					if task.Done {
						m = match(task.Text, "Done, in "+widget.Title)
						m.rank = 2
					}
					add(m)
				}
			case "task-list":
				reads.Go(func() {
					data, _, problem := s.readTasks(v, widget.Provider)
					tasks, ok := data.([]externalTask)
					if problem != "" || !ok {
						mu.Lock()
						defer mu.Unlock()
						missed[widget.Title] = true
						return
					}
					for _, task := range tasks {
						if !hasWords(words, task.Text, task.Project) {
							continue
						}
						m := match(task.Text, "To do in "+widget.Title)
						m.rank = 1
						if len(task.Due) >= len(time.DateOnly) {
							if due, err := time.Parse(time.DateOnly, task.Due[:len(time.DateOnly)]); err == nil {
								m.Did, m.At = "due", due
							}
						}
						add(m)
					}
				})
			}
		}
	}
	reads.Wait()
	group.Results, group.More = ownResults(matches)
	for name := range missed {
		group.Missed = append(group.Missed, name)
	}
	slices.Sort(group.Missed)
	return group
}

// ownResults orders matches, soonest dates first, and shows once what is on
// two pages. The page that comes first keeps it.
func ownResults(matches []ownMatch) (results []searchResult, more bool) {
	slices.SortStableFunc(matches, func(a, b ownMatch) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), strings.Compare(a.at, b.at), strings.Compare(a.Title, b.Title), strings.Compare(a.URL+a.Meta, b.URL+b.Meta))
	})
	seen := map[[2]string]bool{}
	for _, m := range matches {
		key := [2]string{m.Title, m.at}
		if m.at != "" && seen[key] || !strings.ContainsFunc(m.Title, visible) {
			continue
		}
		seen[key] = true
		if len(results) == searchLimit {
			return results, true
		}
		results = append(results, m.searchResult)
	}
	return results, false
}

// searchCalendars lists the viewer's connected calendars.
func (s *Service) searchCalendars(ctx context.Context, v viewer) []calendarSource {
	account := s.authenticatedAccountKey(v)
	if s.calendarConnections == nil || account == "" {
		return nil
	}
	sources, err := s.calendarConnections.sources(ctx, account)
	if err != nil && ctx.Err() == nil {
		slog.Error("search: load calendar connections", "error", err)
	}
	return sources
}

// find returns the next time each matching event happens, starting today. An
// event moved or renamed for one day is matched by what that day says.
func (d *calendarDocument) find(ctx context.Context, words []string, today time.Time, zone *time.Location) []agendaEntry {
	series := map[string][]*ical.Component{}
	var order []string
	for i, event := range d.calendar.Children {
		uid := (ical.Item{Component: event}).UID()
		if uid == "" {
			uid = "\x00" + strings.Repeat("x", i) // its own event
		}
		if series[uid] == nil {
			order = append(order, uid)
		}
		series[uid] = append(series[uid], event)
	}
	floating := d.floating
	if floating == nil {
		floating = zone
	}
	expander := ical.Expander{Floating: floating}
	var found []agendaEntry
	tried := 0
	for _, uid := range order {
		if !slices.ContainsFunc(series[uid], func(event *ical.Component) bool {
			return hasWords(words, (ical.Item{Component: event}).Summary())
		}) {
			continue
		}
		if tried++; tried > maxSearchSeries || ctx.Err() != nil {
			break
		}
		one := &ical.Calendar{Component: &ical.Component{Name: d.calendar.Name, Children: series[uid]}}
		for occurrence, err := range expander.Occurrences(one, today.AddDate(0, 0, -2), today.AddDate(0, 0, searchHorizon)) {
			if err != nil {
				continue
			}
			entry, ok := d.entry(occurrence, floating, zone)
			if ok && entry.Date >= today.Format(time.DateOnly) && hasWords(words, entry.Label) {
				found = append(found, entry)
				break
			}
		}
	}
	return found
}
