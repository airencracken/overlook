// SPDX-License-Identifier: AGPL-3.0-or-later

package familybook

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func draft(t *testing.T) (*Draft, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := OpenDraft(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start("june-key", "Our year", 2026, "UTC"); err != nil {
		t.Fatal(err)
	}
	return d, dir
}

// vault is an Imvault export with one shared photo, one private one and one
// from another year.
func vault(t *testing.T, who, caption string) []byte {
	t.Helper()
	file := func(id, visibility, taken, text string) m {
		return m{"id": id, "kind": "image", "path": "files/" + id + "/a.jpg", "visibility": visibility, "created_at": "2026-01-01T00:00:00Z", "taken_at": taken, "description": text}
	}
	return zipped(t, "manifest.json", m{"account": m{"username": who},
		"files":  []m{file("a", "members", "2026-05-01T10:00:00", caption), file("b", "private", "2026-05-01T10:00:00", "SECRET private"), file("c", "members", "2020-05-01T10:00:00", "SECRET other year")},
		"albums": []m{{"title": "Picnic", "visibility": "members", "file_ids": []string{"a", "b", "c"}}}},
		map[string][]byte{"files/a/a.jpg": camera(t, 6), "files/b/a.jpg": []byte("SECRET bytes"), "files/c/a.jpg": []byte("SECRET bytes")})
}

func add(t *testing.T, d *Draft, by string, data []byte) Part {
	t.Helper()
	p, err := d.Add(t.Context(), by, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func view(t *testing.T, d *Draft, by string, edit bool) string {
	t.Helper()
	var out bytes.Buffer
	if err := d.Page(&out, by, Editing{On: edit, CSRF: "proof"}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func names(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	if err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			out = append(out, strings.TrimPrefix(path, dir))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, " ")
}

func TestADraftStoresOnlyWhatTheBookUses(t *testing.T) {
	t.Parallel()
	d, dir := draft(t)
	p := add(t, d, "eli-key", vault(t, "eli", "Cake"))
	if p.Photos != 1 || p.Private != 1 {
		t.Errorf("%+v", p)
	}
	for name := range strings.FieldsSeq(names(t, dir)) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("SECRET")) {
			t.Errorf("%s holds something private", name)
		}
		if strings.HasSuffix(name, ".part") {
			z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
			if err != nil || len(z.File) != 2 {
				t.Fatalf("%v, %d files", err, len(z.File))
			}
			for _, f := range z.File {
				data, err := entry(f, 1<<20)
				if err != nil || bytes.Contains(data, []byte("SECRET")) {
					t.Errorf("%s: %v or private", f.Name, err)
				}
			}
		}
	}
	again, err := OpenDraft(dir)
	if err != nil {
		t.Fatal(err)
	}
	if before, after := view(t, d, "eli-key", true), view(t, again, "eli-key", true); before != after || !strings.Contains(after, "<h2>Picnic</h2>") || !strings.Contains(after, "Cake") {
		t.Error("the book changed when Overlook restarted")
	}
}

func TestDraftPermissions(t *testing.T) {
	t.Parallel()
	d, dir := draft(t)
	eli, nora := add(t, d, "eli-key", vault(t, "eli", "One")), add(t, d, "nora-key", vault(t, "nora", "Two"))
	mine, theirs := eli.ID+"-0", nora.ID+"-0"
	if page := view(t, d, "eli-key", true); !strings.Contains(page, `value="`+mine+`"`) || strings.Contains(page, `value="`+theirs+`"`) {
		t.Error("the buttons do not match what eli may leave out")
	}
	if strings.Contains(view(t, d, "june-key", false), "<form") {
		t.Error("reading shows buttons")
	}
	for name, err := range map[string]error{
		"leave out": d.LeaveOut("eli-key", theirs, true), "remove": d.Remove("eli-key", nora.ID), "discard": d.Discard("eli-key"),
		"nobody": d.LeaveOut("", mine, true),
	} {
		if !errors.Is(err, ErrNotYours) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := d.Add(t.Context(), "eli-key", bytes.NewReader(vault(t, "nora", "Replaced"))); !errors.Is(err, ErrTaken) {
		t.Errorf("one member replaced another's part: %v", err)
	}
	for _, ref := range []string{"", "x", mine + "0", eli.ID, eli.ID + "--1", eli.ID + "-+0", eli.ID + "-9", "../" + mine} {
		if err := d.LeaveOut("june-key", ref, true); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%q: %v", ref, err)
		}
		if _, err := d.Photo(t.Context(), ref); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("photo %q: %v", ref, err)
		}
	}
	if _, err := d.Photo(t.Context(), mine); err != nil {
		t.Fatal(err)
	}
	if err := d.LeaveOut("eli-key", mine, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Photo(t.Context(), mine); !errors.Is(err, fs.ErrNotExist) || strings.Contains(names(t, dir), mine+".jpg") {
		t.Errorf("a photo left out can still be opened: %v", err)
	}
	if page := view(t, d, "eli-key", false); strings.Contains(page, "One") || !strings.Contains(page, "Two") {
		t.Error("what was left out is still there, or more than that is gone")
	}
	if err := d.LeaveOut("june-key", mine, false); err != nil {
		t.Fatal("the person who started the book could not put it back")
	}
	if _, err := d.Photo(t.Context(), mine); err != nil {
		t.Errorf("a photo put back does not open: %v", err)
	}
	if _, err := d.Photo(t.Context(), theirs); err != nil {
		t.Fatal(err)
	}
	if err := d.Keep(func(by string) bool { return by != "nora-key" }); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); strings.Contains(got, nora.ID) || strings.Contains(view(t, d, "june-key", false), "Two") {
		t.Errorf("a deleted account's things remain: %s", got)
	}
	if err := d.Discard("june-key"); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); got != "" {
		t.Errorf("a deleted book left %s", got)
	}
}

func TestANewerExportReplacesTheOlder(t *testing.T) {
	t.Parallel()
	d, dir := draft(t)
	old := add(t, d, "eli-key", vault(t, "eli", "Older"))
	if err := d.LeaveOut("eli-key", old.ID+"-0", true); err != nil {
		t.Fatal(err)
	}
	add(t, d, "eli-key", vault(t, "eli", "Newer"))
	s, err := d.State()
	if err != nil || len(s.Parts) != 1 || len(s.Without) != 0 || strings.Contains(names(t, dir), old.ID) {
		t.Errorf("%v %+v %s", err, s, names(t, dir))
	}
	if !strings.Contains(view(t, d, "eli-key", false), "Newer") {
		t.Error("the newer export is missing")
	}
}

type broken struct{ io.Reader }

func (b broken) Read(p []byte) (int, error) {
	if n, err := b.Reader.Read(p); err == nil {
		return n, nil
	}
	return 0, io.ErrUnexpectedEOF
}

func TestAFailedUploadChangesNothing(t *testing.T) {
	t.Parallel()
	d, dir := draft(t)
	add(t, d, "eli-key", vault(t, "eli", "Kept"))
	before, files := view(t, d, "eli-key", true), names(t, dir)
	whole := vault(t, "eli", "Newer")
	for name, in := range map[string]io.Reader{
		"cut off": broken{bytes.NewReader(whole[:len(whole)/2])}, "half a file": bytes.NewReader(whole[:len(whole)/2]), "junk": strings.NewReader("junk"), "empty": strings.NewReader(""),
		"nothing from the year": strings.NewReader(`{"format":"songstead-account","user":{"id":1,"username":"eli"}}`),
	} {
		if _, err := d.Add(t.Context(), "eli-key", in); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if view(t, d, "eli-key", true) != before || names(t, dir) != files {
			t.Fatalf("%s: the book changed: %s", name, names(t, dir))
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "upload-old"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenDraft(dir); err != nil || strings.Contains(names(t, dir), "upload-") {
		t.Errorf("an interrupted upload stayed on disk: %v", err)
	}
}

func TestManyPeopleAtOnce(t *testing.T) {
	t.Parallel()
	d, _ := draft(t)
	people := []string{"ann", "ben", "cat", "dan", "eve", "fay"}
	var wait sync.WaitGroup
	for _, who := range people {
		wait.Go(func() {
			p, err := d.Add(t.Context(), who, bytes.NewReader(vault(t, who, "From "+who)))
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := d.Photo(t.Context(), p.ID+"-0"); err != nil {
				t.Error(err)
			}
			if err := d.LeaveOut(who, p.ID+"-0", who < "dan"); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	page := view(t, d, "june-key", false)
	for _, who := range people {
		if strings.Contains(page, "From "+who) != (who >= "dan") {
			t.Errorf("%s's choice was lost", who)
		}
	}
}

func TestTheDownloadStandsAlone(t *testing.T) {
	t.Parallel()
	d, _ := draft(t)
	add(t, d, "eli-key", vault(t, "eli", "Cake"))
	var out bytes.Buffer
	if err := d.Download(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range z.File {
		if files[strings.TrimPrefix(f.Name, "2026 family book/")], err = entry(f, 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	page := string(files["index.html"])
	for _, src := range regexp.MustCompile(`(?:src|href)="([^"]+)"`).FindAllStringSubmatch(page, -1) {
		if !strings.HasPrefix(src[1], "#") && files[src[1]] == nil {
			t.Errorf("the page needs %q, which is not in the folder", src[1])
		}
	}
	if strings.Contains(page, "<form") || strings.Contains(page, `class="bar"`) || strings.Contains(page, "eli-key") || len(files) != 3 {
		t.Errorf("the folder holds parts of Overlook, or %d files", len(files))
	}
}

func TestAStalledUploadHoldsUpNobodyElse(t *testing.T) {
	t.Parallel()
	d, _ := draft(t)
	in, out := io.Pipe()
	done := make(chan error)
	go func() { _, err := d.Add(t.Context(), "slow", in); done <- err }()
	if _, err := out.Write([]byte("{")); err != nil {
		t.Fatal(err)
	}
	add(t, d, "eli-key", vault(t, "eli", "Cake"))
	if _, err := d.Add(t.Context(), "slow", bytes.NewReader(vault(t, "slow", "x"))); !errors.Is(err, ErrBusy) {
		t.Errorf("a second upload at once: %v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Error("half an export was accepted")
	}
	add(t, d, "slow", vault(t, "slow", "x"))
}

func TestExportsThatGrowAreRefused(t *testing.T) {
	t.Parallel()
	many := make([]m, 2000)
	for n := range many {
		many[n] = m{"id": "x", "kind": "image", "path": "one.jpg", "visibility": "members", "taken_at": "2026-05-01T10:00:00"}
	}
	var crowded bytes.Buffer
	z := zip.NewWriter(&crowded)
	for n := range 250_000 {
		if _, err := z.CreateHeader(&zip.FileHeader{Name: strings.Repeat("n", 100) + strconv.Itoa(n)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"one photo many times": zipped(t, "manifest.json", m{"account": m{"username": "eli"}, "files": many}, map[string][]byte{"one.jpg": camera(t, 1)}),
		"a crowded archive":    crowded.Bytes(),
		"a crowded list":       []byte(`{"format":"songstead-account","user":{"id":1,"username":"eli"},"recommendations":[` + strings.Repeat("null,", maxItems) + `null]}`),
	} {
		if _, err := Read(bytes.NewReader(data), int64(len(data)), time.UTC); err == nil || name == "a crowded archive" && !errors.Is(err, errTooMany) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Two names for the same bytes, as a crafted archive can have.
	d, _ := draft(t)
	var out bytes.Buffer
	z = zip.NewWriter(&out)
	w, err := z.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"account":{"username":"eli"},"files":[
		{"id":"a","kind":"image","path":"a.jpg","visibility":"members","taken_at":"2026-05-01T10:00:00"},
		{"id":"b","kind":"image","path":"b.jpg","visibility":"members","taken_at":"2026-05-01T10:00:00"}]}`)
	if _, err := w.Write(manifest); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.jpg", "b.jpg"} {
		w, err := z.CreateRaw(&zip.FileHeader{Name: name, CompressedSize64: 4000, UncompressedSize64: 4000})
		if err != nil {
			t.Fatal(err)
		}
		if name == "a.jpg" {
			if _, err := w.Write(bytes.Repeat([]byte("x"), 4000)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Add(t.Context(), "eli-key", bytes.NewReader(out.Bytes())); err == nil {
		t.Error("an archive that grows when unpacked was kept")
	}
}

func TestCrowdedCountsEveryListTogether(t *testing.T) {
	t.Parallel()
	nested := `{"posts":[` + strings.Repeat(`{"photos":[`+strings.Repeat("{},", 999)+`{}]},`, maxListed/1000+2) + `{}]}`
	for name, c := range map[string]struct {
		raw  string
		want bool
	}{
		"many small lists": {nested, true}, "deep": {strings.Repeat("[", 60), true},
		"commas in text": {`["` + strings.Repeat(`,\"[`, maxListed+1) + `"]`, false}, "ends in a slash": {`["\`, false},
		"one field repeated": {"{" + strings.Repeat(`"photos":[{}],`, maxListed+1) + `"a":1}`, true},
		"closed too often":   {"]]}}", false}, "one list": {"[" + strings.Repeat("1,", maxListed-1) + "1]", false}, "one more": {"[" + strings.Repeat("1,", maxListed) + "1]", true},
	} {
		if got := crowded([]byte(c.raw)); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	for file, raw := range map[string]string{"account.json": nested, "manifest.json": nested} {
		var out bytes.Buffer
		z := zip.NewWriter(&out)
		w, err := z.Create(file)
		if err == nil {
			_, err = io.WriteString(w, raw)
		}
		if err = errors.Join(err, z.Close()); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(bytes.NewReader(out.Bytes()), int64(out.Len()), time.UTC); !errors.Is(err, errTooMany) {
			t.Errorf("%s: %v", file, err)
		}
	}
	var twice list[int]
	for range 2 {
		if err := twice.UnmarshalJSON([]byte("[1,2]")); err != nil || len(twice) != 2 {
			t.Errorf("a repeated list added up: %v %v", twice, err)
		}
	}
	if _, err := Read(strings.NewReader(nested), int64(len(nested)), time.UTC); !errors.Is(err, errTooMany) {
		t.Errorf("plain JSON: %v", err)
	}
}
