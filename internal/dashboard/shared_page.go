// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
	"unicode/utf8"
)

// The household page is one installation-wide page that every named account
// can read and edit. It lives in its own row so personal dashboards, account
// removal, and personal backups never touch it.
const (
	sharedPageID   = "shared"
	sharedPageName = "Household"
	sharedSchema   = 1
	maxSharedItems = 24
)

// These are shown to people as they are, so they are written as sentences.
//
//nolint:staticcheck // ST1005: user-facing sentences.
var (
	errSharedOff     = errors.New("The shared page is turned off.")
	errSharedWidget  = errors.New("Someone else changed this widget first. Reload to see their change, then try again.")
	errSharedLayout  = errors.New("The shared page changed since you opened it. Reload to see the latest version, then try again.")
	errSharedMissing = errors.New("This widget is no longer on the shared page. Reload to see the latest version.")
	errSharedFull    = errors.New("The shared page has room for 24 widgets. Remove one to add another.")
	errSharedRepeat  = errors.New("This widget is already on the shared page. Reload and try again.")
)

// sharedDocument is the stored form. Revision changes on every write and
// guards the database row. Layout changes when widgets are added, removed,
// or reordered, or when page settings change. Each widget has its own
// version in Changes so that edits to different widgets never conflict.
type sharedDocument struct {
	Schema   int                     `json:"schema"`
	Revision uint64                  `json:"revision"`
	Layout   uint64                  `json:"layout"`
	Enabled  bool                    `json:"enabled"`
	Page     Page                    `json:"page"`
	Changes  map[string]sharedChange `json:"changes"`
}

// sharedChange records the account key, never the display name, so renamed
// accounts show their current name and removed accounts show no name.
type sharedChange struct {
	Version uint64    `json:"version"`
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at"`
}

// widgetChange is the display form shown on web cards and terminal views.
type widgetChange struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

type sharedLayout struct {
	Layout   uint64   `json:"layout"`
	Columns  int      `json:"columns"`
	Place    *Place   `json:"place"`
	TimeZone string   `json:"timeZone"`
	Order    []string `json:"order"`
	// Wide lists the widgets shown two columns wide. Left out, every
	// widget keeps its width, as older pages that only sent an order expect.
	Wide []string `json:"wide"`
}

type SharedPage struct {
	db   *sql.DB
	now  func() time.Time
	mu   sync.RWMutex
	data []byte
	// view is data decoded once. Readers share it and must not change it.
	view sharedDocument
}

// publish makes validated, stored bytes the page readers see. The caller holds
// p.mu for writing, or owns p before anyone else can read it.
func (p *SharedPage) publish(data []byte) {
	view, _ := decodeShared(data)
	p.data, p.view = data, view
}

// current returns the shared page every reader shares, without decoding and
// validating it again. Treat it as read-only; Snapshot gives a copy.
func (p *SharedPage) current() sharedDocument {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.view
}

func defaultSharedDocument() sharedDocument {
	return sharedDocument{
		Schema: sharedSchema, Revision: 1, Layout: 1,
		Page:    Page{ID: sharedPageID, Name: sharedPageName, Columns: 3, Widgets: []Widget{}},
		Changes: map[string]sharedChange{},
	}
}

// SharedPage opens the installation's shared page, creating it turned off.
func (s *Settings) SharedPage(ctx context.Context) (*SharedPage, error) {
	page := &SharedPage{db: s.db, now: time.Now}
	initial, err := encodeShared(defaultSharedDocument())
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO shared_page (id,revision,document) VALUES (1,1,?)
		ON CONFLICT (id) DO NOTHING`, string(initial)); err != nil {
		return nil, err
	}
	data, err := page.load(ctx)
	if err != nil {
		return nil, err
	}
	page.publish(data)
	return page, nil
}

func (p *SharedPage) load(ctx context.Context) ([]byte, error) {
	var data []byte
	if err := p.db.QueryRowContext(ctx, "SELECT document FROM shared_page WHERE id=1").Scan(&data); err != nil {
		return nil, err
	}
	if _, err := decodeShared(data); err != nil {
		return nil, err
	}
	return data, nil
}

func (p *SharedPage) Snapshot() sharedDocument {
	p.mu.RLock()
	defer p.mu.RUnlock()
	// The stored bytes were validated before they were published.
	d, _ := decodeShared(p.data)
	return d
}

func decodeShared(content []byte) (sharedDocument, error) {
	if len(content) > maxStateBytes {
		return sharedDocument{}, errTooLarge
	}
	if !utf8.Valid(content) {
		return sharedDocument{}, errors.New("invalid shared page encoding")
	}
	var d sharedDocument
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil || decoder.Decode(new(any)) != io.EOF {
		return sharedDocument{}, errors.New("invalid shared page JSON")
	}
	return d, validateShared(d)
}

func encodeShared(d sharedDocument) ([]byte, error) {
	if err := validateShared(d); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(d)
	if len(encoded) > maxStateBytes {
		return nil, errTooLarge
	}
	return encoded, err
}

func validateShared(d sharedDocument) error {
	if d.Schema != sharedSchema || d.Revision == 0 || d.Revision > maxRevision || d.Layout == 0 || d.Layout > maxRevision {
		return errors.New("unsupported shared page schema or revision")
	}
	if d.Page.ID != sharedPageID {
		return errors.New("invalid shared page")
	}
	if err := validatePage(d.Page, map[string]bool{}, validateSharedWidget); err != nil {
		return err
	}
	if len(d.Changes) != len(d.Page.Widgets) {
		return errors.New("every shared widget needs one change record")
	}
	for _, widget := range d.Page.Widgets {
		change, ok := d.Changes[widget.ID]
		if !ok || change.Version == 0 || change.Version > maxRevision || change.At.IsZero() ||
			(change.By != "" && !ValidUsername(change.By)) {
			return errors.New("invalid shared widget change record")
		}
	}
	return nil
}

// sharedWidgetKind lists the widgets that hold their own content or use
// installation-wide settings. Tidings shelves and task sources depend on one
// account's credentials or access list, so they stay on personal pages.
func sharedWidgetKind(kind string) bool {
	switch kind {
	case "links", "notes", "tasks", "clock", "calendar", "countdown", "agenda", "timer",
		"weather", "map", "route", "photo", "feed", "headlines", "apps", "app-health":
		return true
	}
	return false
}

func validateSharedWidget(w Widget) error {
	if !sharedWidgetKind(w.Kind) {
		return errors.New("this widget uses one account's private connections, so it stays on personal pages")
	}
	if len(w.Calendars) != 0 {
		return errors.New("calendar connections belong to one account; add shared dates to the widget instead")
	}
	return validateWidget(w)
}

func bump(value *uint64) error {
	if *value >= maxRevision {
		return errors.New("shared page revision limit reached")
	}
	*value++
	return nil
}

// update applies one change to a fresh copy and writes it only when the row
// still has the revision the change was based on.
func (p *SharedPage) update(ctx context.Context, change func(*sharedDocument) error) (sharedDocument, error) {
	ctx = context.WithoutCancel(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	next, err := decodeShared(p.data)
	if err != nil {
		return sharedDocument{}, err
	}
	revision := next.Revision
	if err := change(&next); err != nil {
		return sharedDocument{}, err
	}
	if err := bump(&next.Revision); err != nil {
		return sharedDocument{}, err
	}
	encoded, err := encodeShared(next)
	if err != nil {
		return sharedDocument{}, err
	}
	result, err := p.db.ExecContext(ctx, "UPDATE shared_page SET revision=?,document=? WHERE id=1 AND revision=?",
		next.Revision, string(encoded), revision)
	if err != nil {
		return sharedDocument{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return sharedDocument{}, err
	}
	if count == 0 {
		data, err := p.load(ctx)
		if err != nil {
			return sharedDocument{}, err
		}
		p.publish(data)
		return sharedDocument{}, errSharedLayout
	}
	p.publish(encoded)
	return next, nil
}

func (p *SharedPage) stamp(actor string, version uint64) sharedChange {
	return sharedChange{Version: version, By: actor, At: p.now().UTC().Truncate(time.Second)}
}

func sharedIndex(d *sharedDocument, id string) int {
	for i, widget := range d.Page.Widgets {
		if widget.ID == id {
			return i
		}
	}
	return -1
}

func (p *SharedPage) AddWidget(ctx context.Context, actor string, widget Widget) (sharedDocument, error) {
	return p.update(ctx, func(d *sharedDocument) error {
		if !d.Enabled {
			return errSharedOff
		}
		if len(d.Page.Widgets) >= maxSharedItems {
			return errSharedFull
		}
		if sharedIndex(d, widget.ID) >= 0 || widget.ID == sharedPageID {
			return errSharedRepeat
		}
		d.Page.Widgets = append(d.Page.Widgets, widget)
		d.Changes[widget.ID] = p.stamp(actor, 1)
		return bump(&d.Layout)
	})
}

// UpdateWidget replaces one widget when the caller saw its current version.
func (p *SharedPage) UpdateWidget(ctx context.Context, actor, id string, version uint64, widget Widget) (sharedDocument, error) {
	return p.update(ctx, func(d *sharedDocument) error {
		if !d.Enabled {
			return errSharedOff
		}
		i := sharedIndex(d, id)
		if i < 0 {
			return errSharedMissing
		}
		current := d.Changes[id].Version
		if version != current {
			return errSharedWidget
		}
		if current >= maxRevision {
			return errors.New("shared widget revision limit reached")
		}
		widget.ID = id
		d.Page.Widgets[i] = widget
		d.Changes[id] = p.stamp(actor, current+1)
		return nil
	})
}

func (p *SharedPage) RemoveWidget(ctx context.Context, id string, version uint64) (sharedDocument, error) {
	return p.update(ctx, func(d *sharedDocument) error {
		if !d.Enabled {
			return errSharedOff
		}
		i := sharedIndex(d, id)
		if i < 0 {
			return errSharedMissing
		}
		if d.Changes[id].Version != version {
			return errSharedWidget
		}
		d.Page.Widgets = append(d.Page.Widgets[:i], d.Page.Widgets[i+1:]...)
		delete(d.Changes, id)
		return bump(&d.Layout)
	})
}

// UpdateLayout changes the order, widths, columns, location, and time zone
// together. The order must list exactly the widgets the caller saw, and
// wide only widgets from it.
func (p *SharedPage) UpdateLayout(ctx context.Context, layout sharedLayout) (sharedDocument, error) {
	return p.update(ctx, func(d *sharedDocument) error {
		if !d.Enabled {
			return errSharedOff
		}
		if layout.Layout != d.Layout || len(layout.Order) != len(d.Page.Widgets) {
			return errSharedLayout
		}
		widgets := make([]Widget, 0, len(layout.Order))
		seen := make(map[string]bool, len(layout.Order))
		for _, id := range layout.Order {
			i := sharedIndex(d, id)
			if i < 0 || seen[id] {
				return errSharedLayout
			}
			seen[id] = true
			widgets = append(widgets, d.Page.Widgets[i])
		}
		if layout.Wide != nil {
			wide := make(map[string]bool, len(layout.Wide))
			for _, id := range layout.Wide {
				if !seen[id] || wide[id] {
					return errSharedLayout
				}
				wide[id] = true
			}
			for i := range widgets {
				widgets[i].Wide = wide[widgets[i].ID]
			}
		}
		d.Page.Widgets = widgets
		d.Page.Columns, d.Page.Place, d.Page.TimeZone = layout.Columns, layout.Place, layout.TimeZone
		return bump(&d.Layout)
	})
}

// Configure turns the page on or off and renames it. Turning it off keeps
// every widget so the page returns unchanged.
func (p *SharedPage) Configure(ctx context.Context, enabled bool, name string) (sharedDocument, error) {
	return p.update(ctx, func(d *sharedDocument) error {
		d.Enabled = enabled
		d.Page.Name = name
		return nil
	})
}

// Restore replaces the page from a backup. Every restored widget gets a new
// version so that open editors notice the change.
func (p *SharedPage) Restore(ctx context.Context, actor string, revision uint64, page Page) (sharedDocument, error) {
	return p.update(ctx, func(d *sharedDocument) error {
		if revision != d.Revision {
			return errSharedLayout
		}
		page.ID = sharedPageID
		page.shared = false
		if page.Widgets == nil {
			page.Widgets = []Widget{}
		}
		changes := make(map[string]sharedChange, len(page.Widgets))
		for _, widget := range page.Widgets {
			version := d.Changes[widget.ID].Version
			if version >= maxRevision {
				return errors.New("shared widget revision limit reached")
			}
			changes[widget.ID] = p.stamp(actor, version+1)
		}
		d.Page, d.Changes = page, changes
		return bump(&d.Layout)
	})
}
