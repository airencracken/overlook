// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/suite"
	"golang.org/x/sync/singleflight"
)

const tidingsShelfLimit = 12
const tidingsShelfTTL = 30 * time.Second

type TidingsConnection struct {
	base *url.URL
	// tokens come from OVERLOOK_TIDINGS_FILE and connections from Overlook
	// itself; an account connected both ways uses the second.
	tokens      map[string]string
	connections *TidingsConnections
	client      *http.Client
	cache       *ttlCache[tidingsShelfKey, tidingsShelf]
	reads       singleflight.Group
}

type tidingsShelfKey struct {
	token string
	shelf string
}

type tidingsShelf struct {
	Shelf   string         `json:"shelf"`
	URL     string         `json:"url,omitempty"`
	Stories []tidingsStory `json:"stories"`
	More    bool           `json:"more"`
}

type tidingsStory struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Source    string `json:"source"`
	Published int64  `json:"published"`
	Read      bool   `json:"read"`
	URL       string `json:"url,omitempty"`
}

// ReadTidingsTokens reads OVERLOOK_TIDINGS_FILE, or returns nil for no file.
func ReadTidingsTokens(path string) (map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := readPrivateFile(path, 32<<10)
	if err != nil {
		return nil, err
	}
	return decodeTidingsTokens(raw)
}

// NewTidings makes the client for the Tidings in apps, or nil without one.
func NewTidings(apps []suite.App, tokens map[string]string, connections *TidingsConnections, plain connect.PlainHTTP) (*TidingsConnection, error) {
	var endpoint string
	for _, app := range apps {
		if app.ID == "tidings" {
			endpoint = app.URL
			break
		}
	}
	if endpoint == "" && len(tokens) == 0 {
		return nil, nil
	}
	base, err := webURL(endpoint)
	if err != nil || base.RawQuery != "" || base.Fragment != "" || base.ForceQuery {
		return nil, errors.New("configure a Tidings address in OVERLOOK_APPS")
	}
	if !carriesKeys(base, plain) {
		return nil, errors.New("the Tidings address must use HTTPS or an HTTP loopback IP, or one OVERLOOK_HOME_HTTP allows")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxResponseHeaderBytes = 64 << 10
	return &TidingsConnection{
		base: base, tokens: tokens, connections: connections, cache: newTTLCache[tidingsShelfKey, tidingsShelf](hubMaxCached),
		client: &http.Client{
			Transport: transport, Timeout: 6 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// connection finds the account's token.
func (c *TidingsConnection) connection(ctx context.Context, account string) (hubConnection, error) {
	if c.connections != nil {
		conn, err := c.connections.get(ctx, account)
		if !errors.Is(err, errHubNotConnected) {
			return conn, err
		}
	}
	if raw := c.tokens[account]; raw != "" {
		return hubConnection{key: raw}, nil
	}
	return hubConnection{}, errHubNotConnected
}

// verify reads one shelf with a new token. Tidings gives every token only the
// permission to read shelves.
func (c *TidingsConnection) verify(ctx context.Context, raw string) string {
	if digits, ok := strings.CutPrefix(raw, "tds_"); !ok || len(digits) != 64 {
		return "Tidings sent a token Overlook could not use."
	}
	if _, err := c.read(ctx, tidingsShelfKey{raw, "unread"}); err != nil {
		return tidingsFailure(err)
	}
	return ""
}

func decodeTidingsTokens(raw []byte) (map[string]string, error) {
	var rows []struct {
		User  string `json:"user"`
		Token string `json:"token"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&rows); err != nil || rows == nil || len(rows) > 128 || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("provide an array of up to 128 Tidings connections")
	}
	tokens := make(map[string]string, len(rows))
	used := make(map[string]bool, len(rows))
	for index, row := range rows {
		digits, ok := strings.CutPrefix(row.Token, "tds_")
		_, err := hex.DecodeString(digits)
		if !ValidUsername(row.User) || tokens[row.User] != "" || used[row.Token] || !ok || len(digits) != 64 || err != nil {
			return nil, fmt.Errorf("invalid or repeated Tidings connection at position %d", index+1)
		}
		tokens[row.User], used[row.Token] = row.Token, true
	}
	return tokens, nil
}

func (s *Service) authenticatedAccountKey(v viewer) string {
	key := v.accountKey()
	if key == "" && s.protected {
		return "owner"
	}
	return key
}

var (
	errTidingsRejected = errors.New("reading token rejected by Tidings")
	errTidingsScope    = errors.New("the Tidings reading token may not read the shelf")
	errTidingsInsecure = errors.New("reading token refused by Tidings without HTTPS")
)

func (s *Service) readTidings(ctx context.Context, v viewer, widget Widget) (tidingsShelf, int, string) {
	client, account := s.apps().tidings, s.authenticatedAccountKey(v)
	if client == nil || account == "" {
		return tidingsShelf{}, http.StatusNotFound, "Tidings is not set up for this Overlook."
	}
	conn, err := client.connection(ctx, account)
	if errors.Is(err, errHubNotConnected) {
		return tidingsShelf{}, http.StatusNotFound, "Connect Tidings in Settings to show your shelves."
	}
	if err != nil {
		slog.Error("tidings: load connection", "error", err)
		return tidingsShelf{}, http.StatusInternalServerError, "Could not load your Tidings connection."
	}
	data, err := client.read(upToDate(ctx, widget), tidingsShelfKey{conn.key, widget.Shelf})
	if err != nil {
		status := http.StatusServiceUnavailable
		if !errors.Is(err, errTidingsRejected) && !errors.Is(err, errTidingsScope) && !errors.Is(err, errTidingsInsecure) {
			status = http.StatusBadGateway
		}
		return tidingsShelf{}, status, tidingsFailure(err)
	}
	data.More = data.More || len(data.Stories) > widget.Limit
	data.Stories = data.Stories[:min(len(data.Stories), widget.Limit)]
	return data, http.StatusOK, ""
}

func tidingsFailure(err error) string {
	switch {
	case errors.Is(err, errTidingsRejected):
		return "Tidings rejected the reading token. Connect Tidings again in Settings."
	case errors.Is(err, errTidingsScope):
		return "Your Tidings connection can no longer read your shelf. Connect Tidings again in Settings."
	case errors.Is(err, errTidingsInsecure):
		return "Tidings accepts reading tokens only over HTTPS or from its own machine, and refused this connection. Check that Overlook reaches Tidings that way, including through any proxy in front of Tidings."
	}
	return "Could not reach your Tidings reading shelf. Try refreshing."
}

func (c *TidingsConnection) read(ctx context.Context, key tidingsShelfKey) (tidingsShelf, error) {
	return joinFetch(ctx, &c.reads, keyID(key.token)+"\n"+key.shelf, func(ctx context.Context) (tidingsShelf, error) {
		if cached, ok := c.cache.get(key); ok && !wantsFresh(ctx) {
			return cached, nil
		}
		data, err := c.fetch(ctx, key)
		if err == nil {
			c.cache.put(key, data, tidingsShelfTTL)
		}
		return data, err
	})
}

func (c *TidingsConnection) fetch(ctx context.Context, key tidingsShelfKey) (tidingsShelf, error) {
	api := c.base.JoinPath("api", "v1", "reading-shelf")
	api.RawQuery = url.Values{"shelf": {key.shelf}, "limit": {strconv.Itoa(tidingsShelfLimit)}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api.String(), nil)
	if err != nil {
		return tidingsShelf{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Overlook")
	req.Header.Set("Authorization", "Bearer "+key.token)
	response, err := c.client.Do(req)
	if err != nil {
		return tidingsShelf{}, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return tidingsShelf{}, errTidingsRejected
	case http.StatusForbidden:
		// Tidings sends an insufficient_scope challenge to a token without
		// the route's scope, and a bare 403 to a token that arrived over
		// plain HTTP from another machine.
		if strings.Contains(response.Header.Get("WWW-Authenticate"), `error="insufficient_scope"`) {
			return tidingsShelf{}, errTidingsScope
		}
		return tidingsShelf{}, errTidingsInsecure
	case http.StatusOK:
		return c.decodeShelf(response.Body, key.shelf)
	default:
		return tidingsShelf{}, errors.New("Tidings returned an unavailable shelf")
	}
}

func (c *TidingsConnection) decodeShelf(body io.Reader, shelf string) (tidingsShelf, error) {
	const maxShelfBytes = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(body, maxShelfBytes+1))
	if err != nil || len(raw) > maxShelfBytes {
		return tidingsShelf{}, errors.New("could not read bounded Tidings response")
	}
	var data tidingsShelf
	if err := json.Unmarshal(raw, &data); err != nil || data.Shelf != shelf || data.Stories == nil || len(data.Stories) > tidingsShelfLimit {
		return tidingsShelf{}, errors.New("invalid Tidings shelf response")
	}
	base := strings.TrimRight(c.base.String(), "/") + "/"
	data.URL = base + "?" + url.Values{"view": {shelf}}.Encode()
	known := make(map[int64]bool, len(data.Stories))
	for index, story := range data.Stories {
		if story.ID < 1 || known[story.ID] || !textOK(story.Title, 240, false, false) || !textOK(story.Source, 200, true, false) ||
			story.Published < -62135596800 || story.Published > 253402300799 {
			return tidingsShelf{}, errors.New("invalid Tidings story")
		}
		known[story.ID] = true
		id := strconv.FormatInt(story.ID, 10)
		storyURL := c.base.JoinPath("story", id)
		back := "/?" + url.Values{"view": {shelf}, "resume": {id}}.Encode() + "#reading-position"
		storyURL.RawQuery = url.Values{"return_to": {back}}.Encode()
		data.Stories[index].URL = storyURL.String()
	}
	return data, nil
}
