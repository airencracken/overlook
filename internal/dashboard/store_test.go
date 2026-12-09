// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func openTestSettings(t *testing.T, directory string) *Settings {
	t.Helper()
	settings, err := OpenSettings(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = settings.Close() })
	return settings
}

func openTestDashboard(t *testing.T, directory string, links []Link) (*Store, error) {
	t.Helper()
	return openTestSettings(t, directory).Owner(t.Context(), links)
}

func TestPersistenceAndAtomicity(t *testing.T) {
	directory := t.TempDir()
	settings := openTestSettings(t, directory)
	store, err := settings.Owner(t.Context(), []Link{{Label: "Tidings", URL: "http://localhost:8080"}})
	if err != nil {
		t.Fatal(err)
	}
	other := openTestSettings(t, directory)
	parallel, err := other.Owner(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	first, second := store.Snapshot(), parallel.Snapshot()
	first.Theme = "light"
	second.Theme = "dark"
	outcomes := make(chan error, 2)
	for i, candidate := range []Dashboard{first, second} {
		go func() {
			_, err := []*Store{store, parallel}[i].Save(candidate)
			outcomes <- err
		}()
	}
	var successes, conflicts int
	for range 2 {
		switch err := <-outcomes; {
		case err == nil:
			successes++
		case errors.Is(err, errConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("got %d saves and %d conflicts", successes, conflicts)
	}
	persisted, err := openTestDashboard(t, directory, nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := store.Snapshot()
	if snapshot.Revision != 2 || !reflect.DeepEqual(snapshot, persisted.Snapshot()) || snapshot.Pages[0].Widgets[0].Links[0].Label != "Tidings" {
		t.Fatalf("unexpected saved dashboard %#v", snapshot)
	}
	info, err := os.Stat(filepath.Join(directory, settingsFile))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected private file info %v, error %v", info, err)
	}
	if _, err := settings.db.Exec("CREATE TRIGGER reject_write BEFORE UPDATE ON dashboard_documents BEGIN SELECT RAISE(ABORT,'fixture write failure'); END"); err != nil {
		t.Fatal(err)
	}
	change := store.Snapshot()
	change.Pages[0].Name = "A rejected change"
	if _, err := store.Save(change); err == nil {
		t.Fatal("database failure did not reach the caller")
	}
	if !reflect.DeepEqual(snapshot, store.Snapshot()) {
		t.Fatal("a failed write changed the live dashboard")
	}
	persisted, err = openTestDashboard(t, directory, nil)
	if err != nil || !reflect.DeepEqual(snapshot, persisted.Snapshot()) {
		t.Fatalf("a failed write changed the saved dashboard: %v", err)
	}
	if _, err := os.Stat(filepath.Join(directory, "dashboard.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("new dashboards should persist in SQLite, got %v", err)
	}
}

func TestValidation(t *testing.T) {
	updates := map[string]func(*Dashboard){
		"schema":                        func(d *Dashboard) { d.Schema++ },
		"revision":                      func(d *Dashboard) { d.Revision = 0 },
		"empty pages":                   func(d *Dashboard) { d.Pages = nil },
		"oversize name":                 func(d *Dashboard) { d.Pages[0].Name = strings.Repeat("z", 49) },
		"duplicate ID":                  func(d *Dashboard) { d.Pages[0].Widgets[0].ID = d.Pages[0].ID },
		"layout":                        func(d *Dashboard) { d.Pages[0].Columns = 5 },
		"theme":                         func(d *Dashboard) { d.Theme = "glitter" },
		"unsafe link":                   func(d *Dashboard) { d.Pages[0].Widgets[0].Links = []Link{{"Unsafe", "javascript:void(0)"}} },
		"control character":             func(d *Dashboard) { d.Pages[0].Widgets[1].Text = "\x00" },
		"invalid timezone":              func(d *Dashboard) { d.Pages[0].Widgets[2].TimeZone = "../../etc/passwd" },
		"unfinished task":               func(d *Dashboard) { d.Pages[0].Widgets[3].Tasks = []Task{{" ", false}} },
		"bad widget kind":               func(d *Dashboard) { d.Pages[0].Widgets[0].Kind = "script" },
		"custom search in path":         func(d *Dashboard) { d.Search, d.SearchURL = "custom", "https://example.net/{query}" },
		"custom search over HTTP":       func(d *Dashboard) { d.Search, d.SearchURL = "custom", "http://example.net/?q={query}" },
		"custom search with two tokens": func(d *Dashboard) { d.Search, d.SearchURL = "custom", "https://example.net/?q={query}&r={query}" },
	}
	for name, update := range updates {
		t.Run(name, func(t *testing.T) {
			d := initial(nil)
			update(&d)
			if err := validate(d); err == nil {
				t.Fatal("invalid dashboard was accepted")
			}
		})
	}
	d := initial(nil)
	d.Search, d.SearchURL = "custom", "https://example.net/?q={query}"
	d.Pages[0].Widgets[2].TimeZone = "Asia/Tokyo"
	if err := validate(d); err != nil {
		t.Fatal(err)
	}
	valid, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"extra field":    append([]byte(`{"_extra":true,`), valid[1:]...),
		"extra document": append(bytes.Clone(valid), []byte(` {}`)...),
		"oversize input": bytes.Repeat([]byte{' '}, maxStateBytes+1),
		"invalid UTF-8":  append(bytes.Clone(valid), 0xff),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decode(bytes.NewReader(content)); err == nil {
				t.Fatal("malformed input was accepted")
			}
		})
	}
}

func FuzzDecode(f *testing.F) {
	sample, err := json.Marshal(initial(nil))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(sample)
	f.Add([]byte(`{"schema":-1}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		d, err := decode(bytes.NewReader(raw))
		if err != nil {
			return
		}
		encoded, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if len(encoded) <= maxStateBytes {
			decoded, err := decode(bytes.NewReader(encoded))
			if err != nil || !reflect.DeepEqual(d, decoded) {
				t.Fatalf("valid state failed to round trip: %v", err)
			}
		}
	})
}
