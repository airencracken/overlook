// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/plaintext"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
	"golang.org/x/sync/singleflight"
)

// The Imvault widget shows one member's own photos: either "On this day" or
// the cover of one of their albums. Each member pastes a key from their own
// Imvault account, and Overlook keeps only keys that Imvault reports can do
// exactly one thing: read. Overlook contacts only the Imvault origin in
// OVERLOOK_APPS, and the browser sees thumbnails only through Overlook, so the
// key never leaves the server.

const (
	imvaultKeyScheme = "imv"
	// imvaultReadScope is the only permission a connected key may hold.
	imvaultReadScope = "read"
	imvaultCoverTTL  = time.Minute
	imvaultTileTTL   = 10 * time.Minute
	imvaultMaxJSON   = 64 << 10
	imvaultMaxItems  = 100
	// imvaultTitleMax is how much of an album title the widget shows.
	imvaultTitleMax = 200
	// Thumbnails are 480 pixels by default. These limits leave room for an
	// operator who raises that, and refuse anything that is not a thumbnail.
	imvaultMaxTileBytes  = 2 << 20
	imvaultMaxTileSide   = 2048
	imvaultMaxTiles      = 64
	imvaultMaxTileMemory = 16 << 20
)

const (
	imvaultOnThisDay = "on-this-day"
	imvaultAlbum     = "album"
)

var (
	errImvaultNotConnected = errors.New("no Imvault key is connected")
	errImvaultRejected     = errors.New("Imvault rejected the key")
	errImvaultScope        = errors.New("the Imvault key may not read")
	errImvaultMissing      = errors.New("Imvault has no such album for this key")
	errImvaultReply        = errors.New("Imvault sent a reply Overlook could not use")
	errImvaultUnavailable  = errors.New("Imvault is unavailable")
)

// ImvaultConnections stores each account's read-only key in settings.db, away
// from the dashboard document, its export, and the browser.
type ImvaultConnections struct {
	db *sql.DB
}

type imvaultConnection struct {
	key      string
	username string
}

func (c *ImvaultConnections) get(ctx context.Context, account string) (imvaultConnection, error) {
	var conn imvaultConnection
	err := c.db.QueryRowContext(ctx, "SELECT api_key,username FROM imvault_connections WHERE account_key=?", account).
		Scan(&conn.key, &conn.username)
	if errors.Is(err, sql.ErrNoRows) {
		return imvaultConnection{}, errImvaultNotConnected
	}
	return conn, err
}

func (c *ImvaultConnections) save(ctx context.Context, account string, conn imvaultConnection) error {
	_, err := c.db.ExecContext(ctx, `INSERT INTO imvault_connections(account_key,api_key,username,connected_at) VALUES(?,?,?,?)
		ON CONFLICT(account_key) DO UPDATE SET api_key=excluded.api_key, username=excluded.username, connected_at=excluded.connected_at`,
		account, conn.key, conn.username, time.Now().Unix())
	return err
}

func (c *ImvaultConnections) remove(ctx context.Context, account string) error {
	_, err := c.db.ExecContext(ctx, "DELETE FROM imvault_connections WHERE account_key=?", account)
	return err
}

// Imvault reads covers and thumbnails for connected accounts.
type Imvault struct {
	base        *url.URL
	client      *http.Client
	connections *ImvaultConnections
	reads       singleflight.Group
	mu          sync.Mutex
	covers      map[string]cachedImvaultCover
	tiles       map[string]cachedImvaultTile
	tileBytes   int
}

type cachedImvaultCover struct {
	cover imvaultCover
	until time.Time
}

type cachedImvaultTile struct {
	tile  imvaultTile
	until time.Time
}

type imvaultTile struct {
	contentType string
	body        []byte
}

// imvaultThumb is one thumbnail Imvault offered, reduced to the parts Overlook
// trusts: a file ID and a cache version. Overlook rebuilds the address from its
// own configured origin, so a reply cannot send it anywhere else.
type imvaultThumb struct {
	id      string
	version string
}

// imvaultCover is what the widget shows. Tiles are Overlook addresses.
type imvaultCover struct {
	Mode string `json:"mode"`
	// Title is the album's title; Date is the member's day in Imvault.
	Title string `json:"title,omitempty"`
	Date  string `json:"date,omitempty"`
	// Off reports that the member turned On this day off in Imvault.
	Off   bool     `json:"off,omitempty"`
	Count int      `json:"count"`
	More  int      `json:"more"`
	Empty string   `json:"empty,omitempty"`
	Tiles []string `json:"tiles"`
	// YearsAgo lists, newest first, the distinct years the photos come from.
	YearsAgo []int  `json:"yearsAgo,omitempty"`
	URL      string `json:"url"`
	thumbs   []imvaultThumb
}

// NewImvault connects the Imvault widget to the Imvault app in OVERLOOK_APPS.
// It reports nil when Imvault is not configured, and an error when the address
// could carry a key in the clear.
func NewImvault(apps []suite.App, connections *ImvaultConnections, plain connect.PlainHTTP) (*Imvault, error) {
	var endpoint string
	for _, app := range apps {
		if app.ID == "imvault" {
			endpoint = app.URL
			break
		}
	}
	if endpoint == "" || connections == nil {
		return nil, nil
	}
	base, err := webURL(endpoint)
	if err != nil || base.RawQuery != "" || base.Fragment != "" || base.ForceQuery {
		return nil, errors.New("configure an Imvault address without a query in OVERLOOK_APPS")
	}
	if !carriesKeys(base, plain) {
		return nil, errors.New("the Imvault address must use HTTPS or an HTTP loopback IP, or one OVERLOOK_HOME_HTTP allows, to carry API keys")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxResponseHeaderBytes = 64 << 10
	return &Imvault{
		base: base, connections: connections,
		covers: make(map[string]cachedImvaultCover), tiles: make(map[string]cachedImvaultTile),
		client: &http.Client{
			Transport: transport, Timeout: 6 * time.Second,
			// A redirect could carry the key to another host or path.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// imvaultKeyShape reports whether key looks like one Imvault issues, without
// contacting Imvault.
func imvaultKeyShape(key string) bool {
	_, ok := token.SplitPrefixed(imvaultKeyScheme, key)
	return ok
}

// keyID names a key in caches without holding the key itself.
func keyID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:12])
}

// imvaultScopeProblem explains why Overlook refuses a key, or returns "" for a
// key that holds exactly the read scope.
func imvaultScopeProblem(scopes []string) string {
	if scopes == nil {
		return "This Imvault does not report what its keys may do, so Overlook cannot check that the key is read-only. Update Imvault, then create a key with only the Read permission."
	}
	if len(scopes) == 1 && scopes[0] == imvaultReadScope {
		return ""
	}
	if !slices.Contains(scopes, imvaultReadScope) {
		return "That key cannot view your photos. In Imvault, create a key with only the Read permission and paste it here."
	}
	var extra []string
	for _, scope := range scopes {
		switch scope {
		case imvaultReadScope:
		case "upload":
			extra = append(extra, "upload photos")
		case "write":
			extra = append(extra, "change or delete your photos and albums")
		default:
			extra = append(extra, "use a permission Overlook does not know")
		}
	}
	slices.Sort(extra)
	extra = slices.Compact(extra)
	return "That key can also " + strings.Join(extra, " and ") + ". Overlook only shows your photos, so it accepts a key that can do nothing else: if this server were ever broken into, a read-only key could not be used to add, change, or delete anything in your Imvault. In Imvault, create a key with only the Read permission and paste it here."
}

// verify asks Imvault who the key belongs to and what it may do. It returns the
// account's username when the key holds exactly the read scope, and otherwise
// a message for the member.
func (m *Imvault) verify(ctx context.Context, key string) (string, string) {
	if !imvaultKeyShape(key) {
		return "", "That is not an Imvault API key. Copy the whole key Imvault showed when you created it; it starts with imv_."
	}
	var me struct {
		Username string   `json:"username"`
		Scopes   []string `json:"scopes"`
	}
	err := m.getJSON(ctx, key, m.base.JoinPath("api", "v1", "me"), &me)
	switch {
	case errors.Is(err, errImvaultRejected):
		return "", "Imvault did not accept that key. Check that you copied all of it and that it has not expired or been revoked."
	case errors.Is(err, errImvaultScope):
		// Imvault answers 403 insufficient_scope to a key without read.
		return "", imvaultScopeProblem([]string{})
	case err != nil:
		return "", "Could not check the key with Imvault. Try again in a moment."
	case !textOK(me.Username, 64, false, false):
		return "", "Could not check the key with Imvault. Try again in a moment."
	}
	if problem := imvaultScopeProblem(me.Scopes); problem != "" {
		return "", problem
	}
	return me.Username, ""
}

func (m *Imvault) getJSON(ctx context.Context, key string, address *url.URL, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Overlook")
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := m.client.Do(req)
	if err != nil {
		return errImvaultUnavailable
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return errImvaultRejected
	case http.StatusForbidden:
		return errImvaultScope
	case http.StatusNotFound:
		return errImvaultMissing
	default:
		return errImvaultUnavailable
	}
	if media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type")); err != nil || media != "application/json" {
		return errImvaultReply
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, imvaultMaxJSON+1))
	if err != nil || len(raw) > imvaultMaxJSON || json.Unmarshal(raw, into) != nil {
		return errImvaultReply
	}
	return nil
}

var (
	imvaultFileID       = regexp.MustCompile(`^[0-9a-z]{1,32}$`)
	imvaultThumbVersion = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// parseImvaultThumb accepts only Imvault's thumbnail address shape,
// /f/{id}/thumb with an optional ?v= cache version, and keeps the ID and
// version. The origin and any path prefix are ignored: Overlook fetches from
// its own configured origin.
func parseImvaultThumb(raw string) (imvaultThumb, bool) {
	if len(raw) > 2048 {
		return imvaultThumb{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.RawPath != "" {
		return imvaultThumb{}, false
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) < 4 || parts[len(parts)-3] != "f" || parts[len(parts)-1] != "thumb" || !imvaultFileID.MatchString(parts[len(parts)-2]) {
		return imvaultThumb{}, false
	}
	thumb := imvaultThumb{id: parts[len(parts)-2]}
	if u.RawQuery != "" || u.ForceQuery {
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(query) != 1 || len(query["v"]) != 1 || !imvaultThumbVersion.MatchString(query.Get("v")) {
			return imvaultThumb{}, false
		}
		thumb.version = query.Get("v")
	}
	return thumb, true
}

// validImvaultAlbum accepts an album number or a slug as Imvault makes them:
// lowercase letters and digits from any script, joined by single hyphens.
func validImvaultAlbum(ref string) bool {
	if ref == "" || len(ref) > 96 || strings.HasPrefix(ref, "-") || strings.HasSuffix(ref, "-") || strings.Contains(ref, "--") {
		return false
	}
	for _, r := range ref {
		if !slugRune(r) {
			return false
		}
	}
	return true
}

func slugRune(r rune) bool {
	return r == '-' || unicode.IsDigit(r) || unicode.IsLetter(r) && !unicode.IsUpper(r) && !unicode.IsTitle(r)
}

func (m *Imvault) cover(ctx context.Context, conn imvaultConnection, mode, album string) (imvaultCover, error) {
	cacheKey := keyID(conn.key) + "\n" + mode + "\n" + album
	return joinFetch(ctx, &m.reads, "cover\n"+cacheKey, func(ctx context.Context) (imvaultCover, error) {
		m.mu.Lock()
		cached, ok := m.covers[cacheKey]
		m.mu.Unlock()
		if ok && time.Now().Before(cached.until) {
			return cached.cover, nil
		}
		var cover imvaultCover
		var err error
		if mode == imvaultAlbum {
			cover, err = m.fetchAlbum(ctx, conn.key, album)
		} else {
			cover, err = m.fetchOnThisDay(ctx, conn.key)
		}
		if err == nil {
			m.mu.Lock()
			for key, entry := range m.covers {
				if !time.Now().Before(entry.until) {
					delete(m.covers, key)
				}
			}
			m.covers[cacheKey] = cachedImvaultCover{cover: cover, until: time.Now().Add(imvaultCoverTTL)}
			m.mu.Unlock()
		}
		return cover, err
	})
}

func (m *Imvault) fetchAlbum(ctx context.Context, key, album string) (imvaultCover, error) {
	var reply struct {
		Title     string `json:"title"`
		Slug      string `json:"slug"`
		FileCount int    `json:"file_count"`
		Tiles     []struct {
			ThumbURL string `json:"thumb_url"`
		} `json:"tiles"`
	}
	if err := m.getJSON(ctx, key, m.base.JoinPath("api", "v1", "albums", album, "collage"), &reply); err != nil {
		return imvaultCover{}, err
	}
	if !validImvaultAlbum(reply.Slug) || reply.Tiles == nil ||
		len(reply.Tiles) > ui.CollageMaxTiles || reply.FileCount < len(reply.Tiles) || reply.FileCount > 1<<40 {
		return imvaultCover{}, errImvaultReply
	}
	// Imvault keeps album titles to 120 characters on one line, but trims
	// only the ends: the title is cleaned and cut rather than refused, and an
	// album whose title has nothing visible left goes by its address.
	title := plaintext.Line(reply.Title, imvaultTitleMax)
	if title == "" {
		title = reply.Slug
	}
	thumbs := make([]imvaultThumb, 0, len(reply.Tiles))
	for _, tile := range reply.Tiles {
		thumb, ok := parseImvaultThumb(tile.ThumbURL)
		if !ok {
			continue // leave out this tile; the rest of the collage still shows
		}
		thumbs = append(thumbs, thumb)
	}
	return imvaultCover{
		Mode: imvaultAlbum, Title: title, Count: reply.FileCount, thumbs: thumbs,
		URL: m.base.JoinPath("a", reply.Slug).String(),
	}, nil
}

func (m *Imvault) fetchOnThisDay(ctx context.Context, key string) (imvaultCover, error) {
	var reply struct {
		Enabled *bool  `json:"enabled"`
		Date    string `json:"date"`
		Items   []struct {
			ID       string `json:"id"`
			YearsAgo int    `json:"years_ago"`
			ThumbURL string `json:"thumb_url"`
		} `json:"items"`
	}
	if err := m.getJSON(ctx, key, m.base.JoinPath("api", "v1", "on-this-day"), &reply); err != nil {
		return imvaultCover{}, err
	}
	if _, err := time.Parse(time.DateOnly, reply.Date); err != nil || reply.Enabled == nil || reply.Items == nil ||
		len(reply.Items) > imvaultMaxItems || (!*reply.Enabled && len(reply.Items) > 0) {
		return imvaultCover{}, errImvaultReply
	}
	cover := imvaultCover{Mode: imvaultOnThisDay, Date: reply.Date, Off: !*reply.Enabled, URL: m.base.JoinPath("gallery").String() + "#on-this-day"}
	for _, item := range reply.Items {
		thumb, ok := parseImvaultThumb(item.ThumbURL)
		if !ok || thumb.id != item.ID || item.YearsAgo < 1 || item.YearsAgo > 10000 {
			continue // leave out this photo; the rest still show
		}
		cover.Count++
		if len(cover.thumbs) < ui.CollageMaxTiles {
			cover.thumbs = append(cover.thumbs, thumb)
		}
		if !slices.Contains(cover.YearsAgo, item.YearsAgo) {
			cover.YearsAgo = append(cover.YearsAgo, item.YearsAgo)
		}
	}
	return cover, nil
}

// forWidget fills in the collage for one widget. ui.NewCollage keeps the tile
// count and "+N" badge in step with every other Comfyware collage.
func (cover imvaultCover) forWidget(id string) imvaultCover {
	paths := make([]string, len(cover.thumbs))
	for i := range cover.thumbs {
		paths[i] = "/api/imvault/" + url.PathEscape(id) + "/tiles/" + strconv.Itoa(i)
	}
	empty := "No photos yet"
	if cover.Mode == imvaultOnThisDay {
		empty = "No photos from this day"
	}
	collage := ui.NewCollage(paths, cover.Count, empty)
	cover.Tiles, cover.More, cover.Empty = collage.Tiles, collage.More, collage.Empty
	if cover.Tiles == nil {
		cover.Tiles = []string{}
	}
	return cover
}

// tile returns one thumbnail, re-encoded, for a key's cover.
func (m *Imvault) tile(ctx context.Context, conn imvaultConnection, thumb imvaultThumb) (imvaultTile, error) {
	cacheKey := keyID(conn.key) + "\n" + thumb.id + "\n" + thumb.version
	return joinFetch(ctx, &m.reads, "tile\n"+cacheKey, func(ctx context.Context) (imvaultTile, error) {
		m.mu.Lock()
		cached, ok := m.tiles[cacheKey]
		m.mu.Unlock()
		if ok && time.Now().Before(cached.until) {
			return cached.tile, nil
		}
		tile, err := m.fetchTile(ctx, conn.key, thumb)
		if err == nil {
			m.keepTile(cacheKey, tile)
		}
		return tile, err
	})
}

// keepTile caches a tile within a fixed count and memory budget, dropping the
// tiles closest to expiring.
func (m *Imvault) keepTile(cacheKey string, tile imvaultTile) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.tiles[cacheKey]; ok {
		m.tileBytes -= len(old.tile.body)
		delete(m.tiles, cacheKey)
	}
	// Expired tiles expire first, so this drops them before live ones.
	for len(m.tiles) > 0 && (len(m.tiles) >= imvaultMaxTiles || m.tileBytes+len(tile.body) > imvaultMaxTileMemory) {
		victim := ""
		for key, entry := range m.tiles {
			if victim == "" || entry.until.Before(m.tiles[victim].until) {
				victim = key
			}
		}
		m.tileBytes -= len(m.tiles[victim].tile.body)
		delete(m.tiles, victim)
	}
	now := time.Now()
	m.tiles[cacheKey] = cachedImvaultTile{tile: tile, until: now.Add(imvaultTileTTL)}
	m.tileBytes += len(tile.body)
}

func (m *Imvault) fetchTile(ctx context.Context, key string, thumb imvaultThumb) (imvaultTile, error) {
	address := m.base.JoinPath("f", thumb.id, "thumb")
	if thumb.version != "" {
		address.RawQuery = url.Values{"v": {thumb.version}}.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return imvaultTile{}, err
	}
	req.Header.Set("Accept", "image/jpeg, image/png")
	req.Header.Set("User-Agent", "Overlook")
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := m.client.Do(req)
	if err != nil {
		return imvaultTile{}, errImvaultUnavailable
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return imvaultTile{}, errImvaultRejected
	case http.StatusForbidden:
		return imvaultTile{}, errImvaultScope
	default:
		return imvaultTile{}, errImvaultUnavailable
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || (media != "image/jpeg" && media != "image/png") || response.ContentLength > imvaultMaxTileBytes {
		return imvaultTile{}, errImvaultReply
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, imvaultMaxTileBytes+1))
	if err != nil || len(raw) > imvaultMaxTileBytes {
		return imvaultTile{}, errImvaultReply
	}
	return reencodeTile(raw, media)
}

// reencodeTile decodes a thumbnail as the type Imvault declared and encodes
// it again, so the browser receives only pixels Overlook produced: no
// metadata, trailing data, or content that is not the declared image.
func reencodeTile(raw []byte, media string) (imvaultTile, error) {
	format := "jpeg"
	if media == "image/png" {
		format = "png"
	}
	config, err := decodeImageConfig(format, raw)
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > imvaultMaxTileSide || config.Height > imvaultMaxTileSide {
		return imvaultTile{}, errImvaultReply
	}
	img, err := decodeImage(format, raw)
	if err != nil {
		return imvaultTile{}, errImvaultReply
	}
	var out bytes.Buffer
	if err := encodeImage(format, &out, img); err != nil {
		return imvaultTile{}, fmt.Errorf("re-encode thumbnail: %w", err)
	}
	return imvaultTile{contentType: media, body: out.Bytes()}, nil
}

func decodeImageConfig(format string, raw []byte) (image.Config, error) {
	if format == "png" {
		return png.DecodeConfig(bytes.NewReader(raw))
	}
	return jpeg.DecodeConfig(bytes.NewReader(raw))
}

func decodeImage(format string, raw []byte) (image.Image, error) {
	if format == "png" {
		return png.Decode(bytes.NewReader(raw))
	}
	return jpeg.Decode(bytes.NewReader(raw))
}

func encodeImage(format string, out io.Writer, img image.Image) error {
	if format == "png" {
		return png.Encode(out, img)
	}
	return jpeg.Encode(out, img, &jpeg.Options{Quality: 85})
}
