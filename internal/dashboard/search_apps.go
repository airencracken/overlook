// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/airencracken/comfylib/ui"
)

// Search looks in every app the viewer connected, each with the viewer's own
// key, and on their own dashboard (see own_search.go), and shows a few matches
// from each. Every app answers GET
// /api/v1/search in one shape with what its own search page would find.
//
// The page is plain HTML and needs no script. Overlook writes the apps that
// answer promptly in a fixed order, then each slower one as it arrives, so
// one app holds up only itself. What was searched for is never logged or
// kept: no error below carries the address that was asked, since it has the
// words in it.

const (
	searchLimit = 5
	// The apps' own bounds, the tightest of each: Witmoot takes 100
	// characters, Tidings 16 words and 300 bytes.
	searchMaxLength = 100
	searchMaxWords  = 16
	searchMaxBytes  = 300
	// searchTime is how long one app may take, and searchPause how long the
	// page waits for all of them before it shows the ones that answered.
	searchTime  = 3 * time.Second
	searchPause = 500 * time.Millisecond
)

// searchApp says how one app's matches read and where they are.
type searchApp struct {
	// all is the app's own search page.
	all func(base *url.URL, query string) *url.URL
	// result fills in the kind's title, text and meta, and returns its
	// address, or nil for a match Overlook cannot place.
	result func(base *url.URL, item searchItem, out *searchResult) *url.URL
}

// searchPage is an app's search page at path.
func searchPage(path string, more url.Values) func(*url.URL, string) *url.URL {
	return func(base *url.URL, query string) *url.URL {
		link := base.JoinPath(path)
		values := url.Values{"q": {query}}
		for key, value := range more {
			values[key] = value
		}
		link.RawQuery = values.Encode()
		return link
	}
}

var searchApps = map[string]searchApp{
	"tidings":   {all: searchPage("/", url.Values{"view": {"search"}}), result: tidingsResult},
	"imvault":   {all: searchPage("gallery", nil), result: imvaultResult},
	"witmoot":   {all: searchPage("search", nil), result: witmootResult},
	"folkweave": {all: searchPage("search", nil), result: folkweaveResult},
	"songstead": {all: searchPage("search", nil), result: songsteadResult},
}

func tidingsResult(base *url.URL, item searchItem, out *searchResult) *url.URL {
	if item.Kind != "story" || !item.numbered() {
		return nil
	}
	out.Title, out.Text, out.Meta = item.About, item.Text, item.From
	return base.JoinPath("story", string(item.Page))
}

func witmootResult(base *url.URL, item searchItem, out *searchResult) *url.URL {
	if item.Kind != "conversation" || !item.numbered() {
		return nil
	}
	out.Title, out.Meta, out.Did = item.About, "Started by "+item.From, "last post"
	if item.Group != "" {
		out.Meta += " in " + item.Group
	}
	return base.JoinPath("topics", string(item.Page))
}

var folkweavePhotoID = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)

func folkweaveResult(base *url.URL, item searchItem, out *searchResult) *url.URL {
	if !item.numbered() {
		return nil
	}
	out.Title = item.Text
	page := base.JoinPath("posts", string(item.Page))
	switch item.Kind {
	case "post":
		out.Meta = item.From + " posted"
		return page
	case "reply":
		out.Meta = item.From + " replied"
		return folkweaveReplyLink(base, string(item.Page), string(item.ID))
	case "photo":
		out.Meta = "Photo by " + item.From
		if folkweavePhotoID.MatchString(item.Photo) {
			return page.JoinPath("photos", item.Photo)
		}
	}
	return nil
}

func songsteadResult(base *url.URL, item searchItem, out *searchResult) *url.URL {
	if !item.numbered() {
		return nil
	}
	switch item.Kind {
	case "song":
		out.Title, out.Text, out.Meta = item.About, item.Text, "Shared by "+item.From
		if item.Group != "" {
			out.Meta += " with " + item.Group
		}
		return base.JoinPath("recommendations", string(item.Page))
	case "comment":
		out.Title, out.Meta = item.Text, item.From+" commented on "+item.About
		return songsteadCommentLink(base, string(item.Page), string(item.ID))
	}
	return nil
}

func imvaultResult(base *url.URL, item searchItem, out *searchResult) *url.URL {
	if thumb, ok := parseImvaultThumb(item.ThumbURL); ok && thumb.version != "" {
		out.Thumb = "/api/search/photos/" + thumb.id + "/" + thumb.version
	}
	switch item.Kind {
	case "album":
		if !validImvaultAlbum(string(item.ID)) {
			return nil
		}
		out.Title, out.Text, out.Meta, out.Did, out.album = item.About, item.Text, "Album by "+item.From, "made", true
		if item.Files != nil && *item.Files >= 0 {
			out.Meta += ", " + strconv.Itoa(*item.Files) + " " + plural(*item.Files, "item", "items")
		}
		return base.JoinPath("a", string(item.ID))
	case "photo", "clip":
		// Imvault searches only the member's own files.
		if !imvaultFileID.MatchString(string(item.ID)) {
			return nil
		}
		out.Title, out.Meta, out.Did = item.Text, "Your "+item.Kind, "added"
		if out.Title == "" {
			out.Title = item.About
		}
		if taken, err := time.Parse(time.DateOnly, item.Taken); err == nil {
			out.Did, out.At = "taken", taken
		}
		return base.JoinPath("f", string(item.ID))
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// searchID is an ID as an app sends it: a number, or text from Imvault.
type searchID string

func (id *searchID) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		return json.Unmarshal(raw, (*string)(id))
	}
	*id = searchID(raw)
	return nil
}

var searchNumber = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)

// searchItem is one match in GET /api/v1/search as the apps document it.
type searchItem struct {
	Kind     string     `json:"kind"`
	ID       searchID   `json:"id"`
	Page     searchID   `json:"page_id"`
	From     string     `json:"from"`
	Text     string     `json:"text"`
	About    string     `json:"about"`
	Group    string     `json:"group"`
	Photo    string     `json:"photo"`
	Taken    string     `json:"taken"`
	Files    *int       `json:"files"`
	ThumbURL string     `json:"thumb_url"`
	At       *time.Time `json:"at"`
}

func (i searchItem) numbered() bool {
	return searchNumber.MatchString(string(i.ID)) && searchNumber.MatchString(string(i.Page))
}

// clean makes every text in an item safe to show, or reports that it cannot.
func (i *searchItem) clean() bool {
	ok := true
	for _, text := range []struct {
		value *string
		limit int
	}{{&i.From, 100}, {&i.Text, 300}, {&i.About, 300}, {&i.Group, 100}} {
		shown, fine := sentText(*text.value, 1000, text.limit, true)
		*text.value, ok = shown, ok && fine
	}
	return ok && i.From != ""
}

// searchResult is one match as the page shows it.
type searchResult struct {
	URL, Title, Text, Meta string
	// Thumb is an Overlook address that shows the photo.
	Thumb string
	// Did says what happened At, such as "taken".
	Did string
	At  time.Time
	// When is At with its weekday and time, for a date to come.
	When  string
	album bool
}

func (r searchResult) Day() string { return cmp.Or(r.When, r.At.Format("Jan 2, 2006")) }
func (r searchResult) ISO() string { return r.At.Format(time.DateOnly) }

// searchState says how an app answered.
type searchState string

const (
	searchFound       searchState = "found"
	searchFailed      searchState = "failed"
	searchOlder       searchState = "older"
	searchApproval    searchState = "approval"
	searchRejected    searchState = "rejected"
	searchUnconnected searchState = "unconnected"
)

// searchGroup is one app's part of the page.
type searchGroup struct {
	ID, Name string
	State    searchState
	Results  []searchResult
	// All is the app's own search page for the same words, and Albums is
	// Imvault's albums page, which its search page leaves out.
	All, Albums string
	// More and Missed are the dashboard's: whether more matched, and the
	// calendars and task lists that could not be read.
	More   bool
	Missed []string
}

// searchName is what the page calls an app, or the viewer's own dashboard.
func searchName(id string) string {
	if id == ownSearch {
		return "your dashboard"
	}
	return appName(id)
}

// searchOrder puts the dashboard before the apps.
func searchOrder(id string) int {
	if id == ownSearch {
		return -1
	}
	return appOrder(id)
}

// find asks the app and checks its answer. Links are rebuilt on the
// configured origin, never taken from the reply.
func (c forYouClient) find(ctx context.Context, key, query string) (searchState, []searchResult) {
	address := c.base.JoinPath("api", "v1", "search")
	address.RawQuery = url.Values{"q": {query}, "limit": {strconv.Itoa(searchLimit)}}.Encode()
	state, raw := c.ask(ctx, key, address)
	if state != searchFound {
		return state, nil
	}
	var reply struct {
		Items []searchItem `json:"items"`
		More  *bool        `json:"more"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Items == nil || reply.More == nil || len(reply.Items) > searchLimit {
		return searchFailed, nil
	}
	return searchFound, c.results(reply.Items, time.Now())
}

// ask reads one JSON reply with the member's key, or says why there is none.
func (c forYouClient) ask(ctx context.Context, key string, address *url.URL) (searchState, []byte) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return searchFailed, nil
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Overlook")
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := c.client.Do(req)
	if err != nil {
		return searchFailed, nil
	}
	defer func() { _ = response.Body.Close() }()
	switch {
	case c.older(response):
		return searchOlder, nil
	case response.StatusCode == http.StatusUnauthorized:
		return searchRejected, nil
	case response.StatusCode == http.StatusForbidden && hubRefusal(response) == forYouApproval:
		return searchApproval, nil
	case response.StatusCode != http.StatusOK:
		return searchFailed, nil
	}
	if media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type")); err != nil || media != "application/json" {
		return searchFailed, nil
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, hubMaxJSON+1))
	if err != nil || len(raw) > hubMaxJSON {
		return searchFailed, nil
	}
	return searchFound, raw
}

// results leaves out, on its own, any match Overlook cannot show, and a
// repeated one.
func (c forYouClient) results(items []searchItem, now time.Time) []searchResult {
	var results []searchResult
	seen := map[string]bool{}
	for _, item := range items {
		if !item.clean() {
			continue
		}
		var result searchResult
		link := searchApps[c.app].result(c.base, item, &result)
		if link == nil || !strings.ContainsFunc(result.Title, visible) || seen[link.String()] {
			continue
		}
		result.URL = link.String()
		seen[result.URL] = true
		// A feed can date a story wrongly. It is shown without a date.
		if at := item.At; result.At.IsZero() && at != nil && at.Year() >= 1970 && at.Unix() > 0 && at.Before(now.Add(24*time.Hour)) {
			result.At = at.UTC()
		}
		results = append(results, result)
	}
	return results
}

// visible reports whether r leaves a mark, so that a link can be seen.
func visible(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) && !unicode.IsMark(r) }

// searchOne asks one app for the account.
func (s *Service) searchOne(ctx context.Context, set *appSet, account, app, query string) searchGroup {
	group := searchGroup{ID: app, Name: appName(app), State: searchFailed}
	client, key, err := set.appClient(ctx, account, app)
	if errors.Is(err, errHubNotConnected) {
		group.State = searchUnconnected
		return group
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("search: load connection", "app", app, "error", err)
		}
		return group
	}
	group.All = searchApps[app].all(client.base, query).String()
	ctx, cancel := context.WithTimeout(ctx, s.searchTime)
	defer cancel()
	group.State, group.Results = client.find(ctx, key, query)
	if app == "imvault" && slices.ContainsFunc(group.Results, func(r searchResult) bool { return r.album }) {
		group.Albums = client.base.JoinPath("albums").String()
	}
	return group
}

// searchWords reads what to look for, or explains why it cannot be.
func searchWords(raw string) (query, problem string) {
	values, err := url.ParseQuery(raw)
	query = strings.TrimSpace(values.Get("q"))
	switch {
	case err != nil || len(values["q"]) > 1 || !utf8.ValidString(query) || strings.ContainsFunc(query, unicode.IsControl):
		return "", "Overlook could not read that search. Type it again."
	case utf8.RuneCountInString(query) > searchMaxLength || len(query) > searchMaxBytes || len(strings.Fields(query)) > searchMaxWords:
		return "", "Search for up to 100 characters and 16 words."
	}
	return query, ""
}

// searchable lists the apps Overlook has an address for, in page order.
func (a *appSet) searchable() []string {
	var apps []string
	for _, id := range connectable {
		if a.address(id) != "" {
			apps = append(apps, id)
		}
	}
	return apps
}

// canSearchApps reports whether v has apps of their own to search.
func (s *Service) canSearchApps(v viewer) bool {
	return s.authenticatedAccountKey(v) != "" && len(s.apps().searchable()) > 0
}

var searchTemplate = template.Must(template.New("search.html").Funcs(template.FuncMap{"names": appNames}).ParseFS(assets, "search.html"))

// appNames joins the apps' names as a sentence does.
func appNames(groups []searchGroup, last string) string {
	names := make([]string, len(groups))
	for i, group := range groups {
		names[i] = group.Name
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " " + last + " " + names[len(names)-1]
}

// searchEnd is what the page says after the results.
type searchEnd struct {
	Found bool
	// By holds the apps without results by how they answered; an app that
	// answered with nothing is under "empty".
	By map[string][]searchGroup
	// Again is the address that offers to connect the apps again.
	Again string
	// Missed are the calendars and task lists that could not be read.
	Missed []string
}

func (s *Service) search(w http.ResponseWriter, r *http.Request) {
	v, set := currentViewer(r), s.apps()
	account := s.authenticatedAccountKey(v)
	d := v.Store.current()
	head := struct {
		Theme, Query, Problem string
		Palette               template.HTMLAttr
		SignedIn, Held        bool
		Apps                  []searchGroup
	}{Theme: d.Theme, Palette: ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage)), SignedIn: account != ""}
	head.Query, head.Problem = searchWords(r.URL.RawQuery)
	// Another site that could start searches here could time them, and so
	// learn whether a word is in somebody's private things.
	head.Held = head.Query != "" && r.Header.Get("Sec-Fetch-Site") == "cross-site"
	for _, app := range set.searchable() {
		head.Apps = append(head.Apps, searchGroup{ID: app, Name: appName(app)})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// A proxy that gathers the whole page first would undo the streaming.
	w.Header().Set("X-Accel-Buffering", "no")
	if head.Problem != "" {
		w.WriteHeader(http.StatusBadRequest)
	}
	write := func(part string, data any) bool {
		if err := searchTemplate.ExecuteTemplate(w, part, data); err != nil {
			slog.Debug("search page interrupted", "part", part) // the error could quote the page
			return false
		}
		return true
	}
	if !write("head", head) {
		return
	}
	if head.SignedIn && head.Query != "" && !head.Held && r.Method == http.MethodGet && len(head.Apps) > 0 {
		s.writeSearch(w, r, v, set, account, head.Query, write)
	}
	write("foot", nil)
}

// writeSearch asks every app at once, looks on the viewer's own dashboard, and writes what they answer.
func (s *Service) writeSearch(w http.ResponseWriter, r *http.Request, v viewer, set *appSet, account, query string, write func(string, any) bool) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	waiting := append([]string{ownSearch}, set.searchable()...)
	answers := make(chan searchGroup, len(waiting))
	for _, app := range waiting {
		go func() {
			if app == ownSearch {
				answers <- s.searchOwn(ctx, v, query, time.Now())
				return
			}
			answers <- s.searchOne(ctx, set, account, app, query)
		}()
	}
	end := searchEnd{By: map[string][]searchGroup{}}
	show := func(groups []searchGroup) bool {
		slices.SortFunc(groups, func(x, y searchGroup) int { return searchOrder(x.ID) - searchOrder(y.ID) })
		for _, group := range groups {
			waiting = slices.DeleteFunc(waiting, func(app string) bool { return app == group.ID })
			if len(group.Missed) > 0 {
				end.Missed = group.Missed
			}
			if len(group.Results) > 0 {
				end.Found = true
				if !write("group", group) {
					return false
				}
				continue
			}
			how := string(group.State)
			if group.State == searchFound {
				how = "empty"
			}
			end.By[how] = append(end.By[how], group)
		}
		if len(waiting) == 0 {
			return true
		}
		late := make([]searchGroup, len(waiting))
		for i, app := range waiting {
			late[i].Name = searchName(app)
		}
		if !write("waiting", late) {
			return false
		}
		_ = http.NewResponseController(w).Flush() // without it the page arrives whole
		return true
	}

	var prompt []searchGroup
	pause := time.NewTimer(s.searchPause)
	defer pause.Stop()
	for len(prompt) < len(waiting) {
		select {
		case group := <-answers:
			prompt = append(prompt, group)
			continue
		case <-pause.C:
		case <-ctx.Done():
			return
		}
		break
	}
	if !show(prompt) {
		return
	}
	for len(waiting) > 0 {
		select {
		case group := <-answers:
			if !show([]searchGroup{group}) {
				return
			}
		case <-ctx.Done():
			return
		}
	}
	var again []string
	for _, group := range end.By[string(searchApproval)] {
		again = append(again, group.ID)
	}
	if len(again) > 0 {
		end.Again = "/settings/apps?" + url.Values{"again": {strings.Join(again, " ")}}.Encode()
	}
	for _, groups := range end.By {
		slices.SortFunc(groups, func(x, y searchGroup) int { return searchOrder(x.ID) - searchOrder(y.ID) })
	}
	write("end", end)
}

// searchPhoto shows a thumbnail a search found, fetched with the viewer's own
// key, so Imvault decides each time whether they may see it.
func (s *Service) searchPhoto(w http.ResponseWriter, r *http.Request) {
	thumb := imvaultThumb{id: r.PathValue("id"), version: r.PathValue("version")}
	if !imvaultFileID.MatchString(thumb.id) || !imvaultThumbVersion.MatchString(thumb.version) {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "Photo not found."})
		return
	}
	conn, status, message := s.imvaultConnection(r.Context(), currentViewer(r))
	if message != "" {
		sendJSON(w, status, map[string]string{"error": message})
		return
	}
	tile, err := s.apps().imvault.tile(r.Context(), conn, thumb)
	if err != nil {
		status, message := imvaultFailure(err)
		sendJSON(w, status, map[string]string{"error": message})
		return
	}
	writeImvaultTile(w, tile)
}
