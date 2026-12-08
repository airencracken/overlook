// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/airencracken/comfylib/ui"
	"github.com/airencracken/comfylib/websearch"
)

const (
	Schema        = 1
	maxStateBytes = 256 << 10
	maxRevision   = (1 << 53) - 1
)

var (
	errConflict = errors.New("the dashboard changed in another tab")
	errTooLarge = errors.New("the dashboard exceeds its storage limit")
	idPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

func ValidDashboardID(id string) bool { return idPattern.MatchString(id) }

type Dashboard struct {
	Schema    int                 `json:"schema"`
	Revision  uint64              `json:"revision"`
	Theme     string              `json:"theme"`
	Palette   string              `json:"palette,omitempty"`
	Search    string              `json:"search"`
	SearchURL string              `json:"searchUrl,omitempty"`
	Providers ProviderPreferences `json:"providers,omitzero"`
	Pages     []Page              `json:"pages"`
}

type Page struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Columns int      `json:"columns"`
	Widgets []Widget `json:"widgets"`
}

type Widget struct {
	ID         string        `json:"id"`
	Kind       string        `json:"kind"`
	Title      string        `json:"title"`
	Wide       bool          `json:"wide,omitempty"`
	Links      []Link        `json:"links,omitempty"`
	Text       string        `json:"text,omitempty"`
	TimeZone   string        `json:"timeZone,omitempty"`
	Zones      []string      `json:"zones,omitempty"`
	TimeFormat string        `json:"timeFormat,omitempty"`
	FeedURL    string        `json:"feedUrl,omitempty"`
	Tasks      []Task        `json:"tasks,omitempty"`
	Place      *Place        `json:"place,omitempty"`
	Origin     *Place        `json:"origin,omitempty"`
	Units      string        `json:"units,omitempty"`
	Provider   string        `json:"provider,omitempty"`
	Mode       string        `json:"mode,omitempty"`
	Date       string        `json:"date,omitempty"`
	Limit      int           `json:"limit,omitempty"`
	Shelf      string        `json:"shelf,omitempty"`
	Events     []AgendaEvent `json:"events,omitempty"`
	Timer      *Timer        `json:"timer,omitempty"`
	Photo      *Photo        `json:"photo,omitempty"`
}

type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Task struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

func initial(appLinks []Link) Dashboard {
	return Dashboard{Schema: Schema, Revision: 1, Theme: "system", Search: "duckduckgo", Pages: []Page{{
		ID: "home", Name: "Home", Columns: 3, Widgets: []Widget{
			{ID: "quick-links", Kind: "links", Title: "Quick links", Links: appLinks},
			{ID: "notes", Kind: "notes", Title: "Notes"},
			{ID: "clock", Kind: "clock", Title: "Clock"},
			{ID: "checklist", Kind: "tasks", Title: "Checklist"},
		},
	}}}
}

type Store struct {
	mu   sync.RWMutex
	path string
	data []byte
}

func Open(directory string, links []Link) (*Store, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(directory, "dashboard.json")}
	file, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		data := initial(links)
		if err := validate(data); err != nil {
			return nil, err
		}
		s.data, err = json.Marshal(data)
		if err != nil {
			return nil, err
		}
		return s, writeFile(s.path, s.data)
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := decode(file)
	if err != nil {
		return nil, fmt.Errorf("read saved dashboard: %w", err)
	}
	s.data, err = json.Marshal(data)
	return s, err
}

func (s *Store) Snapshot() Dashboard {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var data Dashboard
	// Every write stores only successfully encoded Dashboard values.
	_ = json.Unmarshal(s.data, &data)
	return data
}

func (s *Store) Save(next Dashboard) (Dashboard, error) {
	if err := validate(next); err != nil {
		return Dashboard{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var current struct{ Revision uint64 }
	_ = json.Unmarshal(s.data, &current)
	if next.Revision != current.Revision {
		return Dashboard{}, errConflict
	}
	if next.Revision == maxRevision {
		return Dashboard{}, errors.New("dashboard revision limit reached")
	}
	next.Revision++
	encoded, err := json.Marshal(next)
	if err != nil {
		return Dashboard{}, err
	}
	if len(encoded) > maxStateBytes {
		return Dashboard{}, errTooLarge
	}
	if err := writeFile(s.path, encoded); err != nil {
		return Dashboard{}, err
	}
	s.data = encoded
	return next, nil
}

func writeFile(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".dashboard-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func decode(r io.Reader) (Dashboard, error) {
	content, err := io.ReadAll(io.LimitReader(r, maxStateBytes+1))
	if len(content) > maxStateBytes {
		return Dashboard{}, errTooLarge
	}
	if err != nil || !utf8.Valid(content) {
		return Dashboard{}, errors.New("invalid dashboard file size or encoding")
	}
	var d Dashboard
	decoder := json.NewDecoder(strings.NewReader(string(content)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil || decoder.Decode(new(any)) != io.EOF {
		return Dashboard{}, errors.New("invalid dashboard JSON")
	}
	return d, validate(d)
}

func textOK(value string, max int, allowEmpty, multiline bool) bool {
	if (!allowEmpty && strings.TrimSpace(value) == "") || utf8.RuneCountInString(value) > max || !utf8.ValidString(value) {
		return false
	}
	return !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\r' || r == '\t'))
	})
}

// webURL is also used for links read from publishers. Dashboard links may
// lead to locally hosted apps because only the browser follows them.
func webURL(raw string) (*url.URL, error) {
	if len(raw) > 2048 || strings.ContainsFunc(raw, unicode.IsSpace) || strings.ContainsFunc(raw, unicode.IsControl) || strings.Contains(raw, "\\") {
		return nil, errors.New("enter an HTTP or HTTPS address")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("enter an HTTP or HTTPS address")
	}
	return u, nil
}

func validate(d Dashboard) error {
	if d.Schema != Schema || d.Revision == 0 || d.Revision > maxRevision {
		return errors.New("unsupported dashboard schema or revision")
	}
	if d.Theme != "system" && d.Theme != "light" && d.Theme != "dark" {
		return errors.New("choose a valid theme")
	}
	if d.Palette != "" {
		if _, err := ui.ParsePalette(d.Palette); err != nil {
			return errors.New("choose a shared color palette")
		}
	}
	if err := d.Providers.validate(); err != nil {
		return err
	}
	if _, err := websearch.BrowserAddress(d.Search, d.SearchURL); err != nil {
		return err
	}
	if len(d.Pages) < 1 || len(d.Pages) > 8 {
		return errors.New("keep between one and eight pages")
	}
	ids := map[string]bool{}
	for _, page := range d.Pages {
		if !idPattern.MatchString(page.ID) || ids[page.ID] || !textOK(page.Name, 48, false, false) ||
			page.Columns < 1 || page.Columns > 4 || len(page.Widgets) > 24 {
			return errors.New("invalid page name, layout, or widget count")
		}
		ids[page.ID] = true
		for _, widget := range page.Widgets {
			if !idPattern.MatchString(widget.ID) || ids[widget.ID] || !textOK(widget.Title, 60, false, false) {
				return errors.New("invalid or repeated widget")
			}
			ids[widget.ID] = true
			if err := validateWidget(widget); err != nil {
				return fmt.Errorf("%s: %w", widget.Title, err)
			}
		}
	}
	return nil
}

func validateWidget(w Widget) error {
	switch w.Kind {
	case "links":
		if len(w.Links) > 30 {
			return errors.New("use up to 30 links per widget")
		}
		for _, link := range w.Links {
			if !textOK(link.Label, 80, false, false) {
				return errors.New("give each link a name")
			}
			if _, err := webURL(link.URL); err != nil {
				return err
			}
		}
	case "notes":
		if !textOK(w.Text, 5000, true, true) {
			return errors.New("use up to 5,000 characters per note")
		}
	case "tasks":
		if len(w.Tasks) > 40 {
			return errors.New("use up to 40 checklist items")
		}
		for _, task := range w.Tasks {
			if !textOK(task.Text, 160, false, false) {
				return errors.New("checklist items need between 1 and 160 characters")
			}
		}
	case "clock":
		return validateClock(w)
	case "feed":
		_, err := feedAddress(w.FeedURL)
		return err
	case "headlines":
		return validateHeadlines(w.Links, w.Limit)
	case "tidings":
		if (w.Shelf != "unread" && w.Shelf != "saved") || w.Limit < 1 || w.Limit > tidingsShelfLimit {
			return errors.New("choose the Unread or Saved shelf and show between one and twelve stories")
		}
	case "agenda":
		return validateAgenda(w)
	case "timer":
		return validateTimer(w.Timer)
	case "photo":
		return validatePhoto(w.Photo)
	case "weather", "map", "route":
		return validateConnector(w)
	case "task-list":
		if !idPattern.MatchString(w.Provider) {
			return errors.New("choose a task source")
		}
	case "calendar", "apps":
		return nil
	case "countdown":
		if _, err := time.Parse(time.DateOnly, w.Date); err != nil || len(w.Date) != 10 || w.Date < "0001-01-01" {
			return errors.New("choose a date for the countdown")
		}
	default:
		return errors.New("unknown widget type")
	}
	return nil
}

func validateClock(w Widget) error {
	if w.TimeFormat != "" && w.TimeFormat != "system" && w.TimeFormat != "12" && w.TimeFormat != "24" {
		return errors.New("choose system, 12-hour, or 24-hour time")
	}
	if len(w.Zones) > 8 || (len(w.Zones) != 0 && w.TimeZone != "") {
		return errors.New("choose up to eight clock time zones")
	}
	zones := w.Zones
	if w.TimeZone != "" {
		zones = []string{w.TimeZone}
	}
	seen := make(map[string]bool)
	for _, zone := range zones {
		if seen[zone] {
			return errors.New("use each clock time zone once")
		}
		seen[zone] = true
		if zone == "local" {
			continue
		}
		if !textOK(zone, 80, false, false) || zone == "Local" {
			return errors.New("choose a time zone such as America/Los_Angeles")
		}
		if _, err := time.LoadLocation(zone); err != nil {
			return errors.New("choose a time zone such as America/Los_Angeles")
		}
	}
	return nil
}
