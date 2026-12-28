// SPDX-License-Identifier: AGPL-3.0-or-later

package familybook

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/token"
)

// Errors a member can act on.
var (
	ErrNoBook   = errors.New("there is no book yet")
	ErrStarted  = errors.New("a book is already started")
	ErrNotYours = errors.New("only the person who added this, or who started the book, can do that")
	ErrTaken    = errors.New("somebody else already added that export")
	ErrTooLarge = errors.New("the file is too large")
	ErrBusy     = errors.New("another upload of yours is still under way")
	ErrNothing  = errors.New("nothing shared in this export is from the book's year")
)

const maxUpload = 20 << 30

// Part is what one export added to the draft.
type Part struct {
	ID       string `json:"id"`
	By       string `json:"by"` // the Overlook account that added it
	App      string `json:"app"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Photos   int    `json:"photos"`
	Words    int    `json:"words"`
	Private  int    `json:"private"`
}

// State is the household's book in the making.
type State struct {
	Title   string   `json:"title"`
	Year    int      `json:"year"`
	Zone    string   `json:"zone"`
	Starter string   `json:"starter"`
	Parts   []Part   `json:"parts"`
	Without []string `json:"without"`
}

// Part finds the part an item belongs to.
func (s State) Part(ref string) (Part, bool) {
	id, _, _ := strings.Cut(ref, "-")
	n := slices.IndexFunc(s.Parts, func(p Part) bool { return p.ID == id })
	if n < 0 {
		return Part{}, false
	}
	return s.Parts[n], true
}

// May reports whether account may change part.
func (s State) May(account string, part Part) bool {
	return account != "" && (account == part.By || account == s.Starter)
}

// Draft keeps the household's one book on disk. An added export is reduced to
// what the book can use before it is kept; the rest is never stored.
type Draft struct {
	dir     string
	mu      sync.Mutex
	state   *State
	exports map[string]*Export
	// adding holds the accounts with an upload under way, one each, and
	// reading lets one export at a time be read.
	adding  map[string]bool
	reading sync.Mutex
	// drawing bounds how many photos are held in memory at once.
	drawing chan struct{}
}

// OpenDraft opens the draft in dir and clears what an interrupted upload left.
func OpenDraft(dir string) (*Draft, error) {
	if err := os.MkdirAll(filepath.Join(dir, "photos"), 0o700); err != nil {
		return nil, err
	}
	d := &Draft{dir: dir, exports: map[string]*Export{}, adding: map[string]bool{}, drawing: make(chan struct{}, 2)}
	stale, err := filepath.Glob(filepath.Join(dir, "upload-*"))
	if err != nil {
		return nil, err
	}
	for _, name := range stale {
		if err := os.Remove(name); err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "book.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("read the family book: %w", err)
	}
	for _, p := range s.Parts {
		if d.exports[p.ID], err = d.load(p); err != nil {
			return nil, fmt.Errorf("read what %s added to the family book: %w", p.Name, err)
		}
	}
	d.state = &s
	return d, nil
}

// State returns a copy of the draft, or ErrNoBook.
func (d *Draft) State() (State, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == nil {
		return State{}, ErrNoBook
	}
	return d.state.clone(), nil
}

func (s State) clone() State {
	s.Parts, s.Without = slices.Clone(s.Parts), slices.Clone(s.Without)
	return s
}

// changeLocked edits the state and keeps the old one when it cannot be saved.
func (d *Draft) changeLocked(edit func(*State) error) error {
	if d.state == nil {
		return ErrNoBook
	}
	next := d.state.clone()
	if err := edit(&next); err != nil {
		return err
	}
	return d.saveLocked(&next)
}

func (d *Draft) saveLocked(s *State) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := replace(filepath.Join(d.dir, "book.json"), raw); err != nil {
		return err
	}
	d.state = s
	return nil
}

// replace writes a whole file or leaves the old one.
func replace(name string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(name), "upload-")
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err == nil {
		err = os.Rename(file.Name(), name)
	}
	if err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}

// Start begins a book when there is none.
func (d *Draft) Start(account, title string, year int, zone string) error {
	location, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" {
		return errors.New("choose a time zone such as America/Los_Angeles")
	}
	if err := (Options{Title: title, Year: year, Zone: location}).valid(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state != nil {
		return ErrStarted
	}
	return d.saveLocked(&State{Title: clean(title), Year: year, Zone: zone, Starter: account})
}

// Discard deletes the book and everything added to it.
func (d *Draft) Discard(account string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == nil {
		return ErrNoBook
	}
	if account == "" || account != d.state.Starter {
		return ErrNotYours
	}
	if err := os.Remove(filepath.Join(d.dir, "book.json")); err != nil {
		return err
	}
	parts := d.state.Parts
	d.state, d.exports = nil, map[string]*Export{}
	var failed error
	for _, p := range parts {
		failed = errors.Join(failed, d.forget(p.ID))
	}
	return failed
}

// forget deletes a part's files. A download that is reading them can finish:
// the open file stays readable until it is garbage collected.
func (d *Draft) forget(id string) error {
	failed := os.Remove(d.file(id))
	drawn, err := filepath.Glob(filepath.Join(d.dir, "photos", id+"-*.jpg"))
	failed = errors.Join(failed, err)
	for _, name := range drawn {
		failed = errors.Join(failed, os.Remove(name))
	}
	return failed
}

func (d *Draft) file(id string) string { return filepath.Join(d.dir, id+".part") }

// Remove takes back everything one export added.
func (d *Draft) Remove(account, id string) error {
	return d.removeWhere(func(s State, p Part) (bool, error) {
		if p.ID != id {
			return false, nil
		}
		if !s.May(account, p) {
			return false, ErrNotYours
		}
		return true, nil
	})
}

// Keep removes what accounts that no longer exist added.
func (d *Draft) Keep(exists func(account string) bool) error {
	return d.removeWhere(func(_ State, p Part) (bool, error) { return !exists(p.By), nil })
}

func (d *Draft) removeWhere(gone func(State, Part) (bool, error)) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == nil {
		return nil
	}
	var kept, removed []Part
	for _, p := range d.state.Parts {
		out, err := gone(*d.state, p)
		if err != nil {
			return err
		}
		if out {
			removed = append(removed, p)
		} else {
			kept = append(kept, p)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	if err := d.changeLocked(func(s *State) error { s.setParts(kept); return nil }); err != nil {
		return err
	}
	var failed error
	for _, p := range removed {
		delete(d.exports, p.ID)
		failed = errors.Join(failed, d.forget(p.ID))
	}
	return failed
}

// setParts replaces the parts and drops choices about parts that are gone.
func (s *State) setParts(parts []Part) {
	s.Parts = parts
	s.Without = slices.DeleteFunc(s.Without, func(ref string) bool { _, ok := s.Part(ref); return !ok })
}

// LeaveOut takes one item out of the book, or puts it back.
func (d *Draft) LeaveOut(account, ref string, out bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	err := d.changeLocked(func(s *State) error {
		part, ok := s.Part(ref)
		if !ok || d.find(ref) == nil {
			return fs.ErrNotExist
		}
		if !s.May(account, part) {
			return ErrNotYours
		}
		s.Without = slices.DeleteFunc(s.Without, func(r string) bool { return r == ref })
		if out {
			s.Without = append(s.Without, ref)
		}
		return nil
	})
	if err != nil || !out {
		return err
	}
	return removeIfThere(filepath.Join(d.dir, "photos", ref+".jpg"))
}

// hidden reports whether ref was left out, for a caller that holds d.mu.
func (d *Draft) hidden(ref string) bool {
	return d.state == nil || slices.Contains(d.state.Without, ref)
}

// find is for a caller that holds d.mu.
func (d *Draft) find(ref string) *item {
	id, number, _ := strings.Cut(ref, "-")
	n, err := strconv.Atoi(number)
	if e := d.exports[id]; err == nil && e != nil && n >= 0 && n < len(e.items) && e.items[n].ref == ref {
		return e.items[n]
	}
	return nil
}

// Describe says in a few words what ref is.
func (d *Draft) Describe(ref string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := d.find(ref)
	switch {
	case i == nil:
		return ""
	case i.kind == photo && i.text == "":
		return "A photo from " + i.at.Format("January 2")
	case i.kind == photo:
		return "Photo: " + cut(i.text, 80)
	case i.kind == song:
		return "Song: " + cut(i.title, 80)
	}
	return cut(strings.ReplaceAll(i.text, "\n", " "), 80)
}

// Add reads an account export for account and keeps what the book can use. A
// newer export of the same app account takes the place of the older one.
func (d *Draft) Add(ctx context.Context, account string, in io.Reader) (Part, error) {
	d.mu.Lock()
	busy := d.adding[account]
	d.adding[account] = true
	d.mu.Unlock()
	if busy {
		return Part{}, ErrBusy
	}
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.adding, account)
	}()
	s, err := d.State()
	if err != nil {
		return Part{}, err
	}
	zone, err := time.LoadLocation(s.Zone)
	if err != nil {
		return Part{}, err
	}
	raw, err := os.CreateTemp(d.dir, "upload-")
	if err != nil {
		return Part{}, err
	}
	defer func() { _ = raw.Close(); _ = os.Remove(raw.Name()) }()
	size, err := io.Copy(raw, io.LimitReader(in, maxUpload+1))
	if err != nil {
		return Part{}, err
	}
	if size > maxUpload {
		return Part{}, ErrTooLarge
	}
	d.reading.Lock()
	defer d.reading.Unlock()
	e, err := Read(raw, size, zone)
	if err != nil {
		return Part{}, err
	}
	if err := ctx.Err(); err != nil {
		return Part{}, err
	}
	id, _ := token.New()
	part := Part{ID: id[:16], By: account, App: e.App, Username: e.Username, Name: e.Name, Private: e.Private}
	e.keepYear(s.Year, zone)
	for _, i := range e.items {
		if i.kind == photo {
			part.Photos++
			size -= int64(min(i.file.CompressedSize64, maxUpload)) //nolint:gosec // bounded
		} else {
			part.Words++
		}
	}
	if len(e.items) == 0 {
		return Part{}, ErrNothing
	}
	if size < 0 { // files that share bytes would take more room than was sent
		return Part{}, errTooMany
	}
	if err := d.store(part, e); err != nil {
		return Part{}, errors.Join(err, removeIfThere(d.file(part.ID)))
	}
	if err := d.replacePart(part); err != nil {
		return Part{}, errors.Join(err, removeIfThere(d.file(part.ID)))
	}
	return part, nil
}

func removeIfThere(name string) error {
	if err := os.Remove(name); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (d *Draft) replacePart(part Part) error {
	loaded, err := d.load(part)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var old []Part
	err = d.changeLocked(func(s *State) error {
		var parts []Part
		for _, p := range s.Parts {
			if p.App != part.App || p.Username != part.Username {
				parts = append(parts, p)
				continue
			}
			if p.By != part.By {
				return ErrTaken
			}
			old = append(old, p)
		}
		s.setParts(append(parts, part))
		return nil
	})
	if err != nil {
		return err
	}
	d.exports[part.ID] = loaded
	for _, p := range old {
		delete(d.exports, p.ID)
		if err := d.forget(p.ID); err != nil {
			return nil //nolint:nilerr // The new part is in; a leftover file is harmless.
		}
	}
	return nil
}

func (e *Export) keepYear(year int, zone *time.Location) {
	e.items = slices.DeleteFunc(e.items, func(i *item) bool { return i.at.In(zone).Year() != year })
	kept := map[*item]bool{}
	for _, i := range e.items {
		kept[i] = true
	}
	for n := range e.albums {
		e.albums[n].photos = slices.DeleteFunc(e.albums[n].photos, func(i *item) bool { return !kept[i] })
	}
	e.albums = slices.DeleteFunc(e.albums, func(a album) bool { return len(a.photos) == 0 })
	e.events = slices.DeleteFunc(e.events, func(v event) bool { return v.start.In(zone).Year() != year })
}

// stored is a part's file: this beside the photos it names by position.
type stored struct {
	Items []storedItem `json:"items"`
	Album []struct {
		Title  string `json:"title"`
		Photos []int  `json:"photos"`
	} `json:"albums"`
	Events []struct {
		Title string    `json:"title"`
		Start time.Time `json:"start"`
	} `json:"events"`
}

type storedItem struct {
	Kind     kind      `json:"kind"`
	At       time.Time `json:"at"`
	Text     string    `json:"text,omitempty"`
	Topic    string    `json:"topic,omitempty"`
	Title    string    `json:"title,omitempty"`
	Artist   string    `json:"artist,omitempty"`
	Rotation int       `json:"rotation,omitempty"`
}

func (d *Draft) store(part Part, e *Export) (err error) {
	file, err := os.OpenFile(d.file(part.ID), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	z := zip.NewWriter(file)
	var out stored
	place := map[*item]int{}
	for n, i := range e.items {
		place[i] = n
		out.Items = append(out.Items, storedItem{i.kind, i.at, i.text, i.topic, i.title, i.artist, i.rotation})
		if i.file != nil {
			if err := copyPhoto(z, i.file, strconv.Itoa(n)); err != nil {
				return err
			}
		}
	}
	for _, a := range e.albums {
		next := struct {
			Title  string `json:"title"`
			Photos []int  `json:"photos"`
		}{Title: a.title}
		for _, p := range a.photos {
			next.Photos = append(next.Photos, place[p])
		}
		out.Album = append(out.Album, next)
	}
	for _, v := range e.events {
		out.Events = append(out.Events, struct {
			Title string    `json:"title"`
			Start time.Time `json:"start"`
		}{v.title, v.start})
	}
	w, err := z.Create("part.json")
	if err != nil {
		return err
	}
	if err := json.NewEncoder(w).Encode(out); err != nil {
		return err
	}
	return errors.Join(z.Close(), file.Sync())
}

// copyPhoto moves a photo between archives without unpacking it.
func copyPhoto(z *zip.Writer, f *zip.File, name string) error {
	in, err := f.OpenRaw()
	if err != nil {
		return err
	}
	out, err := z.CreateRaw(&zip.FileHeader{Name: name, Method: f.Method, CRC32: f.CRC32,
		CompressedSize64: f.CompressedSize64, UncompressedSize64: f.UncompressedSize64})
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return err
}

func (d *Draft) load(p Part) (*Export, error) {
	file, err := os.Open(d.file(p.ID))
	if err != nil {
		return nil, err
	}
	e, err := loadFrom(file, p)
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return e, nil // file stays open for the photos
}

func loadFrom(file *os.File, p Part) (*Export, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	archive, err := zip.NewReader(file, info.Size())
	if err != nil {
		return nil, err
	}
	files := map[string]*zip.File{}
	for _, f := range archive.File {
		files[f.Name] = f
	}
	index := files["part.json"]
	if index == nil {
		return nil, errors.New("the part has no index")
	}
	raw, err := entry(index, 4*maxExportJSON)
	if err != nil {
		return nil, err
	}
	var in stored
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	e := &Export{App: p.App, Username: p.Username, Name: p.Name, Private: p.Private}
	for n, i := range in.Items {
		next := &item{kind: i.Kind, at: i.At, who: p.Username, text: i.Text, topic: i.Topic, title: i.Title, artist: i.Artist,
			rotation: i.Rotation, file: files[strconv.Itoa(n)], ref: p.ID + "-" + strconv.Itoa(n)}
		if next.kind == photo && next.file == nil {
			return nil, errors.New("the part has lost a photo")
		}
		e.items = append(e.items, next)
	}
	for _, a := range in.Album {
		next := album{title: a.Title}
		for _, n := range a.Photos {
			if n < 0 || n >= len(e.items) {
				return nil, errors.New("the part names a photo it does not hold")
			}
			next.photos = append(next.photos, e.items[n])
		}
		e.albums = append(e.albums, next)
	}
	for _, v := range in.Events {
		e.events = append(e.events, event{title: v.Title, start: v.Start})
	}
	return e, nil
}

func (d *Draft) compose() (*book, State, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == nil {
		return nil, State{}, ErrNoBook
	}
	s := d.state.clone()
	zone, err := time.LoadLocation(s.Zone)
	if err != nil {
		return nil, State{}, err
	}
	o := Options{Title: s.Title, Year: s.Year, Zone: zone, without: map[string]bool{}}
	for _, ref := range s.Without {
		o.without[ref] = true
	}
	var exports []*Export
	for _, p := range s.Parts {
		exports = append(exports, d.exports[p.ID])
	}
	b, err := compose(exports, o)
	return b, s, err
}

// Page writes the book as a page whose photos are at photos/REF.jpg. While
// editing, account sees a button on each thing it may leave out.
func (d *Draft) Page(w io.Writer, account string, edit Editing) error {
	b, s, err := d.compose()
	if err != nil {
		return err
	}
	edit.may = func(ref string) bool { part, ok := s.Part(ref); return ok && s.May(account, part) }
	b.Edit = &edit
	for _, p := range b.Pages {
		for _, f := range p.Photos {
			f.Src, f.Drop = "photos/"+f.Ref+".jpg", edit.drop(f.Ref, p.Number)
		}
		for n := range p.Said {
			p.Said[n].Drop = edit.drop(p.Said[n].Ref, p.Number)
		}
	}
	var page bytes.Buffer
	if err := bookPage.Execute(&page, b); err != nil {
		return err
	}
	_, err = w.Write(page.Bytes())
	return err
}

// Photo returns a photo ready for the book. It is drawn once and kept.
func (d *Draft) Photo(ctx context.Context, ref string) ([]byte, error) {
	d.mu.Lock()
	i := d.find(ref)
	hidden := d.hidden(ref)
	d.mu.Unlock()
	if i == nil || hidden || i.kind != photo {
		return nil, fs.ErrNotExist
	}
	return d.draw(ctx, i)
}

func (d *Draft) draw(ctx context.Context, i *item) ([]byte, error) {
	name := filepath.Join(d.dir, "photos", i.ref+".jpg")
	if data, err := os.ReadFile(name); err == nil {
		return data, nil
	}
	select {
	case d.drawing <- struct{}{}:
		defer func() { <-d.drawing }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	data, err := printed(i)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.find(i.ref) == i && !d.hidden(i.ref) { // nothing is kept of what was taken out meanwhile
		if err := replace(name, data); err != nil {
			return nil, err
		}
	}
	return data, nil
}

// Download writes the whole book as a zip that opens anywhere.
func (d *Draft) Download(ctx context.Context, w io.Writer) error {
	b, _, err := d.compose()
	if err != nil {
		return err
	}
	z := zip.NewWriter(w)
	folder := strconv.Itoa(b.Year) + " family book/"
	_, err = b.save(ctx, func(i *item) ([]byte, error) { return d.draw(ctx, i) }, func(name string, data []byte) error {
		out, err := z.CreateHeader(&zip.FileHeader{Name: folder + name, Method: zip.Store, Modified: time.Now()})
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	})
	if err != nil {
		return err
	}
	return z.Close()
}
