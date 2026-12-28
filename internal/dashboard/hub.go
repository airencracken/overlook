// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
	"golang.org/x/sync/singleflight"
)

// Hub widgets show one member's own data from another Comfyware app: the
// Folkweave group timeline, the Songstead listening queue, and Witmoot's
// unread replies and mentions. They follow the
// Imvault widget's design. Each member pastes a key from their own account,
// and Overlook keeps it only when the app reports that the key can do exactly
// one thing: read. Keys stay in settings.db and on the server. Overlook asks
// only the app's origin in OVERLOOK_APPS, never a proxy, follows no
// redirects, bounds every reply, and keeps results for a short time.
//
// The clients are plain HTTP and JSON, so they need nothing from comfylib
// beyond what Overlook already uses.

const (
	// hubReadScope is the only permission a connected key may hold.
	hubReadScope = "read"
	hubTTL       = time.Minute
	hubTimeout   = 6 * time.Second
	hubMaxJSON   = 256 << 10
	// hubMaxCached bounds each app's result cache: one entry per key and
	// request shape, so a few per member.
	hubMaxCached = 512
)

// hubApp describes one app a hub widget reads.
type hubApp struct {
	// id is the app's ID in OVERLOOK_APPS, its widget kind, and its settings
	// path.
	id   string
	name string
	// scheme starts every key the app issues, as scheme_<12>_<32>.
	scheme string
	// keysPath is where the app lists a member's API keys.
	keysPath []string
	// shows names what the widget shows, for settings and messages.
	shows string
	// probe is the path of a read-only request that needs the read scope,
	// with probeQuery. Overlook uses it when the app has no /api/v1/me to
	// report a key's scopes.
	probe      []string
	probeQuery string
	// forbidden, when set, is shown for a 403 whose JSON error is
	// "forbidden": the app accepted the key but does not let the member read
	// at the moment, as distinct from a key without the read scope.
	forbidden string
}

var (
	folkweaveHub = hubApp{id: "folkweave", name: "Folkweave", scheme: "fwk", keysPath: []string{"account", "api-keys"},
		shows: "group timeline"}
	songsteadHub = hubApp{id: "songstead", name: "Songstead", scheme: "sgs", keysPath: []string{"account"},
		shows: "listening queue", probe: []string{"api", "v1", "queue"}, probeQuery: "limit=1"}
	witmootHub = hubApp{id: "witmoot", name: "Witmoot", scheme: "wit", keysPath: []string{"account"},
		shows: "unread replies and mentions", probe: []string{"api", "v1", "unread"}, probeQuery: "page=1",
		forbidden: "This Witmoot is in Personal mode, so only its owners can read it. Overlook can show your unread replies once an owner turns Personal mode off."}
	hubApps = []hubApp{folkweaveHub, songsteadHub, witmootHub}
)

var (
	errHubNotConnected = errors.New("no key is connected")
	errHubRejected     = errors.New("the app rejected the key")
	errHubScope        = errors.New("the key may not read")
	errHubForbidden    = errors.New("the app does not let the member read now")
	errHubMissing      = errors.New("the app has no such route")
	errHubReply        = errors.New("the app sent a reply Overlook could not use")
	errHubUnavailable  = errors.New("the app is unavailable")
)

// HubConnections stores each account's read-only hub keys in settings.db,
// away from the dashboard document, its export, and the browser.
type HubConnections struct {
	db *sql.DB
}

type hubConnection struct {
	key string
	// username is the account name the app reported, or "" for an app that
	// does not say.
	username string
}

func (c *HubConnections) get(ctx context.Context, account, app string) (hubConnection, error) {
	var conn hubConnection
	err := c.db.QueryRowContext(ctx, "SELECT api_key,username FROM hub_connections WHERE account_key=? AND app=?", account, app).
		Scan(&conn.key, &conn.username)
	if errors.Is(err, sql.ErrNoRows) {
		return hubConnection{}, errHubNotConnected
	}
	return conn, err
}

func (c *HubConnections) save(ctx context.Context, account, app string, conn hubConnection) error {
	_, err := c.db.ExecContext(ctx, `INSERT INTO hub_connections(account_key,app,api_key,username,connected_at) VALUES(?,?,?,?,?)
		ON CONFLICT(account_key,app) DO UPDATE SET api_key=excluded.api_key, username=excluded.username, connected_at=excluded.connected_at`,
		account, app, conn.key, conn.username, time.Now().Unix())
	return err
}

func (c *HubConnections) remove(ctx context.Context, account, app string) error {
	_, err := c.db.ExecContext(ctx, "DELETE FROM hub_connections WHERE account_key=? AND app=?", account, app)
	return err
}

// Hubs holds a client for each hub app configured in OVERLOOK_APPS.
type Hubs struct {
	connections *HubConnections
	clients     map[string]*hubClient
}

// hubClient reads one app for every connected account.
type hubClient struct {
	app    hubApp
	base   *url.URL
	client *http.Client
	reads  singleflight.Group
	cache  *ttlCache[string, any]
	tiles  *tileCache
}

// NewHubs connects the hub widgets to their apps in OVERLOOK_APPS. It reports
// nil when none is configured. An app whose address could carry a key in the
// clear is left out, and the error names it, so one bad address does not turn
// off the others.
func NewHubs(apps []suite.App, connections *HubConnections, plain connect.PlainHTTP) (*Hubs, error) {
	if connections == nil {
		return nil, nil
	}
	hubs := &Hubs{connections: connections, clients: map[string]*hubClient{}}
	var problems []error
	for _, app := range hubApps {
		endpoint := ""
		for _, configured := range apps {
			if configured.ID == app.id {
				endpoint = configured.URL
			}
		}
		if endpoint == "" {
			continue
		}
		client, err := newHubClient(app, endpoint, plain)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		hubs.clients[app.id] = client
	}
	if len(hubs.clients) == 0 {
		return nil, errors.Join(problems...)
	}
	return hubs, errors.Join(problems...)
}

func newHubClient(app hubApp, endpoint string, plain connect.PlainHTTP) (*hubClient, error) {
	base, err := webURL(endpoint)
	if err != nil || base.RawQuery != "" || base.Fragment != "" || base.ForceQuery {
		return nil, fmt.Errorf("configure a %s address without a query in OVERLOOK_APPS", app.name)
	}
	if !carriesKeys(base, plain) {
		return nil, fmt.Errorf("the %s address must use HTTPS or an HTTP loopback IP, or one OVERLOOK_HOME_HTTP allows, to carry API keys", app.name)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxResponseHeaderBytes = 64 << 10
	transport.ResponseHeaderTimeout = hubTimeout
	return &hubClient{
		app: app, base: base, cache: newTTLCache[string, any](hubMaxCached), tiles: newTileCache(),
		client: &http.Client{
			Transport: transport, Timeout: hubTimeout,
			// A redirect could carry the key to another host or path.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// client returns the configured client for app, or nil.
func (h *Hubs) client(app string) *hubClient {
	if h == nil {
		return nil
	}
	return h.clients[app]
}

// ids lists the configured hub apps in a fixed order.
func (h *Hubs) ids() []string {
	var ids []string
	for _, app := range hubApps {
		if h.client(app.id) != nil {
			ids = append(ids, app.id)
		}
	}
	return ids
}

// keyShape reports whether key looks like one the app issues, without
// contacting it.
func (c *hubClient) keyShape(key string) bool {
	_, ok := token.SplitPrefixed(c.app.scheme, key)
	return ok
}

// scopeProblem explains why Overlook refuses a key, or returns "" for a key
// that holds exactly the read scope.
func (c *hubClient) scopeProblem(scopes []string) string {
	name := c.app.name
	if scopes == nil {
		return "This " + name + " does not report what its keys may do, so Overlook cannot check that the key is read-only. Update " + name + ", then create a key with only the Read permission."
	}
	if len(scopes) == 1 && scopes[0] == hubReadScope {
		return ""
	}
	if !slices.Contains(scopes, hubReadScope) {
		return "That key cannot read your " + c.app.shows + ". In " + name + ", create a key with only the Read permission and paste it here."
	}
	return "That key can do more than read. Overlook only shows your " + c.app.shows + ", so it accepts a key that can do nothing else: if this server were ever broken into, a read-only key could not be used to change anything in your " + name + ". In " + name + ", create a key with only the Read permission and paste it here."
}

// verify asks the app what the key may do. It returns the account's username
// (or "" when the app does not report one) for a key that can only read, and
// otherwise a message for the member.
func (c *hubClient) verify(ctx context.Context, key string) (string, string) {
	name := c.app.name
	if !c.keyShape(key) {
		return "", "That is not a " + name + " API key. Copy the whole key " + name + " showed when you created it; it starts with " + c.app.scheme + "_."
	}
	var me struct {
		Username string   `json:"username"`
		Scopes   []string `json:"scopes"`
	}
	err := c.getJSON(ctx, key, c.base.JoinPath("api", "v1", "me"), &me)
	if errors.Is(err, errHubMissing) && c.app.probe != nil {
		// This app has no /api/v1/me. Its keys hold only the read permission
		// it defines, so a key it accepts for a read-only route is read-only.
		return "", c.probeProblem(ctx, key)
	}
	switch {
	case errors.Is(err, errHubRejected):
		return "", name + " did not accept that key. Check that you copied all of it and that it has not been revoked."
	case errors.Is(err, errHubScope):
		return "", c.scopeProblem([]string{})
	case errors.Is(err, errHubForbidden):
		return "", c.app.forbidden
	case err != nil, !textOK(me.Username, 64, false, false):
		return "", "Could not check the key with " + name + ". Try again in a moment."
	}
	if problem := c.scopeProblem(me.Scopes); problem != "" {
		return "", problem
	}
	return me.Username, ""
}

// probeProblem checks a key by reading one item with it, following the app's
// documented refusals: 401 for a key it does not accept and 403 with
// insufficient_scope for one that may not read.
func (c *hubClient) probeProblem(ctx context.Context, key string) string {
	address := c.base.JoinPath(c.app.probe...)
	address.RawQuery = c.app.probeQuery
	var reply json.RawMessage
	switch err := c.getJSON(ctx, key, address, &reply); {
	case err == nil:
		return ""
	case errors.Is(err, errHubRejected):
		return c.app.name + " did not accept that key. Check that you copied all of it and that it has not been revoked."
	case errors.Is(err, errHubScope):
		return c.scopeProblem([]string{})
	case errors.Is(err, errHubForbidden):
		return c.app.forbidden
	default:
		return "Could not check the key with " + c.app.name + ". Try again in a moment."
	}
}

func (c *hubClient) getJSON(ctx context.Context, key string, address *url.URL, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Overlook")
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := c.client.Do(req)
	if err != nil {
		return errHubUnavailable
	}
	defer func() { _ = response.Body.Close() }()
	if err := hubStatus(response.StatusCode); err != nil {
		if errors.Is(err, errHubScope) && c.app.forbidden != "" && hubRefusal(response) == "forbidden" {
			return errHubForbidden
		}
		return err
	}
	if media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type")); err != nil || media != "application/json" {
		return errHubReply
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, hubMaxJSON+1))
	if err != nil || len(raw) > hubMaxJSON || json.Unmarshal(raw, into) != nil {
		return errHubReply
	}
	return nil
}

// hubRefusal reads the error code from a JSON refusal such as
// {"error":"forbidden"}, or "" when there is none.
func hubRefusal(response *http.Response) string {
	if media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type")); err != nil || media != "application/json" {
		return ""
	}
	var refusal struct {
		Error string `json:"error"`
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<10))
	if err != nil || json.Unmarshal(raw, &refusal) != nil {
		return ""
	}
	return refusal.Error
}

// hubStatus maps an app's answer to the widget's error states.
func hubStatus(code int) error {
	switch code {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return errHubRejected
	case http.StatusForbidden:
		return errHubScope
	case http.StatusNotFound:
		return errHubMissing
	default:
		return errHubUnavailable
	}
}

// read returns a cached result for one key and request, or fetches it once
// for every concurrent reader.
func hubRead[T any](ctx context.Context, c *hubClient, key, request string, fetch func(context.Context) (T, error)) (T, error) {
	cacheKey := keyID(key) + "\n" + request
	return joinFetch(ctx, &c.reads, cacheKey, func(ctx context.Context) (T, error) {
		if cached, ok := c.cache.get(cacheKey); ok && !wantsFresh(ctx) {
			if value, ok := cached.(T); ok {
				return value, nil
			}
		}
		value, err := fetch(ctx)
		if err == nil {
			c.cache.put(cacheKey, value, hubTTL)
		}
		return value, err
	})
}

// hubFailure is the status and message a widget shows for a failed read.
func hubFailure(app hubApp, err error) (int, string) {
	switch {
	case errors.Is(err, errHubRejected):
		return http.StatusServiceUnavailable, app.name + " no longer accepts your key. It may have been revoked. Connect a new read-only key in Settings."
	case errors.Is(err, errHubScope):
		return http.StatusServiceUnavailable, "Your " + app.name + " key can no longer read your " + app.shows + ". Connect a new read-only key in Settings."
	case errors.Is(err, errHubForbidden):
		return http.StatusServiceUnavailable, app.forbidden
	case errors.Is(err, errHubMissing):
		return http.StatusBadGateway, app.name + " does not offer this widget yet. Update " + app.name + " to show your " + app.shows + "."
	case errors.Is(err, errHubReply):
		return http.StatusBadGateway, app.name + " sent a reply Overlook could not use."
	default:
		return http.StatusBadGateway, "Could not reach " + app.name + ". Try refreshing."
	}
}

// tileCache keeps re-encoded thumbnails within a count and memory budget,
// dropping the tiles closest to expiring, as the Imvault widget does.
type tileCache struct {
	mu      sync.Mutex
	entries map[string]cachedHubTile
	bytes   int
}

type cachedHubTile struct {
	tile  imvaultTile
	until time.Time
}

func newTileCache() *tileCache { return &tileCache{entries: map[string]cachedHubTile{}} }

func (c *tileCache) get(key string) (imvaultTile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || !time.Now().Before(entry.until) {
		return imvaultTile{}, false
	}
	return entry.tile, true
}

func (c *tileCache) put(key string, tile imvaultTile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[key]; ok {
		c.bytes -= len(old.tile.body)
		delete(c.entries, key)
	}
	for len(c.entries) > 0 && (len(c.entries) >= imvaultMaxTiles || c.bytes+len(tile.body) > imvaultMaxTileMemory) {
		victim := ""
		for k, entry := range c.entries {
			if victim == "" || entry.until.Before(c.entries[victim].until) {
				victim = k
			}
		}
		c.bytes -= len(c.entries[victim].tile.body)
		delete(c.entries, victim)
	}
	c.entries[key] = cachedHubTile{tile: tile, until: time.Now().Add(imvaultTileTTL)}
	c.bytes += len(tile.body)
}
