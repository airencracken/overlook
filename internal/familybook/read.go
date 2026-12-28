// SPDX-License-Identifier: AGPL-3.0-or-later

// Package familybook makes a book of a household's year from the account
// exports its members choose to add. It reads only what an export's owner made
// and shared with the household, asks no server for anything, and writes a
// folder that opens in any browser and prints as a book.
package familybook

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	maxExportJSON = 64 << 20
	maxPhotoBytes = 64 << 20
	maxItems      = 200_000
	maxListed     = 5 * maxItems
	maxText       = 20_000
	maxDirectory  = 32 << 20 // the archive's own list of files
)

// ErrUnknown is an upload that is not an export this package reads.
var ErrUnknown = errors.New("this is not an account export from Imvault, Folkweave, Witmoot or Songstead")

type kind int

const (
	photo kind = iota
	post
	talk
	song
)

// item is one thing a member made.
type item struct {
	kind          kind
	at            time.Time
	who           string // lowercase username, the same across the apps
	text          string
	topic         string // the conversation a talk item belongs to
	title, artist string
	file          *zip.File
	rotation      int
	ref           string // names the item in a draft
}

type album struct {
	title  string
	photos []*item
}

type event struct {
	title string
	start time.Time
}

// Export is what one member's export adds to a book.
type Export struct {
	App, Username, Name string
	// Private counts what was left out because it was not shared with the
	// household, was deleted, or was made by somebody else.
	Private int

	items  []*item
	albums []album
	events []event
}

// Read reads one export. Dates without a zone, which cameras record, are taken
// as local time in zone. The reader must stay open until the book is written.
func Read(r io.ReaderAt, size int64, zone *time.Location) (*Export, error) {
	budget := &frugal{from: r, left: maxDirectory}
	archive, err := zip.NewReader(budget, size)
	if budget.spent {
		return nil, errTooMany
	}
	budget.open = true
	if err != nil {
		if size > maxExportJSON {
			return nil, ErrUnknown
		}
		raw, err := io.ReadAll(io.NewSectionReader(r, 0, size))
		if err != nil {
			return nil, err
		}
		if crowded(raw) {
			return nil, errTooMany
		}
		return readSongstead(raw)
	}
	files := map[string]*zip.File{}
	for _, f := range archive.File {
		if files[f.Name] != nil {
			return nil, errors.New("the export holds two files with one name")
		}
		files[f.Name] = f
	}
	if f := files["account.json"]; f != nil {
		raw, err := entry(f, maxExportJSON)
		if err != nil {
			return nil, err
		}
		if crowded(raw) {
			return nil, errTooMany
		}
		return readFolkweave(raw, files)
	}
	f := files["manifest.json"]
	if f == nil {
		return nil, ErrUnknown
	}
	raw, err := entry(f, maxExportJSON)
	if err != nil {
		return nil, err
	}
	if crowded(raw) {
		return nil, errTooMany
	}
	var head struct {
		Format string          `json:"format"`
		Files  json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf("read the export: %w", err)
	}
	switch {
	case head.Format == "witmoot-account-export":
		return readWitmoot(raw)
	case head.Format == "witmoot-community-export":
		return nil, errors.New("this is the whole forum's archive; add each member's own account export instead")
	case head.Format == "" && head.Files != nil:
		return readImvault(raw, files, zone)
	}
	return nil, ErrUnknown
}

var errTooMany = errors.New("the export holds too many things for a book")

// frugal bounds how much of an archive is read while listing its files, since
// that list is held in memory whole.
type frugal struct {
	from        io.ReaderAt
	left        int64
	open, spent bool
}

func (f *frugal) ReadAt(p []byte, at int64) (int, error) {
	if f.open {
		return f.from.ReadAt(p, at)
	}
	if f.left -= int64(len(p)); f.left < 0 {
		f.spent = true
		return 0, errTooMany
	}
	return f.from.ReadAt(p, at)
}

// list is a JSON array of at most maxItems things, refused before it is held.
type list[T any] []T

func (l *list[T]) UnmarshalJSON(raw []byte) error {
	*l = nil // a repeated key replaces, as it does in encoding/json
	in := json.NewDecoder(bytes.NewReader(raw))
	start, err := in.Token()
	if err != nil || start == nil {
		return err
	}
	if start != json.Delim('[') {
		return errors.New("a list is not a list")
	}
	for in.More() {
		if len(*l) == maxItems {
			return errTooMany
		}
		var one T
		if err := in.Decode(&one); err != nil {
			return err
		}
		*l = append(*l, one)
	}
	return nil
}

// crowded reports whether all of an export's lists together hold more than
// maxListed things, or nest absurdly. It looks before anything is decoded.
func crowded(raw []byte) bool {
	var inside []byte
	quoted, listed := false, 0
	for n := 0; n < len(raw); n++ {
		switch c := raw[n]; {
		case quoted && c == '\\':
			n++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '[' || c == '{':
			if c == '[' {
				listed++
			}
			if inside = append(inside, c); len(inside) > 50 || listed > maxListed {
				return true
			}
		case (c == ']' || c == '}') && len(inside) > 0:
			inside = inside[:len(inside)-1]
		case c == ',' && len(inside) > 0 && inside[len(inside)-1] == '[':
			if listed++; listed > maxListed {
				return true
			}
		}
	}
	return false
}

func entry(f *zip.File, limit int64) ([]byte, error) {
	if f.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("%s is too large", f.Name)
	}
	in, err := f.Open()
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err = errors.Join(err, in.Close()); err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is too large", f.Name)
	}
	return data, nil
}

func newExport(app, username, name string) (*Export, error) {
	e := &Export{App: app, Username: strings.ToLower(clean(username)), Name: clean(name)}
	if e.Username == "" || len(e.Username) > 100 {
		return nil, errors.New("the export does not say whose it is")
	}
	if e.Name == "" || len(e.Name) > 200 {
		e.Name = clean(username)
	}
	return e, nil
}

func (e *Export) add(i *item) *item {
	i.who = e.Username
	i.text = clean(i.text)
	i.topic, i.title, i.artist = clean(i.topic), clean(i.title), clean(i.artist)
	e.items = append(e.items, i)
	return i
}

func (e *Export) checked() (*Export, error) {
	if len(e.items) > maxItems {
		return nil, errTooMany
	}
	used := map[*zip.File]bool{}
	for _, i := range e.items {
		if i.file == nil {
			continue
		}
		if used[i.file] || max(i.file.UncompressedSize64, i.file.CompressedSize64) > maxPhotoBytes {
			return nil, errors.New("the export lists one photo twice, or one far too large")
		}
		used[i.file] = true
	}
	return e, nil
}

func readImvault(raw []byte, files map[string]*zip.File, zone *time.Location) (*Export, error) {
	var in struct {
		Account struct {
			Username string `json:"username"`
			Profile  struct {
				Name string `json:"name"`
			} `json:"profile"`
		} `json:"account"`
		Files list[struct {
			ID          string    `json:"id"`
			Description string    `json:"description"`
			Path        string    `json:"path"`
			Kind        string    `json:"kind"`
			Visibility  string    `json:"visibility"`
			Rotation    int       `json:"rotation"`
			Created     time.Time `json:"created_at"`
			Taken       string    `json:"taken_at"`
			Trashed     *string   `json:"trashed_at"`
		}] `json:"files"`
		Albums list[struct {
			Title      string   `json:"title"`
			Visibility string   `json:"visibility"`
			Files      []string `json:"file_ids"`
		}] `json:"albums"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("read the Imvault export: %w", err)
	}
	e, err := newExport("Imvault", in.Account.Username, in.Account.Profile.Name)
	if err != nil {
		return nil, err
	}
	shared := func(level string) bool { return level == "members" || level == "public" }
	byID := map[string]*item{}
	for _, f := range in.Files {
		if f.Trashed != nil || !shared(f.Visibility) {
			e.Private++
			continue
		}
		if f.Kind != "image" || files[f.Path] == nil {
			continue
		}
		at := f.Created
		if taken, err := time.ParseInLocation("2006-01-02T15:04:05", f.Taken, zone); err == nil {
			at = taken
		}
		byID[f.ID] = e.add(&item{kind: photo, at: at, text: f.Description, file: files[f.Path], rotation: f.Rotation})
	}
	for _, a := range in.Albums {
		if !shared(a.Visibility) {
			continue
		}
		next := album{title: clean(a.Title)}
		for _, id := range a.Files {
			if p := byID[id]; p != nil {
				next.photos = append(next.photos, p)
			}
		}
		if next.title != "" && len(next.photos) > 0 {
			e.albums = append(e.albums, next)
		}
	}
	return e.checked()
}

func readFolkweave(raw []byte, files map[string]*zip.File) (*Export, error) {
	var in struct {
		User struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
			Name     string `json:"name"`
		} `json:"user"`
		Posts list[struct {
			Author struct {
				ID int64 `json:"id"`
			} `json:"author"`
			Body    string    `json:"body"`
			Created time.Time `json:"created_at"`
			Photos  list[struct {
				ID  string `json:"id"`
				Alt string `json:"alt"`
			}] `json:"photos"`
			Event *struct {
				Title string    `json:"title"`
				Start time.Time `json:"starts_at"`
			} `json:"event"`
		}] `json:"posts"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("read the Folkweave export: %w", err)
	}
	e, err := newExport("Folkweave", in.User.Username, in.User.Name)
	if err != nil {
		return nil, err
	}
	for _, p := range in.Posts {
		if p.Author.ID != in.User.ID {
			e.Private++
			continue
		}
		if strings.TrimSpace(p.Body) != "" {
			e.add(&item{kind: post, at: p.Created, text: p.Body})
		}
		for _, picture := range p.Photos {
			if f := files["photos/"+picture.ID+".jpg"]; f != nil {
				e.add(&item{kind: photo, at: p.Created, text: picture.Alt, file: f})
			}
		}
		if p.Event != nil && clean(p.Event.Title) != "" {
			e.events = append(e.events, event{title: clean(p.Event.Title), start: p.Event.Start})
		}
	}
	return e.checked()
}

func readWitmoot(raw []byte) (*Export, error) {
	var in struct {
		Account struct {
			Username string `json:"username"`
			Profile  struct {
				Name string `json:"name"`
			} `json:"profile"`
		} `json:"account"`
		Topics list[struct {
			ID       int64  `json:"id"`
			Audience string `json:"audience"`
		}] `json:"topics"`
		Posts list[struct {
			TopicID int64     `json:"topic_id"`
			Topic   string    `json:"topic_title"`
			Body    string    `json:"body"`
			Author  string    `json:"author"`
			Number  int64     `json:"number"`
			Created time.Time `json:"created_at"`
			Removed bool      `json:"removed"`
		}] `json:"posts"`
		Events list[struct {
			TopicID int64     `json:"topic_id"`
			Title   string    `json:"topic_title"`
			Start   time.Time `json:"starts_at"`
		}] `json:"events"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("read the Witmoot export: %w", err)
	}
	e, err := newExport("Witmoot", in.Account.Username, in.Account.Profile.Name)
	if err != nil {
		return nil, err
	}
	// A conversation the member can no longer read has no title.
	open := map[int64]bool{}
	for _, t := range in.Topics {
		open[t.ID] = t.Audience == "members" || t.Audience == "public"
	}
	hosted := map[int64]bool{}
	for _, p := range in.Posts {
		if p.Removed || !open[p.TopicID] || clean(p.Topic) == "" || !strings.EqualFold(p.Author, in.Account.Username) {
			e.Private++
			continue
		}
		hosted[p.TopicID] = hosted[p.TopicID] || p.Number == 1
		if strings.TrimSpace(p.Body) != "" {
			e.add(&item{kind: talk, at: p.Created, text: p.Body, topic: p.Topic})
		}
	}
	// The export also holds events this member only answered. The event
	// belongs to whoever wrote the first post.
	for _, v := range in.Events {
		if !hosted[v.TopicID] {
			e.Private++
			continue
		}
		if clean(v.Title) != "" && !v.Start.IsZero() {
			e.events = append(e.events, event{title: clean(v.Title), start: v.Start})
		}
	}
	return e.checked()
}

func readSongstead(raw []byte) (*Export, error) {
	var in struct {
		Format string `json:"format"`
		User   struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"user"`
		Details struct {
			Name string `json:"name"`
		} `json:"profile_details"`
		Recommendations list[struct {
			SenderID, RecipientID, GroupID, CreatedAt int64
			Title, Artist, Note                       string
		}] `json:"recommendations"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.Format != "songstead-account" {
		return nil, ErrUnknown
	}
	e, err := newExport("Songstead", in.User.Username, in.Details.Name)
	if err != nil {
		return nil, err
	}
	for _, r := range in.Recommendations {
		// The export also holds songs other people sent, some to this member
		// alone, and this member's own songs for one person or a few.
		if r.SenderID != in.User.ID || r.RecipientID != 0 || r.GroupID != 0 {
			e.Private++
			continue
		}
		if clean(r.Title) != "" {
			e.add(&item{kind: song, at: time.Unix(r.CreatedAt, 0), text: r.Note, title: r.Title, artist: r.Artist})
		}
	}
	return e.checked()
}

var spaces = regexp.MustCompile(`[ \t]+`)

// clean keeps text plain: no control characters or whole web addresses, tidy
// line breaks, and a bounded length.
func clean(text string) string {
	text = strings.ToValidUTF8(strings.ReplaceAll(text, "\r\n", "\n"), "")
	text = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' || r >= 0x7f && r < 0xa0 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, text)
	text = strings.TrimSpace(spaces.ReplaceAllString(text, " "))
	return cut(shortLinks(text), maxText)
}

// cut shortens text to at most n runes, saying so with an ellipsis.
func cut(text string, n int) string {
	if runes := []rune(text); len(runes) > n {
		return strings.TrimSpace(string(runes[:n-1])) + "…"
	}
	return text
}

// webLink also matches an address typed without https://, and secretCode the
// keys and share codes of every Comfyware app.
var (
	webLink    = regexp.MustCompile(`(?i)https?://\S+|(?:(?:[\p{L}\p{N}-]+\.)+[\p{L}\p{N}-]+|localhost)(?::\d+)?/\S+`)
	secretCode = regexp.MustCompile(`\b[a-z]{2,8}_[A-Za-z0-9-]{4,}_[A-Za-z0-9_-]{8,}`)
)

// shortLinks leaves only the site of each web address. A share link's address
// is its key, and nobody can press a link on paper.
func shortLinks(text string) string {
	text = webLink.ReplaceAllStringFunc(text, func(raw string) string {
		address := strings.TrimRight(raw, ".,;:!?)]}>'\"…")
		full := address
		if !strings.Contains(strings.ToLower(address), "://") {
			full = "https://" + address
		}
		u, err := url.Parse(full)
		if err != nil || u.Hostname() == "" {
			return "link"
		}
		return u.Hostname() + raw[len(address):]
	})
	return secretCode.ReplaceAllString(text, "[code]")
}
