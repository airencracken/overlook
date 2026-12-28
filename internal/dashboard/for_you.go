// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

// Today's "For you" card lists what people in the household sent or said to
// the viewer. Tidings, Folkweave and Songstead answer GET /api/v1/for-you in
// one shape, each leaving out what the viewer has already dealt with there.
// Overlook reads one app a request, so a slow or broken one holds up only
// itself, and asking marks nothing as seen. Witmoot's mentions come from its
// unread list, which the page already has.

const (
	forYouLimit = 10
	// forYouApproval is the error an app gives a key whose owner approved less
	// than this list shows.
	forYouApproval = "approval_needed"
)

// forYouApp says how one app's items link into it.
type forYouApp struct {
	// waiting is the app's own page of what is listed here.
	waiting func(base *url.URL) *url.URL
	// links has one entry for each kind the app lists.
	links map[string]func(base *url.URL, page, id string) *url.URL
}

func folkweaveReplyLink(base *url.URL, page, id string) *url.URL {
	link := base.JoinPath("posts", page)
	link.Fragment = "reply-" + id
	return link
}

func songsteadCommentLink(base *url.URL, page, id string) *url.URL {
	link := base.JoinPath("recommendations", page)
	link.Fragment = "comment-" + id
	return link
}

var forYouApps = map[string]forYouApp{
	"tidings": {
		waiting: func(base *url.URL) *url.URL { return base.JoinPath("shared") },
		links: map[string]func(*url.URL, string, string) *url.URL{
			"story": func(base *url.URL, page, _ string) *url.URL {
				link := base.JoinPath("story", page)
				link.RawQuery = url.Values{"return_to": {"/shared"}}.Encode()
				return link
			},
		},
	},
	"folkweave": {
		waiting: func(base *url.URL) *url.URL {
			link := base.JoinPath("replies")
			link.RawQuery = "new=1"
			return link
		},
		links: map[string]func(*url.URL, string, string) *url.URL{"reply": folkweaveReplyLink, "followed": folkweaveReplyLink},
	},
	"songstead": {
		waiting: func(base *url.URL) *url.URL { return base.JoinPath("shelf") },
		links: map[string]func(*url.URL, string, string) *url.URL{
			"song":    func(base *url.URL, page, _ string) *url.URL { return base.JoinPath("recommendations", page) },
			"comment": songsteadCommentLink, "answer": songsteadCommentLink,
		},
	},
}

// forYouReply is GET /api/v1/for-you as the apps document it.
type forYouReply struct {
	Items []struct {
		Kind  string     `json:"kind"`
		ID    int64      `json:"id"`
		Page  int64      `json:"page_id"`
		From  string     `json:"from"`
		Text  string     `json:"text"`
		About string     `json:"about"`
		Group string     `json:"group"`
		At    *time.Time `json:"at"`
	} `json:"items"`
	More *bool `json:"more"`
}

// forYouList is what Today shows from one app.
type forYouList struct {
	Items []forYouItem `json:"items"`
	More  bool         `json:"more"`
	URL   string       `json:"url"`
	// Reconnect says the viewer approved this connection before the app could
	// show these, and has to approve it again to see them.
	Reconnect bool `json:"reconnect,omitempty"`
}

type forYouItem struct {
	Kind  string    `json:"kind"`
	From  string    `json:"from"`
	Text  string    `json:"text"`
	About string    `json:"about"`
	Group string    `json:"group,omitempty"`
	At    time.Time `json:"at"`
	URL   string    `json:"url"`
}

// forYouClient is an app's client as far as this list and search need it.
type forYouClient struct {
	app    string
	base   *url.URL
	client *http.Client
	reads  *singleflight.Group
}

// appClient finds the client and the account's key for app.
func (a *appSet) appClient(ctx context.Context, account, app string) (forYouClient, string, error) {
	conn, err := a.connection(ctx, account, app)
	if err != nil {
		return forYouClient{}, "", err
	}
	if app == "tidings" {
		return forYouClient{app, a.tidings.base, a.tidings.client, &a.tidings.reads}, conn.key, nil
	}
	if app == "imvault" {
		return forYouClient{app, a.imvault.base, a.imvault.client, &a.imvault.reads}, conn.key, nil
	}
	hub := a.hubs.client(app)
	return forYouClient{app, hub.base, hub.client, &hub.reads}, conn.key, nil
}

func (c forYouClient) list(ctx context.Context, key string) (forYouList, error) {
	return joinFetch(ctx, c.reads, "for-you\n"+keyID(key), func(ctx context.Context) (forYouList, error) {
		return c.fetch(ctx, key)
	})
}

func (c forYouClient) empty() forYouList {
	return forYouList{Items: []forYouItem{}, URL: forYouApps[c.app].waiting(c.base).String()}
}

func (c forYouClient) fetch(ctx context.Context, key string) (forYouList, error) {
	address := c.base.JoinPath("api", "v1", "for-you")
	address.RawQuery = url.Values{"limit": {strconv.Itoa(forYouLimit)}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return forYouList{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Overlook")
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := c.client.Do(req)
	if err != nil {
		return forYouList{}, errHubUnavailable
	}
	defer func() { _ = response.Body.Close() }()
	if c.older(response) {
		return c.empty(), nil
	}
	if response.StatusCode == http.StatusForbidden && hubRefusal(response) == forYouApproval {
		list := c.empty()
		list.Reconnect = true
		return list, nil
	}
	if err := hubStatus(response.StatusCode); err != nil {
		return forYouList{}, err
	}
	if media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type")); err != nil || media != "application/json" {
		return forYouList{}, errHubReply
	}
	var reply forYouReply
	raw, err := io.ReadAll(io.LimitReader(response.Body, hubMaxJSON+1))
	if err != nil || len(raw) > hubMaxJSON || json.Unmarshal(raw, &reply) != nil {
		return forYouList{}, errHubReply
	}
	return c.check(reply, time.Now())
}

// older reports an app release without this list: it has no such page, or, in
// Tidings, takes the request for a visitor's and sends it to sign in.
func (c forYouClient) older(response *http.Response) bool {
	if response.StatusCode == http.StatusNotFound {
		return true
	}
	location, err := url.Parse(response.Header.Get("Location"))
	return c.app == "tidings" && response.StatusCode == http.StatusSeeOther && err == nil && strings.HasSuffix(location.Path, "/login")
}

// sentText cleans text another member wrote and leaves only the site of each
// web address in it. Links are shortened before cleaning as well as after, so
// a stray character in an address neither hides it nor saves half of it.
func sentText(raw string, sourceMax, displayMax int, optional bool) (string, bool) {
	clean, ok := itemText(shortLinks(raw), sourceMax, displayMax, optional)
	return shortLinks(clean), ok
}

// check accepts only the documented shape. An item Overlook cannot show is
// left out on its own, and a repeated one keeps its first appearance. Links are
// rebuilt on the configured origin from the numbers in the reply.
func (c forYouClient) check(reply forYouReply, now time.Time) (forYouList, error) {
	if reply.Items == nil || reply.More == nil || len(reply.Items) > forYouLimit {
		return forYouList{}, errHubReply
	}
	list := c.empty()
	list.More = *reply.More
	type place struct {
		kind string
		id   int64
	}
	seen := map[place]bool{}
	for _, raw := range reply.Items {
		link := forYouApps[c.app].links[raw.Kind]
		from, fromOK := sentText(raw.From, 200, 100, false)
		text, textOK := sentText(raw.Text, 1000, 280, true)
		about, aboutOK := sentText(raw.About, 1000, 300, true)
		group, groupOK := sentText(raw.Group, 200, 100, true)
		if link == nil || raw.ID < 1 || raw.Page < 1 || seen[place{raw.Kind, raw.ID}] || !fromOK || !textOK || !aboutOK || !groupOK ||
			raw.At == nil || raw.At.Year() < 2000 || raw.At.After(now.Add(24*time.Hour)) {
			continue
		}
		seen[place{raw.Kind, raw.ID}] = true
		list.Items = append(list.Items, forYouItem{Kind: raw.Kind, From: from, Text: text, About: about, Group: group, At: raw.At.UTC(),
			URL: link(c.base, strconv.FormatInt(raw.Page, 10), strconv.FormatInt(raw.ID, 10)).String()})
	}
	return list, nil
}

// forYou answers with what waits for the viewer in one app.
func (s *Service) forYou(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	account := s.authenticatedAccountKey(currentViewer(r))
	if _, listed := forYouApps[app]; !listed || account == "" {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "That app lists nothing here."})
		return
	}
	client, key, err := s.apps().appClient(r.Context(), account, app)
	if errors.Is(err, errHubNotConnected) {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "Connect " + appName(app) + " in Settings first."})
		return
	}
	if err != nil {
		slog.Error("for you: load connection", "app", app, "error", err)
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "Could not load your " + appName(app) + " connection."})
		return
	}
	list, err := client.list(r.Context(), key)
	if err != nil {
		sendJSON(w, http.StatusBadGateway, map[string]string{"error": "Could not check " + appName(app) + "."})
		return
	}
	sendJSON(w, http.StatusOK, list)
}
