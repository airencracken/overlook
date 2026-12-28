// SPDX-License-Identifier: AGPL-3.0-or-later

package familybook

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type m = map[string]any

// gps stands for the location a phone writes into a photo.
const gps = "GPS 47.6062,-122.3321"

// camera is a JPEG with an EXIF orientation and a location beside it. Its left
// half is red, so a test can tell which way up it is.
func camera(t testing.TB, orientation byte) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 60, 40))
	for y := range 40 {
		for x := range 60 {
			c := color.RGBA{0, 0, 200, 255}
			if x < 30 {
				c = color.RGBA{200, 0, 0, 255}
			}
			picture.SetRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, picture, nil); err != nil {
		t.Fatal(err)
	}
	exif := append([]byte("Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00"), orientation, 0, 0, 0, 0, 0, 0, 0)
	exif = append(exif, gps...)
	head := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, byte(len(exif) + 2)}, exif...)
	return append(head, out.Bytes()[2:]...)
}

func zipped(t testing.TB, name string, manifest any, files map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	put := func(name string, data []byte) {
		w, err := z.Create(name)
		if err == nil {
			_, err = w.Write(data)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	put(name, raw)
	for path, data := range files {
		put(path, data)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func read(t testing.TB, data []byte) *Export {
	t.Helper()
	e, err := Read(bytes.NewReader(data), int64(len(data)), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func imvaultExport(t testing.TB, who string, files []m, albums []m) *Export {
	t.Helper()
	data := map[string][]byte{}
	for _, f := range files {
		f["path"] = fmt.Sprintf("files/%s/IMG.jpg", f["id"])
		if f["kind"] == nil {
			f["kind"] = "image"
		}
		data[f["path"].(string)] = camera(t, 1)
	}
	return read(t, zipped(t, "manifest.json", m{"account": m{"username": who, "profile": m{"name": strings.ToUpper(who[:1]) + who[1:]}}, "files": files, "albums": albums}, data))
}

func shot(id, taken string, more m) m {
	f := m{"id": id, "visibility": "members", "created_at": "2026-12-01T00:00:00Z", "taken_at": taken}
	for k, v := range more {
		f[k] = v
	}
	return f
}

func folkweaveExport(t testing.TB, who string, posts ...m) *Export {
	t.Helper()
	for _, p := range posts {
		p["author"] = m{"id": 7, "username": who}
	}
	return read(t, zipped(t, "account.json", m{"version": 1, "user": m{"id": 7, "username": who, "name": who}, "posts": posts}, nil))
}

func write(t testing.TB, exports []*Export, o Options) (string, string, Result) {
	t.Helper()
	if o.Title == "" {
		o.Title = "Our year"
	}
	if o.Year == 0 {
		o.Year = 2026
	}
	if o.Zone == nil {
		o.Zone = time.UTC
	}
	dir := filepath.Join(t.TempDir(), "book")
	result, err := Write(t.Context(), dir, exports, o)
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	return dir, string(page), result
}

func TestAnOccasionGathersWhatPeopleMadeOfIt(t *testing.T) {
	t.Parallel()
	exports := []*Export{
		folkweaveExport(t, "june",
			m{"body": "Mum is seventy on the nineteenth. Keep it quiet.", "created_at": "2026-08-30T10:00:00Z", "event": m{"title": "Mum turns seventy", "starts_at": "2026-09-19T17:00:00Z"}},
			m{"body": "Sat outside with tea.", "created_at": "2026-03-28T16:00:00Z"}),
		folkweaveExport(t, "nora", m{"body": "She knew.", "created_at": "2026-09-19T23:10:00Z"}),
		imvaultExport(t, "june", []m{shot("a", "2026-09-19T17:30:00", m{"description": "The big picture"}), shot("b", "2026-09-19T18:30:00", m{"description": "In the garden"}), shot("c", "2026-09-19T07:00:00", m{"description": "Tables first"})}, []m{{"title": "Party", "visibility": "members", "file_ids": []string{"a", "b", "c"}}}),
		read(t, zipped(t, "manifest.json", m{"format": "witmoot-account-export", "account": m{"username": "nora"}, "topics": []m{{"id": 1, "audience": "members"}},
			"posts": []m{{"topic_id": 1, "topic_title": "Who brings what for the nineteenth?", "body": "Cake is mine.", "author": "nora", "created_at": "2026-09-06T08:00:00Z"}}}, nil)),
		read(t, []byte(`{"format":"songstead-account","user":{"id":3,"username":"nora"},"recommendations":[{"SenderID":3,"Title":"Moon River","Artist":"Audrey Hepburn","Note":"She asked twice.","CreatedAt":1789853000}]}`)),
	}
	_, page, _ := write(t, exports, Options{})
	at := strings.Index(page, `<h2>Mum turns seventy</h2>`)
	if at < 0 || strings.Contains(page, "<h2>Party</h2>") {
		t.Fatal("the event did not name the occasion")
	}
	end := at + strings.Index(page[at:], "<h2>The songs</h2>")
	order := 0
	for _, want := range []string{"Told by June and nora", `<p class="note">The big picture`, "Keep it quiet", "Cake is mine", "In the garden", "Moon River", "She knew"} {
		n := strings.Index(page[at:end], want)
		if n < order {
			t.Errorf("%q is missing or out of order (%d after %d)", want, n, order)
		}
		order = max(order, n)
	}
	if tea := strings.Index(page, "Sat outside"); tea < 0 || tea > at {
		t.Error("an ordinary day lost its place in the year")
	}
}

func TestOnlyWhatTheOwnerMadeAndSharedIsRead(t *testing.T) {
	t.Parallel()
	im := imvaultExport(t, "eli", []m{
		shot("ok", "2026-05-01T10:00:00", m{"description": "yes public", "visibility": "public"}),
		shot("p", "2026-05-01T10:01:00", m{"description": "SECRET private", "visibility": "private"}),
		shot("u", "2026-05-01T10:02:00", m{"description": "SECRET unlisted", "visibility": "unlisted"}),
		shot("n", "2026-05-01T10:03:00", m{"description": "SECRET unknown level", "visibility": "new-level"}),
		shot("t", "2026-05-01T10:04:00", m{"description": "SECRET trashed", "trashed_at": "2026-06-01T00:00:00Z"}),
	}, []m{{"title": "SECRET album", "visibility": "private", "file_ids": []string{"ok"}}})
	wm := read(t, zipped(t, "manifest.json", m{"format": "witmoot-account-export", "account": m{"username": "eli"},
		"topics": []m{{"id": 1, "audience": "members"}, {"id": 2, "audience": "owners"}, {"id": 3, "audience": "members"}, {"id": 4, "audience": "members"}},
		"events": []m{{"topic_id": 4, "topic_title": "SECRET event of somebody else", "starts_at": "2026-05-01T08:00:00Z"}, {"topic_id": 3, "topic_title": "yes hosted", "starts_at": "2026-05-01T12:00:00Z"}},
		"drafts": []m{{"body": "SECRET draft"}},
		"posts": []m{
			{"topic_id": 3, "topic_title": "yes hosted", "body": "come along", "number": 1, "author": "eli", "created_at": "2026-05-01T09:30:00Z"},
			{"topic_id": 4, "topic_title": "Answered", "body": "count me in", "number": 2, "author": "eli", "created_at": "2026-05-01T12:10:00Z"},
			{"topic_id": 1, "topic_title": "Open", "body": "yes forum", "author": "Eli", "created_at": "2026-05-01T12:00:00Z"},
			{"topic_id": 1, "topic_title": "Open", "body": "SECRET of somebody else", "author": "sam", "created_at": "2026-05-01T12:00:00Z"},
			{"topic_id": 1, "topic_title": "Open", "body": "SECRET removed", "removed": true, "author": "eli", "created_at": "2026-05-01T12:00:00Z"},
			{"topic_id": 2, "topic_title": "Owners", "body": "SECRET owners", "author": "eli", "created_at": "2026-05-01T12:00:00Z"},
			{"topic_id": 9, "topic_title": "Gone", "body": "SECRET unknown topic", "author": "eli", "created_at": "2026-05-01T12:00:00Z"},
		}}, nil))
	song := func(title string, more string) string {
		return `{"SenderID":3,"Title":"` + title + `","CreatedAt":1777636800` + more + `}`
	}
	ss := read(t, []byte(`{"format":"songstead-account","user":{"id":3,"username":"eli"},"recommendations":[`+strings.Join([]string{
		song("yes song", `,"PersonalNote":"SECRET note"`), song("SECRET to one", `,"RecipientID":4`), song("SECRET to a group", `,"GroupID":2`),
		`{"SenderID":4,"RecipientID":3,"Title":"SECRET sent to me","CreatedAt":1777636800}`,
		`{"SenderID":4,"Title":"SECRET somebody else shared","CreatedAt":1777636800}`}, ",")+`]}`))
	if im.Private != 4 || wm.Private != 5 || ss.Private != 4 {
		t.Errorf("left out %d, %d and %d", im.Private, wm.Private, ss.Private)
	}
	// Checked here because an event on the same day would hide its title in the book.
	if len(im.albums) != 0 {
		t.Errorf("a private album was read: %q", im.albums[0].title)
	}
	_, page, _ := write(t, []*Export{im, wm, ss}, Options{})
	if strings.Contains(page, "SECRET") {
		t.Errorf("something private is in the book: %s", page[strings.Index(page, "SECRET"):][:60])
	}
	for _, want := range []string{"yes public", "yes forum", "yes song", "<h2>yes hosted</h2>"} {
		if !strings.Contains(page, want) {
			t.Errorf("%q is missing", want)
		}
	}
}

func TestPhotosLoseTheirLocationAndStandUpright(t *testing.T) {
	t.Parallel()
	red := func(img image.Image, x, y int) bool { r, _, b, _ := img.At(x, y).RGBA(); return r > b }
	// Where the red side of the stored picture belongs for each orientation.
	for o, side := range map[byte]string{1: "left", 2: "right", 3: "right", 4: "left", 5: "top", 6: "top", 7: "bottom", 8: "bottom", 9: "left", 0: "left"} {
		data, size, err := prepare(camera(t, o), 0)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("GPS")) || bytes.Contains(data, []byte("Exif")) {
			t.Fatal("the location survived")
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		w, h := size.X, size.Y
		if tall := side == "top" || side == "bottom"; tall != (h > w) {
			t.Errorf("orientation %d is %dx%d", o, w, h)
		}
		points := map[string][2]int{"left": {3, h / 2}, "right": {w - 4, h / 2}, "top": {w / 2, 3}, "bottom": {w / 2, h - 4}}
		for name, p := range points {
			if name == side && !red(img, p[0], p[1]) || opposite[side] == name && red(img, p[0], p[1]) {
				t.Errorf("orientation %d: red is not at the %s", o, side)
			}
		}
	}
	if _, size, err := prepare(camera(t, 1), 90); err != nil || size != image.Pt(40, 60) {
		t.Errorf("the owner's own turn was lost: %v %v", size, err)
	}
	for _, bad := range [][]byte{nil, []byte("GIF89a"), []byte("\xff\xd8\xff\xe1\x00"), camera(t, 1)[:90]} {
		if _, _, err := prepare(bad, 0); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

var opposite = map[string]string{"left": "right", "right": "left", "top": "bottom", "bottom": "top"}

func TestHostileTextStaysText(t *testing.T) {
	t.Parallel()
	nasty := "<script>alert(1)</script> \u202e\x00\"'><img src=https://evil.example/x onerror=1>"
	dir, page, _ := write(t, []*Export{
		folkweaveExport(t, "june", m{"body": nasty + " https://nas.local/s/shr_KEY", "created_at": "2026-05-01T10:00:00Z", "event": m{"title": nasty, "starts_at": "2026-05-01T12:00:00Z"}}),
		imvaultExport(t, "june", []m{shot("../../../x", "2026-05-01T12:00:00", m{"description": nasty})}, nil),
	}, Options{Title: nasty})
	for _, bad := range []string{"<script", "<img src=https", "shr_KEY", "\u202e", "\x00", "evil.example/x"} {
		if strings.Contains(page, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
	var names []string
	if err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, strings.TrimPrefix(path, dir))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"/book.css", "/index.html", "/photos/0001.jpg"}) {
		t.Errorf("files %v", names)
	}
}

func TestAlbumsOfOneTripBecomeOneAndLongOnesNone(t *testing.T) {
	t.Parallel()
	first := imvaultExport(t, "eli", []m{shot("a", "2026-07-11T09:00:00", nil), shot("b", "2026-07-12T09:00:00", nil)}, []m{{"title": "The coast", "visibility": "members", "file_ids": []string{"a", "b"}}})
	second := imvaultExport(t, "june", []m{shot("a", "2026-07-14T20:00:00", nil), shot("g", "2026-02-01T09:00:00", nil), shot("h", "2026-10-01T09:00:00", nil)},
		[]m{{"title": "the coast", "visibility": "members", "file_ids": []string{"a"}}, {"title": "Garden", "visibility": "members", "file_ids": []string{"g", "h"}}})
	_, page, _ := write(t, []*Export{first, second}, Options{})
	if n := strings.Count(strings.ToLower(page), "<h2>the coast</h2>"); n != 1 {
		t.Errorf("one trip became %d", n)
	}
	if strings.Contains(page, "<h2>Garden</h2>") || !strings.Contains(page, "July 11–14") {
		t.Error("a year-long album became an occasion, or the trip lost its dates")
	}
}

func TestABigLibraryStaysReadable(t *testing.T) {
	t.Parallel()
	var files []m
	var ids []string
	at := time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)
	for i := range 300 {
		id := fmt.Sprintf("f%03d", i)
		more := m{}
		if i == 151 {
			more["description"] = "The one with a caption"
		}
		files, ids = append(files, shot(id, at.Add(time.Duration(i)*time.Minute).Format("2006-01-02T15:04:05"), more)), append(ids, id)
	}
	_, page, result := write(t, []*Export{imvaultExport(t, "eli", files, []m{{"title": "Wedding", "visibility": "members", "file_ids": ids}})}, Options{})
	if result.Photos > photosPerTitled+1 || result.Omitted != 300-photosPerTitled || !strings.Contains(page, "The one with a caption") {
		t.Errorf("%+v", result)
	}
}

func TestDatesFollowTheChosenZone(t *testing.T) {
	t.Parallel()
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	late := folkweaveExport(t, "june", m{"body": "Fireworks", "created_at": "2027-01-01T07:30:00Z"})
	_, page, _ := write(t, []*Export{late}, Options{Zone: zone})
	if !strings.Contains(page, "December 31") {
		t.Error("New Year's Eve fell in the wrong year")
	}
	if _, err := Write(t.Context(), filepath.Join(t.TempDir(), "b"), []*Export{late}, Options{Title: "x", Year: 2026, Zone: time.UTC}); err == nil {
		t.Error("an empty year made a book")
	}
}

func TestABookAppearsWholeOrNotAtAll(t *testing.T) {
	t.Parallel()
	exports := []*Export{imvaultExport(t, "eli", []m{shot("a", "2026-07-11T09:00:00", nil)}, nil)}
	parent := t.TempDir()
	dir := filepath.Join(parent, "book")
	o := Options{Title: "x", Year: 2026, Zone: time.UTC}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := Write(stopped, dir, exports, o); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(parent); err != nil || len(left) != 0 {
		t.Fatalf("an unfinished book was left behind: %v %v", left, err)
	}
	if err := os.WriteFile(dir, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(t.Context(), dir, exports, o); err == nil {
		t.Fatal("something already there was replaced")
	}
	if raw, err := os.ReadFile(dir); err != nil || string(raw) != "mine" {
		t.Fatal("the existing file changed")
	}
	if _, err := Write(t.Context(), filepath.Join(parent, "two"), append(exports, exports[0]), o); err == nil {
		t.Error("one export counted twice")
	}
}

func TestReadRefusesWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	for name, data := range map[string][]byte{
		"empty": nil, "text": []byte("hello"), "other json": []byte(`{"format":"tidings"}`), "no manifest": zipped(t, "x.json", m{}, nil),
		"other manifest": zipped(t, "manifest.json", m{"format": "x"}, nil), "nobody": zipped(t, "account.json", m{"user": m{"username": " "}}, nil),
		"whole forum": zipped(t, "manifest.json", m{"format": "witmoot-community-export"}, nil),
		"wrong types": zipped(t, "manifest.json", m{"files": []any{1}, "account": m{"username": "x"}}, nil),
	} {
		if e, err := Read(bytes.NewReader(data), int64(len(data)), time.UTC); err == nil {
			t.Errorf("%s: read as %+v", name, e)
		}
	}
}

func FuzzWrapAndClean(f *testing.F) {
	f.Add("one two  three\r\n\x00four", 5)
	f.Fuzz(func(t *testing.T, text string, width int) {
		width = 2 + max(width, -width)%80
		text = clean(text)
		lines := wrap(text, width)
		if strings.Join(lines, "") != text {
			t.Fatalf("wrapping changed the text: %q", lines)
		}
		for _, line := range lines {
			if len([]rune(line)) > width+1 {
				t.Fatalf("a line of %d in %d: %q", len([]rune(line)), width, line)
			}
		}
	})
}

func TestAddressesAndCodesAreShortened(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"See https://nas.local:8080/s/abc?x=1.":             "See nas.local.",
		"see photos.example/s/shr_abcd1234_secretsecret":    "see photos.example",
		"HTTPS://Photos.example/share/KEY, thanks":          "Photos.example, thanks",
		"192.168.1.20:8082/a/KEY and localhost:80/KEY":      "192.168.1.20 and localhost",
		"use shr_abcd1234_secretsecretsecret today":         "use [code] today",
		"and/or 1/2 at 3.30 with mr.smith, etc. snake_case": "and/or 1/2 at 3.30 with mr.smith, etc. snake_case",
		"http://[bad": "link",
	} {
		if got := clean(in); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}
