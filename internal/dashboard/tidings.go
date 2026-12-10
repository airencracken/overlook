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
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/suite"
	"golang.org/x/sync/singleflight"
)

const tidingsShelfLimit = 12
const tidingsShelfTTL = 30 * time.Second

type TidingsConnection struct {
	base   *url.URL
	tokens map[string]string
	client *http.Client
	mu     sync.Mutex
	cache  map[tidingsShelfKey]cachedTidingsShelf
	reads  singleflight.Group
}

type tidingsShelfKey struct {
	account string
	shelf   string
}

type cachedTidingsShelf struct {
	data  tidingsShelf
	until time.Time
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

func ReadTidingsConnection(path string, apps []suite.App) (*TidingsConnection, error) {
	if path == "" {
		return nil, nil
	}
	var endpoint string
	for _, app := range apps {
		if app.ID == "tidings" {
			endpoint = app.URL
			break
		}
	}
	base, err := webURL(endpoint)
	if err != nil || base.RawQuery != "" || base.Fragment != "" || base.ForceQuery {
		return nil, errors.New("configure a Tidings address in OVERLOOK_APPS")
	}
	ip, _ := netip.ParseAddr(base.Hostname())
	if base.Scheme != "https" && !ip.Unmap().IsLoopback() {
		return nil, errors.New("the Tidings address must use HTTPS or an HTTP loopback IP")
	}
	raw, err := readPrivateFile(path, 32<<10)
	if err != nil {
		return nil, err
	}
	tokens, err := decodeTidingsTokens(raw)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxResponseHeaderBytes = 64 << 10
	return &TidingsConnection{
		base: base, tokens: tokens, cache: make(map[tidingsShelfKey]cachedTidingsShelf),
		client: &http.Client{
			Transport: transport, Timeout: 6 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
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

func (s *Service) tidingsAccount(v viewer) string {
	key := s.authenticatedAccountKey(v)
	if s.tidings == nil || key == "" || s.tidings.tokens[key] == "" {
		return ""
	}
	return key
}

var (
	errTidingsRejected = errors.New("reading token rejected by Tidings")
	errTidingsScope    = errors.New("the Tidings reading token may not read the shelf")
	errTidingsInsecure = errors.New("reading token refused by Tidings without HTTPS")
)

func (s *Service) readTidings(ctx context.Context, v viewer, widget Widget) (tidingsShelf, int, string) {
	account := s.tidingsAccount(v)
	if account == "" {
		return tidingsShelf{}, http.StatusNotFound, "No Tidings reading shelf is connected for this account."
	}
	data, err := s.tidings.read(ctx, tidingsShelfKey{account, widget.Shelf})
	switch {
	case errors.Is(err, errTidingsRejected):
		return tidingsShelf{}, http.StatusServiceUnavailable, "Tidings rejected the reading token. Replace it to reconnect."
	case errors.Is(err, errTidingsScope):
		return tidingsShelf{}, http.StatusServiceUnavailable, "Your Tidings reading token can no longer read your shelf. Create a new reading token in Tidings and replace it."
	case errors.Is(err, errTidingsInsecure):
		return tidingsShelf{}, http.StatusServiceUnavailable, "Tidings accepts reading tokens only over HTTPS or from its own machine, and refused this connection. Check that Overlook reaches Tidings that way, including through any proxy in front of Tidings."
	}
	if err != nil {
		return tidingsShelf{}, http.StatusBadGateway, "Could not reach your Tidings reading shelf. Try refreshing."
	}
	data.More = data.More || len(data.Stories) > widget.Limit
	data.Stories = data.Stories[:min(len(data.Stories), widget.Limit)]
	return data, http.StatusOK, ""
}

func (c *TidingsConnection) read(ctx context.Context, key tidingsShelfKey) (tidingsShelf, error) {
	return joinFetch(ctx, &c.reads, key.account+"\n"+key.shelf, func(ctx context.Context) (tidingsShelf, error) {
		c.mu.Lock()
		cached := c.cache[key]
		c.mu.Unlock()
		if time.Now().Before(cached.until) {
			return cached.data, nil
		}
		data, err := c.fetch(ctx, key)
		if err == nil {
			c.mu.Lock()
			c.cache[key] = cachedTidingsShelf{data: data, until: time.Now().Add(tidingsShelfTTL)}
			c.mu.Unlock()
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
	req.Header.Set("Authorization", "Bearer "+c.tokens[key.account])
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
