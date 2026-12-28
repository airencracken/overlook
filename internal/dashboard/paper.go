// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/airencracken/comfylib/ui"

	"github.com/airencracken/overlook/internal/familybook"
)

// The Sunday paper is one page of what a household shared with each other in
// a finished week, Sunday to Saturday. It is put together each time a member
// opens it, with that member's own keys, from GET /api/v1/shared, which every
// app answers in one shape. Nothing of it is kept, asking marks nothing in any
// app, and nobody is told that it was read.

const (
	paperLimit = 20
	// paperIssues is how many weeks back the papers go.
	paperIssues = 52
	// The longer sides, in pixels, of the photo at the top and of the others.
	paperLarge = 1400
	paperSmall = 800
	// paperMaxPhoto is the largest picture read from an app.
	paperMaxPhoto = 12 << 20
	paperPictures = 6
	// paperAlbum is how many photos make an album the week's main story.
	paperAlbum = 3
	// paperShort is the longest text shown large, and as a headline.
	paperShort = 110
)

// paperIssue is one paper. It comes out on Sunday and covers the week before.
type paperIssue struct {
	// Sunday is the start of that day in the reader's time zone.
	Sunday time.Time
}

// day is the start of the day n days after the paper came out.
func (i paperIssue) day(n int) time.Time {
	year, month, day := i.Sunday.Date()
	return startOfDay(year, month, day+n, i.Sunday.Location())
}

func (i paperIssue) from() time.Time  { return i.day(-7) }
func (i paperIssue) until() time.Time { return i.Sunday }

// startOfDay is midnight, or one o'clock where the clocks skip midnight.
func startOfDay(year int, month time.Month, day int, location *time.Location) time.Time {
	start := time.Date(year, month, day, 0, 0, 0, 0, location)
	if start.Hour() != 0 {
		return time.Date(year, month, day, 1, 0, 0, 0, location)
	}
	return start
}

func (i paperIssue) Date() string { return i.Sunday.Format("Sunday, January 2, 2006") }
func (i paperIssue) Day() string  { return i.Sunday.Format(time.DateOnly) }
func (i paperIssue) Week() string { return familybook.Span(i.from(), i.day(-1)) }

// latestPaper is the paper that is out on the day of at.
func latestPaper(at time.Time) paperIssue {
	year, month, day := at.Date()
	return paperIssue{startOfDay(year, month, day-int(at.Weekday()), at.Location())}
}

// paperFor finds the paper to open: the latest, or the one that was out on
// date. It reports false for a date with no paper.
func paperFor(date string, now time.Time) (paperIssue, bool) {
	latest := latestPaper(now)
	if date == "" {
		return latest, true
	}
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return latest, false
	}
	issue := latestPaper(startOfDay(day.Year(), day.Month(), day.Day(), now.Location()))
	return issue, !issue.Sunday.After(latest.Sunday) && !issue.Sunday.Before(latest.day(-7*paperIssues))
}

// paperItem is one thing in GET /api/v1/shared as the apps document it. Each
// app sends the fields that apply to it.
type paperItem struct {
	Kind    string     `json:"kind"`
	ID      searchID   `json:"id"`
	Page    searchID   `json:"page_id"`
	From    string     `json:"from"`
	To      []string   `json:"to"`
	People  []string   `json:"people"`
	Text    string     `json:"text"`
	Excerpt string     `json:"excerpt"`
	About   string     `json:"about"`
	Artist  string     `json:"artist"`
	Group   string     `json:"group"`
	Album   string     `json:"album_id"`
	Started bool       `json:"started"`
	At      *time.Time `json:"at"`
	Taken   string     `json:"taken_at"`
	Photos  []struct {
		ID     string `json:"id"`
		Alt    string `json:"alt"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"photos"`
	Event *struct {
		Title  string     `json:"title"`
		Place  string     `json:"place"`
		Starts *time.Time `json:"starts_at"`
	} `json:"event"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// paperText makes text another app sent safe to print, on one line.
func paperText(raw string, limit int) string {
	text, _ := itemText(familybook.Clean(raw), 4000, limit, true)
	return familybook.Clean(text)
}

func (i *paperItem) clean() {
	i.From, i.About, i.Artist, i.Group = paperText(i.From, 100), paperText(i.About, 240), paperText(i.Artist, 200), paperText(i.Group, 120)
	i.Text, i.Excerpt = paperText(i.Text, 1200), paperText(i.Excerpt, 400)
	for _, names := range []*[]string{&i.To, &i.People} {
		var shown []string
		for _, name := range (*names)[:min(12, len(*names))] {
			if name = paperText(name, 100); name != "" {
				shown = append(shown, name)
			}
		}
		*names = shown
	}
}

func (i paperItem) numbered() bool {
	return searchNumber.MatchString(string(i.ID)) && searchNumber.MatchString(string(i.Page))
}

// paperPhoto is a picture in the paper. Its address is Overlook's own.
type paperPhoto struct {
	Src, Large, URL, Alt, Caption, Who string
	Width, Height                      int
	Clip                               bool
	Day                                string
	album                              string
	albumURL                           string
}

type paperPost struct {
	URL, Headline, Text, Who, Day string
	// Short says the text is a line or two, shown large.
	Short bool
	Photo *paperPhoto
	// More counts the photos that are only in the post itself.
	More int
}

type paperSong struct{ URL, Title, Artist, Note, Who, Group string }

type paperStory struct{ URL, Title, Source, Excerpt, Note, Who string }

type paperTalk struct {
	URL, Title, Board, Who string
	New                    bool
}

type paperPlan struct{ Time, Title, Place, URL, Calendar string }

type paperDay struct {
	Day   string
	Plans []paperPlan
}

// paperLead is what the week's main story shows.
type paperLead struct {
	Kicker, Headline, Text, Who, Day, URL string
	Photo                                 *paperPhoto
	Beside                                []*paperPhoto
	// Caption is what the photo's own caption says, unless it is the headline.
	Caption string
}

type paperApp struct {
	ID, Name, URL string
}

// paperPage is everything the template prints.
type paperPage struct {
	Theme, Name          string
	Palette              template.HTMLAttr
	Problem              string
	SignedIn, Ask, Empty bool
	Issue                paperIssue
	Zone, ZoneQuery      string
	Older, Newer         string
	Apps                 []paperApp

	Lead *paperLead
	// Heard holds short posts printed beside the main story.
	Heard   []paperPost
	Posts   []paperPost
	Photos  []*paperPhoto
	Songs   []paperSong
	Stories []paperStory
	Talks   []paperTalk
	Week    []paperDay

	// By holds the apps that added nothing because they could not, by why.
	By       map[string][]searchGroup
	Again    string
	More     []paperApp
	Warnings []string
}

// paperPart is one app's answer.
type paperPart struct {
	app   string
	base  *url.URL
	state searchState
	items []paperItem
	more  bool
}

// shared asks the app what was shared during the paper's week.
func (c forYouClient) shared(ctx context.Context, key string, issue paperIssue) (searchState, []paperItem, bool) {
	return c.sharedBy(ctx, key, issue, false)
}

// sharedBy asks by when things were shared, or by when photos were taken. A
// camera date is a wall time, so that asks for the reader's own days as written.
func (c forYouClient) sharedBy(ctx context.Context, key string, issue paperIssue, taken bool) (searchState, []paperItem, bool) {
	address := c.base.JoinPath("api", "v1", "shared")
	query := url.Values{"from": {issue.from().UTC().Format(time.RFC3339)}, "until": {issue.until().UTC().Format(time.RFC3339)},
		"limit": {strconv.Itoa(paperLimit)}}
	if taken {
		query.Set("from", issue.from().Format(time.RFC3339))
		query.Set("until", issue.until().Format(time.RFC3339))
		query.Set("by", "taken")
	}
	address.RawQuery = query.Encode()
	state, raw := c.ask(ctx, key, address)
	if state != searchFound {
		return state, nil, false
	}
	var reply struct {
		Items []paperItem `json:"items"`
		More  *bool       `json:"more"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Items == nil || reply.More == nil || len(reply.Items) > paperLimit {
		return searchFailed, nil, false
	}
	var items []paperItem
	seen := map[string]bool{}
	for _, item := range reply.Items {
		item.clean()
		if taken {
			// One that cannot be read is in the year 1, outside every week.
			at, _ := time.ParseInLocation("2006-01-02T15:04:05", item.Taken, issue.Sunday.Location())
			item.At = &at
		}
		name := item.Kind + "\n" + string(item.ID)
		if item.From == "" || item.At == nil || item.At.Before(issue.from()) || !item.At.Before(issue.until()) || seen[name] {
			continue
		}
		seen[name] = true
		items = append(items, item)
	}
	return searchFound, items, *reply.More
}

func (s *Service) paperPart(ctx context.Context, set *appSet, account, app string, issue paperIssue) paperPart {
	part := paperPart{app: app, state: searchFailed}
	client, key, err := set.appClient(ctx, account, app)
	if errors.Is(err, errHubNotConnected) {
		part.state = searchUnconnected
		return part
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("paper: load connection", "app", app, "error", err)
		}
		return part
	}
	part.base = client.base
	part.state, part.items, part.more = client.shared(ctx, key, issue)
	return part
}

var paperTemplate = template.Must(template.New("paper.html").Funcs(template.FuncMap{"names": appNames, "add": func(a, b int) int { return a + b }}).ParseFS(assets, "paper.html"))

// paper shows one Sunday's paper to the member it was put together for.
func (s *Service) paper(w http.ResponseWriter, r *http.Request) {
	v, set := currentViewer(r), s.apps()
	account := s.authenticatedAccountKey(v)
	d := v.Store.current()
	var parts map[string]paperPart
	page := paperPage{Theme: d.Theme, Palette: ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage)), Name: v.Name, SignedIn: account != "", By: map[string][]searchGroup{}}
	for _, app := range set.searchable() {
		page.Apps = append(page.Apps, paperApp{ID: app, Name: appName(app)})
	}
	status := http.StatusOK
	query, err := url.ParseQuery(r.URL.RawQuery)
	zone := query.Get("zone")
	switch {
	case !page.SignedIn || len(page.Apps) == 0:
	case err != nil || len(query["zone"]) > 1 || len(query["date"]) > 1 || zone != "" && !validPageTimeZone(zone):
		status, page.Problem = http.StatusBadRequest, "Overlook could not read that address."
	case zone == "":
		// Only the browser knows where the reader is, and so when their week ends.
		page.Ask = true
	default:
		location, _ := time.LoadLocation(zone)
		issue, ok := paperFor(query.Get("date"), s.now().In(location))
		page.Issue, page.Zone, page.ZoneQuery = issue, zone, url.Values{"zone": {zone}}.Encode()
		if !ok {
			status, page.Problem = http.StatusNotFound, "There is no paper for that date. They go back a year, and each comes out on Sunday."
			break
		}
		latest := latestPaper(s.now().In(location))
		if issue.Sunday.Before(latest.Sunday) {
			page.Newer = "/paper?" + url.Values{"zone": {zone}, "date": {issue.day(7).Format(time.DateOnly)}}.Encode()
		}
		if older := issue.day(-7); !older.Before(latest.day(-7 * paperIssues)) {
			page.Older = "/paper?" + url.Values{"zone": {zone}, "date": {older.Format(time.DateOnly)}}.Encode()
		}
		if r.Method == http.MethodGet {
			parts = s.fillPaper(r.Context(), &page, v, set, account)
		}
	}
	// The paper goes out before the corner for an earlier year is looked for,
	// so the corner never holds it up.
	var out bytes.Buffer
	if err := paperTemplate.Execute(&out, page); err != nil {
		slog.Error("paper: write the page") // the error could quote what people wrote
		http.Error(w, "Could not put the paper together.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no") // as for search
	w.WriteHeader(status)
	_, _ = w.Write(out.Bytes())
	if parts != nil {
		_ = http.NewResponseController(w).Flush()
		if corner := s.paperYear(r.Context(), set, account, page.Issue, parts); corner != nil {
			s.paperRest(w, "year", corner)
		}
	}
	s.paperRest(w, "end", page)
}

func (s *Service) paperRest(w http.ResponseWriter, part string, data any) {
	if err := paperTemplate.ExecuteTemplate(w, part, data); err != nil {
		slog.Debug("paper interrupted", "part", part) // the error could quote the page
	}
}

// fillPaper asks every app and the reader's calendars at once, and returns what
// the apps sent.
func (s *Service) fillPaper(ctx context.Context, page *paperPage, v viewer, set *appSet, account string) map[string]paperPart {
	ctx, cancel := context.WithTimeout(ctx, s.searchTime)
	defer cancel()
	answers := make(chan paperPart, len(page.Apps))
	for _, app := range page.Apps {
		go func() { answers <- s.paperPart(ctx, set, account, app.ID, page.Issue) }()
	}
	type plans struct {
		events   []agendaEntry
		warnings []string
	}
	calendars := make(chan plans, 1)
	go func() {
		events, warnings := s.paperCalendars(ctx, v, page.Issue)
		calendars <- plans{events, warnings}
	}()
	parts := map[string]paperPart{}
	for range page.Apps {
		part := <-answers
		parts[part.app] = part
	}
	calendar := <-calendars
	page.Warnings = calendar.warnings

	var again []string
	for i, app := range page.Apps {
		part := parts[app.ID]
		if part.base != nil {
			page.Apps[i].URL = part.base.String()
		}
		if part.state != searchFound {
			page.By[string(part.state)] = append(page.By[string(part.state)], searchGroup{ID: app.ID, Name: app.Name})
			if part.state == searchApproval {
				again = append(again, app.ID)
			}
		}
		if part.more {
			page.More = append(page.More, page.Apps[i])
		}
	}
	if len(again) > 0 {
		page.Again = "/settings/apps?" + url.Values{"again": {strings.Join(again, " ")}}.Encode()
	}
	page.lay(parts, calendar.events)
	return parts
}

// paperCalendars reads what every agenda on the reader's own pages has for the
// week the paper opens.
func (s *Service) paperCalendars(ctx context.Context, v viewer, issue paperIssue) ([]agendaEntry, []string) {
	var events []agendaEntry
	var warnings []string
	first, last := issue.Day(), issue.day(7).Format(time.DateOnly)
	seen := map[string]bool{}
	for _, dashboardPage := range v.Store.current().Pages {
		for _, widget := range dashboardPage.Widgets {
			if widget.Kind != "agenda" {
				continue
			}
			data := s.readUpcomingDates(ctx, v, pageWidget(dashboardPage, widget), issue.Sunday)
			for _, warning := range data.Warnings {
				if !slices.Contains(warnings, warning) {
					warnings = append(warnings, warning)
				}
			}
			for _, event := range data.Events {
				if event.StartsAt != nil {
					local := event.StartsAt.In(issue.Sunday.Location())
					event.StartsAt, event.Date = &local, local.Format(time.DateOnly)
				}
				name := event.Date + "\n" + event.Label
				if event.Date < first || event.Date >= last || seen[name] {
					continue
				}
				seen[name] = true
				events = append(events, event)
			}
		}
	}
	return events, warnings
}

// lay places what the apps sent on the page.
func (p *paperPage) lay(parts map[string]paperPart, events []agendaEntry) {
	photos, plans := p.read(parts, "Monday")
	p.Week = paperWeek(append(events, plans...))
	p.chooseLead(photos)
	p.fillSide()
	p.Empty = p.Lead == nil && len(p.Heard)+len(p.Posts)+len(p.Photos)+len(p.Songs)+len(p.Stories)+len(p.Talks) == 0
}

// read turns what the apps sent into the paper's posts, songs, stories and
// conversations, dated as layout says, and returns the photos and plans.
func (p *paperPage) read(parts map[string]paperPart, layout string) ([]*paperPhoto, []agendaEntry) {
	zone := p.Issue.Sunday.Location()
	day := func(at time.Time) string { return at.In(zone).Format(layout) }
	var events []agendaEntry
	var photos []*paperPhoto
	for _, item := range parts["imvault"].items {
		if photo := imvaultPhoto(parts["imvault"].base, item); photo != nil {
			photo.Day = day(*item.At)
			photos = append(photos, photo)
		}
	}
	for _, item := range parts["folkweave"].items {
		if item.Kind != "post" || !item.numbered() {
			continue
		}
		link := parts["folkweave"].base.JoinPath("posts", string(item.Page)).String()
		post := paperPost{URL: link, Who: item.From, Day: day(*item.At)}
		post.Headline, post.Text = headline(item.Text)
		post.Short = post.Text == ""
		for _, photo := range item.Photos {
			if !folkweavePhotoPath.MatchString("/photos/"+photo.ID) || photo.Width < 1 || photo.Height < 1 {
				continue
			}
			if post.Photo != nil {
				post.More++
				continue
			}
			alt := paperText(photo.Alt, 300)
			post.Photo = &paperPhoto{Src: "/api/paper/photos/folkweave/" + photo.ID + "/small", Large: "/api/paper/photos/folkweave/" + photo.ID + "/large", URL: link,
				Alt: alt, Caption: alt, Who: item.From, Day: post.Day, Width: photo.Width, Height: photo.Height}
		}
		if e := item.Event; e != nil && e.Starts != nil {
			title := paperText(e.Title, 160)
			starts := e.Starts.In(zone)
			if title != "" && !starts.Before(p.Issue.Sunday) && starts.Before(p.Issue.day(7)) {
				events = append(events, agendaEntry{AgendaEvent: AgendaEvent{Label: title, Date: starts.Format(time.DateOnly)}, StartsAt: &starts, Calendar: paperText(e.Place, 160), link: link})
			}
			if post.Headline == "" {
				post.Headline = title
			}
		}
		if post.Headline == "" && post.Text == "" && post.Photo == nil {
			continue
		}
		p.Posts = append(p.Posts, post)
	}
	for _, item := range parts["songstead"].items {
		if item.Kind != "song" || !item.numbered() || item.About == "" {
			continue
		}
		p.Songs = append(p.Songs, paperSong{URL: parts["songstead"].base.JoinPath("recommendations", string(item.Page)).String(),
			Title: item.About, Artist: item.Artist, Note: item.Text, Who: item.From, Group: item.Group})
	}
	for _, item := range parts["tidings"].items {
		if item.Kind != "story" || !item.numbered() || item.About == "" {
			continue
		}
		story := paperStory{URL: parts["tidings"].base.JoinPath("story", string(item.Page)).String(), Title: item.About, Source: item.Group,
			Excerpt: item.Excerpt, Note: item.Text, Who: item.From}
		if len(item.To) > 0 {
			story.Who += ", to " + listNames(item.To)
		}
		p.Stories = append(p.Stories, story)
	}
	for _, item := range parts["witmoot"].items {
		if item.Kind != "conversation" || !item.numbered() || item.About == "" {
			continue
		}
		talk := paperTalk{URL: parts["witmoot"].base.JoinPath("topics", string(item.Page)).String(), Title: item.About, Board: item.Group, New: item.Started, Who: item.From}
		if len(item.People) > 0 {
			talk.Who = listNames(item.People)
		}
		p.Talks = append(p.Talks, talk)
	}
	return photos, events
}

func imvaultPhoto(base *url.URL, item paperItem) *paperPhoto {
	if item.Kind != "photo" && item.Kind != "clip" || !imvaultFileID.MatchString(string(item.ID)) || item.Width < 1 || item.Height < 1 {
		return nil
	}
	id := string(item.ID)
	photo := &paperPhoto{Src: "/api/paper/photos/imvault/" + id + "/small", Large: "/api/paper/photos/imvault/" + id + "/large", URL: base.JoinPath("f", id).String(),
		Alt: item.Text, Caption: item.Text, Who: item.From, Width: item.Width, Height: item.Height, Clip: item.Kind == "clip"}
	if photo.Alt == "" {
		photo.Alt = "A " + item.Kind + " by " + item.From
	}
	if item.Group != "" && validImvaultAlbum(item.Album) {
		photo.album, photo.albumURL = item.Group, base.JoinPath("a", item.Album).String()
	}
	return photo
}

// headline takes the first sentence of what somebody wrote, when it is short
// enough to be one, and leaves the rest. Text that is short altogether is all
// headline, and text with no short first sentence has none.
func headline(text string) (string, string) {
	runes := []rune(text)
	if len(runes) <= paperShort {
		return text, ""
	}
	for i := range min(paperShort, len(runes)-1) {
		if strings.ContainsRune(".!?…", runes[i]) && runes[i+1] == ' ' && i >= 12 {
			return strings.TrimSuffix(string(runes[:i+1]), "."), strings.TrimSpace(string(runes[i+1:]))
		}
	}
	return "", text
}

// listNames joins names as a sentence does.
func listNames(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// paperWeek sorts plans into days, all-day ones first.
func paperWeek(events []agendaEntry) []paperDay {
	slices.SortStableFunc(events, func(a, b agendaEntry) int {
		if a.Date != b.Date {
			return strings.Compare(a.Date, b.Date)
		}
		if a.StartsAt == nil || b.StartsAt == nil {
			return boolOrder(a.StartsAt != nil) - boolOrder(b.StartsAt != nil)
		}
		return a.StartsAt.Compare(*b.StartsAt)
	})
	var week []paperDay
	last := ""
	for _, event := range events {
		date, err := time.Parse(time.DateOnly, event.Date)
		if err != nil {
			continue
		}
		if event.Date != last {
			week, last = append(week, paperDay{Day: date.Format("Monday 2")}), event.Date
		}
		plan := paperPlan{Title: event.Label, URL: event.link}
		if event.StartsAt != nil {
			plan.Time = event.StartsAt.Format("3:04 PM")
		}
		if event.link != "" {
			plan.Place = event.Calendar
		} else {
			plan.Calendar = event.Calendar
		}
		week[len(week)-1].Plans = append(week[len(week)-1].Plans, plan)
	}
	return week
}

func boolOrder(b bool) int {
	if b {
		return 1
	}
	return 0
}

// chooseLead picks the main story by what it is, never by how much anybody
// liked or answered it: an album of the week, then the longest post with a
// photo, then a photo alone, then the longest post, then a story. The other
// photos follow in the order the app gave, which takes turns between people.
func (p *paperPage) chooseLead(photos []*paperPhoto) {
	albums := map[string][]*paperPhoto{}
	best := ""
	for _, photo := range photos {
		if photo.albumURL == "" || photo.Clip {
			continue
		}
		albums[photo.albumURL] = append(albums[photo.albumURL], photo)
		if len(albums[photo.albumURL]) > len(albums[best]) {
			best = photo.albumURL
		}
	}
	post := func(withPhoto bool) int {
		found, length := -1, 0
		for i, one := range p.Posts {
			if (one.Photo != nil || !withPhoto) && len(one.Headline)+len(one.Text) > length {
				found, length = i, len(one.Headline)+len(one.Text)
			}
		}
		return found
	}
	still := slices.IndexFunc(photos, func(photo *paperPhoto) bool { return !photo.Clip })
	switch i := post(true); {
	case len(albums[best]) >= paperAlbum:
		album := albums[best]
		// The widest photo suits the top of a page.
		wide := 0
		for i, photo := range album {
			if photo.Width*album[wide].Height > album[wide].Width*photo.Height {
				wide = i
			}
		}
		top := album[wide]
		rest := slices.Delete(slices.Clone(album), wide, wide+1)
		var names []string
		for _, photo := range album {
			if !slices.Contains(names, photo.Who) {
				names = append(names, photo.Who)
			}
		}
		p.Lead = &paperLead{Kicker: "The album of the week", Headline: top.album, Who: "Photos by " + listNames(names), URL: best, Photo: top, Caption: top.Caption, Beside: rest[:min(3, len(rest))]}
		photos = slices.DeleteFunc(photos, func(photo *paperPhoto) bool { return photo == top || slices.Contains(p.Lead.Beside, photo) })
	case i >= 0:
		p.leadPost(i)
	case still >= 0:
		photo := photos[still]
		p.Lead = &paperLead{Kicker: "Picture of the week", Headline: photo.Caption, Who: "Photo by " + photo.Who, URL: photo.URL, Photo: photo}
		if photo.Caption == "" {
			p.Lead.Headline = "From " + photo.Who
		}
		photos = slices.Delete(photos, still, still+1)
	default:
		if i := post(false); i >= 0 {
			p.leadPost(i)
		} else if len(p.Stories) > 0 {
			story := p.Stories[0]
			p.Lead = &paperLead{Kicker: story.Source, Headline: story.Title, Text: story.Excerpt, Who: "Sent by " + story.Who, URL: story.URL}
			if story.Note != "" {
				p.Lead.Text = "“" + story.Note + "”"
			}
			p.Stories = p.Stories[1:]
		}
	}
	p.Photos = photos[:min(paperPictures, len(photos))]
}

// fillSide moves short posts beside a main story with a picture when plans and
// conversations leave room there.
func (p *paperPage) fillSide() {
	if p.Lead == nil || p.Lead.Photo == nil {
		return
	}
	room := 6 - len(p.Talks)
	for _, day := range p.Week {
		room -= len(day.Plans)
	}
	p.Posts = slices.DeleteFunc(p.Posts, func(post paperPost) bool {
		if room <= 0 || len(p.Heard) == 3 || !post.Short || post.Photo != nil {
			return false
		}
		room--
		p.Heard = append(p.Heard, post)
		return true
	})
}

func (p *paperPage) leadPost(i int) {
	post := p.Posts[i]
	p.Lead = &paperLead{Headline: post.Headline, Text: post.Text, Who: post.Who, Day: post.Day, URL: post.URL, Photo: post.Photo}
	if post.Photo != nil {
		p.Lead.Caption = post.Photo.Caption
	}
	if p.Lead.Headline == "" {
		p.Lead.Headline = "A few words from " + post.Who
	}
	p.Posts = slices.Delete(p.Posts, i, i+1)
}

// paperPhoto shows one photo in the paper, fetched with the viewer's own key,
// so the app decides each time whether they may see it.
func (s *Service) paperPhoto(w http.ResponseWriter, r *http.Request) {
	missing := func() { sendJSON(w, http.StatusNotFound, map[string]string{"error": "Photo not found."}) }
	app, id := r.PathValue("app"), r.PathValue("id")
	longest, ok := map[string]int{"small": paperSmall, "large": paperLarge}[r.PathValue("size")]
	var addresses func(base *url.URL) []*url.URL
	switch {
	case !ok:
	case app == "imvault" && imvaultFileID.MatchString(id):
		// A clip or an animation has no still preview, only a thumbnail.
		addresses = func(base *url.URL) []*url.URL {
			return []*url.URL{base.JoinPath("f", id, "preview"), base.JoinPath("f", id, "thumb")}
		}
	case app == "folkweave" && folkweavePhotoPath.MatchString("/photos/"+id):
		addresses = func(base *url.URL) []*url.URL {
			address := base.JoinPath("photos", id)
			address.RawQuery = "width=960"
			return []*url.URL{address}
		}
	}
	account := s.authenticatedAccountKey(currentViewer(r))
	if addresses == nil || account == "" {
		missing()
		return
	}
	client, key, err := s.apps().appClient(r.Context(), account, app)
	if err != nil {
		if !errors.Is(err, errHubNotConnected) {
			slog.Error("paper: load connection", "app", app, "error", err)
		}
		missing()
		return
	}
	select {
	case s.paperPhotos <- struct{}{}:
		defer func() { <-s.paperPhotos }()
	case <-r.Context().Done():
		return
	}
	for _, address := range addresses(client.base) {
		raw, err := client.picture(r.Context(), key, address)
		if err != nil {
			continue
		}
		if drawn, err := familybook.Redraw(raw, longest); err == nil {
			writeImvaultTile(w, imvaultTile{contentType: "image/jpeg", body: drawn})
			return
		}
	}
	missing()
}

// picture reads a JPEG or PNG with the member's key.
func (c forYouClient) picture(ctx context.Context, key string, address *url.URL) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "image/jpeg, image/png")
	req.Header.Set("User-Agent", "Overlook")
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := c.client.Do(req)
	if err != nil {
		return nil, errHubUnavailable
	}
	defer func() { _ = response.Body.Close() }()
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || response.StatusCode != http.StatusOK || media != "image/jpeg" && media != "image/png" || response.ContentLength > paperMaxPhoto {
		return nil, errHubReply
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, paperMaxPhoto+1))
	if err != nil || len(raw) > paperMaxPhoto {
		return nil, errHubReply
	}
	return raw, nil
}
