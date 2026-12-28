// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTestSharedPage(t *testing.T, settings *Settings) *SharedPage {
	t.Helper()
	page, err := settings.SharedPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	page.now = func() time.Time { return time.Date(2026, 12, 9, 14, 3, 27, 0, time.UTC) }
	return page
}

func enableShared(t *testing.T, page *SharedPage) sharedDocument {
	t.Helper()
	d, err := page.Configure(t.Context(), true, sharedPageName)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func sharedNote(id, text string) Widget {
	return Widget{ID: id, Kind: "notes", Title: "Note " + id, Text: text}
}

func TestSharedPageStartsOffAndKeepsDataWhenTurnedOff(t *testing.T) {
	dir := t.TempDir()
	page := openTestSharedPage(t, openTestSettings(t, dir))
	d := page.Snapshot()
	if d.Enabled || d.Page.Name != sharedPageName || d.Page.ID != sharedPageID || d.Revision != 1 || d.Layout != 1 || len(d.Page.Widgets) != 0 {
		t.Fatalf("unexpected initial shared page %#v", d)
	}
	if _, err := page.AddWidget(t.Context(), "owner", sharedNote("milk", "Milk")); !errors.Is(err, errSharedOff) {
		t.Fatalf("a turned-off page accepted a widget: %v", err)
	}
	enableShared(t, page)
	if _, err := page.AddWidget(t.Context(), "owner", sharedNote("milk", "Milk")); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Configure(t.Context(), false, "Fridge door"); err != nil {
		t.Fatal(err)
	}
	reopened := openTestSharedPage(t, openTestSettings(t, dir)).Snapshot()
	if reopened.Enabled || reopened.Page.Name != "Fridge door" || len(reopened.Page.Widgets) != 1 || reopened.Page.Widgets[0].Text != "Milk" {
		t.Fatalf("turning the page off lost its data: %#v", reopened)
	}
	for _, change := range []func() error{
		func() error {
			_, err := page.UpdateWidget(t.Context(), "owner", "milk", 1, sharedNote("milk", "Eggs"))
			return err
		},
		func() error { _, err := page.RemoveWidget(t.Context(), "milk", 1); return err },
		func() error {
			_, err := page.UpdateLayout(t.Context(), sharedLayout{Layout: reopened.Layout, Columns: 2, Order: []string{"milk"}})
			return err
		},
	} {
		if err := change(); !errors.Is(err, errSharedOff) {
			t.Fatalf("a turned-off page accepted an edit: %v", err)
		}
	}
}

func TestSharedPageWidgetVersionsDetectConflicts(t *testing.T) {
	page := openTestSharedPage(t, openTestSettings(t, t.TempDir()))
	enableShared(t, page)
	for _, id := range []string{"shopping", "plans"} {
		if _, err := page.AddWidget(t.Context(), "owner", sharedNote(id, "")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := page.AddWidget(t.Context(), "owner", sharedNote("plans", "again")); !errors.Is(err, errSharedRepeat) {
		t.Fatalf("a repeated widget ID was accepted: %v", err)
	}
	if _, err := page.AddWidget(t.Context(), "owner", sharedNote(sharedPageID, "")); !errors.Is(err, errSharedRepeat) {
		t.Fatalf("a widget took the page ID: %v", err)
	}
	// Two people open the same widget at version 1. The second save conflicts.
	d, err := page.UpdateWidget(t.Context(), "member-aaaaaaaaaaaaaaaaaaaaaaaa", "shopping", 1, sharedNote("shopping", "Milk"))
	if err != nil {
		t.Fatal(err)
	}
	if change := d.Changes["shopping"]; change.Version != 2 || change.By != "member-aaaaaaaaaaaaaaaaaaaaaaaa" || !change.At.Equal(page.now()) {
		t.Fatalf("unexpected change record %#v", change)
	}
	if _, err := page.UpdateWidget(t.Context(), "owner", "shopping", 1, sharedNote("shopping", "Bread")); !errors.Is(err, errSharedWidget) {
		t.Fatalf("a stale widget edit was accepted: %v", err)
	}
	// An edit to another widget at its own current version still succeeds.
	if _, err := page.UpdateWidget(t.Context(), "owner", "plans", 1, sharedNote("plans", "Dinner Friday")); err != nil {
		t.Fatalf("an edit to a different widget conflicted: %v", err)
	}
	if got := page.Snapshot().Page.Widgets[0].Text; got != "Milk" {
		t.Fatalf("a stale edit replaced the newer note: %q", got)
	}
	if _, err := page.RemoveWidget(t.Context(), "shopping", 1); !errors.Is(err, errSharedWidget) {
		t.Fatalf("a stale removal was accepted: %v", err)
	}
	if _, err := page.UpdateWidget(t.Context(), "owner", "missing", 1, sharedNote("missing", "")); !errors.Is(err, errSharedMissing) {
		t.Fatalf("editing a removed widget did not report it: %v", err)
	}
	layout := page.Snapshot().Layout
	if _, err := page.UpdateLayout(t.Context(), sharedLayout{Layout: layout - 1, Columns: 2, Order: []string{"plans", "shopping"}}); !errors.Is(err, errSharedLayout) {
		t.Fatalf("a stale layout was accepted: %v", err)
	}
	for _, order := range [][]string{{"plans"}, {"plans", "plans"}, {"plans", "other"}} {
		if _, err := page.UpdateLayout(t.Context(), sharedLayout{Layout: layout, Columns: 2, Order: order}); !errors.Is(err, errSharedLayout) {
			t.Fatalf("an incomplete order %v was accepted: %v", order, err)
		}
	}
	d, err = page.UpdateLayout(t.Context(), sharedLayout{Layout: layout, Columns: 2, TimeZone: "Europe/Oslo", Order: []string{"plans", "shopping"}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Page.Widgets[0].ID != "plans" || d.Page.Columns != 2 || d.Page.TimeZone != "Europe/Oslo" || d.Layout != layout+1 {
		t.Fatalf("layout was not applied: %#v", d.Page)
	}
	if d.Changes["plans"].Version != 2 {
		t.Fatal("reordering changed a widget version")
	}
	if _, err := page.RemoveWidget(t.Context(), "shopping", 2); err != nil {
		t.Fatal(err)
	}
	if d := page.Snapshot(); len(d.Changes) != 1 || len(d.Page.Widgets) != 1 {
		t.Fatalf("removal left a change record: %#v", d.Changes)
	}
}

func TestSharedPageRejectsPrivateConnectorsAndLimits(t *testing.T) {
	page := openTestSharedPage(t, openTestSettings(t, t.TempDir()))
	enableShared(t, page)
	for _, widget := range []Widget{
		{ID: "shelf", Kind: "tidings", Title: "Shelf", Shelf: "unread", Limit: 5},
		{ID: "tasks", Kind: "task-list", Title: "Tasks", Provider: "household"},
		{ID: "dates", Kind: "agenda", Title: "Dates", TimeZone: "UTC", Calendars: []string{"00000000-0000-4000-8000-000000000000"}},
		{ID: "unknown", Kind: "script", Title: "Unknown"},
		{ID: "Bad ID", Kind: "notes", Title: "Bad"},
		{ID: "long", Kind: "notes", Title: "Long", Text: strings.Repeat("a", 5001)},
	} {
		if _, err := page.AddWidget(t.Context(), "owner", widget); err == nil {
			t.Fatalf("shared page accepted %s", widget.Kind)
		}
	}
	for _, widget := range []Widget{
		{ID: "dates", Kind: "agenda", Title: "Dates", TimeZone: "UTC", Events: []AgendaEvent{{Date: "2026-12-24", Label: "Dinner"}}},
		{ID: "kitchen-timer", Kind: "timer", Title: "Kitchen timer", Timer: &Timer{Minutes: 10}},
		{ID: "links", Kind: "links", Title: "Links", Links: []Link{{Label: "Bins", URL: "https://council.example/bins"}}},
		{ID: "list", Kind: "tasks", Title: "Shopping", Tasks: []Task{{Text: "Milk"}}},
	} {
		if _, err := page.AddWidget(t.Context(), "owner", widget); err != nil {
			t.Fatalf("shared page rejected %s: %v", widget.Kind, err)
		}
	}
	for i := len(page.Snapshot().Page.Widgets); i < maxSharedItems; i++ {
		if _, err := page.AddWidget(t.Context(), "owner", sharedNote(fmt.Sprintf("n%d", i), "")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := page.AddWidget(t.Context(), "owner", sharedNote("extra", "")); !errors.Is(err, errSharedFull) {
		t.Fatalf("page exceeded its widget limit: %v", err)
	}
	if _, err := page.Configure(t.Context(), true, strings.Repeat("x", 49)); err == nil {
		t.Fatal("an overlong name was accepted")
	}
}

func TestSharedPageSchemaConstraintsAndMigrationFromVersionOne(t *testing.T) {
	dir := t.TempDir()
	settings := openTestSettings(t, dir)
	store, err := settings.Owner(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	saved := store.Snapshot()
	saved.Pages[0].Name = "Before the upgrade"
	if _, err := store.Save(saved); err != nil {
		t.Fatal(err)
	}
	// Recreate a version 1 database: no shared page, Imvault, or app tables.
	if _, err := settings.db.Exec("DROP TABLE app_addresses; DROP TABLE tidings_connections; DROP TABLE today_visits; DROP TABLE shared_page; DROP TABLE imvault_connections; DROP TABLE hub_connections; PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded := openTestSettings(t, dir)
	var version int
	if err := upgraded.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != settingsVersion {
		t.Fatalf("settings were not upgraded: %d %v", version, err)
	}
	owner, err := upgraded.Owner(t.Context(), nil)
	if err != nil || owner.Snapshot().Pages[0].Name != "Before the upgrade" {
		t.Fatalf("upgrade lost the dashboard: %v", err)
	}
	page := openTestSharedPage(t, upgraded)
	if page.Snapshot().Enabled {
		t.Fatal("the shared page should start turned off after an upgrade")
	}
	for _, attempt := range []struct {
		id       int
		revision int64
		document string
	}{
		{1, 1, "broken"},
		{1, 1, `{"revision":2}`},
		{1, 1, `{"revision":"1"}`},
		{1, maxRevision + 1, `{"revision":9007199254740992}`},
		{2, 1, `{"revision":1}`},
		{1, 1, `{"revision":1,"text":"` + strings.Repeat("é", maxStateBytes/2) + `"}`},
	} {
		if _, err := upgraded.db.Exec("INSERT OR REPLACE INTO shared_page (id,revision,document) VALUES (?,?,?)",
			attempt.id, attempt.revision, attempt.document); err == nil {
			t.Fatalf("schema accepted shared page row %d revision %d", attempt.id, attempt.revision)
		}
	}
	// A valid row that fails document validation is refused when loaded.
	if _, err := upgraded.db.Exec(`UPDATE shared_page SET revision=1, document='{"revision":1}'`); err != nil {
		t.Fatal(err)
	}
	if _, err := upgraded.SharedPage(t.Context()); err == nil {
		t.Fatal("an invalid stored shared page was loaded")
	}
	// The command line tools still read accounts from either version.
	if _, err := upgraded.db.Exec("PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	db, _, err := existingRegistration(dir)
	if err != nil || db == nil {
		t.Fatalf("account tools rejected a version 1 database: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := upgraded.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", settingsVersion+1)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := existingRegistration(dir); err == nil {
		t.Fatal("account tools accepted an unknown settings version")
	}
}

func TestSharedPageMigrationRollsBackOnFailure(t *testing.T) {
	dir := t.TempDir()
	settings := openTestSettings(t, dir)
	// A conflicting object makes the upgrade fail part way.
	if _, err := settings.db.Exec("DROP TABLE app_addresses; DROP TABLE tidings_connections; DROP TABLE today_visits; DROP TABLE shared_page; DROP TABLE imvault_connections; DROP TABLE hub_connections; CREATE VIEW shared_page AS SELECT 1; PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenSettings(t.Context(), dir); err == nil {
		_ = s.Close()
		t.Fatal("a failed upgrade was reported as successful")
	}
	db, err := openDashboardDB(dir, settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("a failed upgrade changed the settings version to %d: %v", version, err)
	}
}

// Property: for any interleaving of edits, an edit succeeds exactly when it
// names the widget's current version, and a stale edit never changes data.
func TestSharedPagePropertyStaleVersionsAlwaysConflict(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			random := rand.New(rand.NewPCG(seed, 99))
			page := openTestSharedPage(t, openTestSettings(t, t.TempDir()))
			enableShared(t, page)
			model := map[string]uint64{}
			texts := map[string]string{}
			ids := []string{"a", "b", "c", "d"}
			for step := range 160 {
				id := ids[random.IntN(len(ids))]
				current, exists := model[id]
				switch random.IntN(4) {
				case 0:
					_, err := page.AddWidget(t.Context(), "owner", sharedNote(id, ""))
					if exists != errors.Is(err, errSharedRepeat) || (!exists && err != nil) {
						t.Fatalf("step %d add %s: %v", step, id, err)
					}
					if !exists {
						model[id], texts[id] = 1, ""
					}
				case 1, 2:
					version := current
					if random.IntN(2) == 0 {
						version = uint64(random.IntN(int(current) + 3))
					}
					text := fmt.Sprintf("step %d", step)
					_, err := page.UpdateWidget(t.Context(), "owner", id, version, sharedNote(id, text))
					switch {
					case !exists:
						if !errors.Is(err, errSharedMissing) {
							t.Fatalf("step %d edit of missing %s: %v", step, id, err)
						}
					case version == current:
						if err != nil {
							t.Fatalf("step %d current edit rejected: %v", step, err)
						}
						model[id]++
						texts[id] = text
					default:
						if !errors.Is(err, errSharedWidget) {
							t.Fatalf("step %d stale version %d of %d accepted: %v", step, version, current, err)
						}
					}
				case 3:
					if !exists {
						continue
					}
					version := current
					if random.IntN(3) == 0 {
						version++
					}
					_, err := page.RemoveWidget(t.Context(), id, version)
					if (version == current) != (err == nil) {
						t.Fatalf("step %d removal with version %d of %d: %v", step, version, current, err)
					}
					if err == nil {
						delete(model, id)
						delete(texts, id)
					}
				}
				d := page.Snapshot()
				if len(d.Page.Widgets) != len(model) {
					t.Fatalf("step %d: %d widgets, model has %d", step, len(d.Page.Widgets), len(model))
				}
				for _, widget := range d.Page.Widgets {
					if d.Changes[widget.ID].Version != model[widget.ID] || widget.Text != texts[widget.ID] {
						t.Fatalf("step %d: %s diverged from the model", step, widget.ID)
					}
				}
			}
		})
	}
}

func TestSharedPageConcurrentEditsNeverClobber(t *testing.T) {
	dir := t.TempDir()
	page := openTestSharedPage(t, openTestSettings(t, dir))
	enableShared(t, page)
	const people = 12
	for i := range people {
		if _, err := page.AddWidget(t.Context(), "owner", sharedNote(fmt.Sprintf("w%d", i), "")); err != nil {
			t.Fatal(err)
		}
	}
	// Everyone edits the same widget from version 1: exactly one wins.
	var wg sync.WaitGroup
	results := make(chan error, people)
	for i := range people {
		wg.Go(func() {
			_, err := page.UpdateWidget(t.Context(), "owner", "w0", 1, sharedNote("w0", fmt.Sprint("person ", i)))
			results <- err
		})
	}
	wg.Wait()
	close(results)
	var wins, conflicts int
	for err := range results {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, errSharedWidget):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if wins != 1 || conflicts != people-1 {
		t.Fatalf("got %d wins and %d conflicts", wins, conflicts)
	}
	// Different widgets edited at the same moment all succeed.
	errs := make(chan error, people)
	for i := 1; i < people; i++ {
		wg.Go(func() {
			id := fmt.Sprintf("w%d", i)
			_, err := page.UpdateWidget(t.Context(), "owner", id, 1, sharedNote(id, "done"))
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("edits to different widgets conflicted: %v", err)
		}
	}
	// A second process with an outdated copy is stopped by the row revision.
	other := openTestSharedPage(t, openTestSettings(t, dir))
	if _, err := page.UpdateWidget(t.Context(), "owner", "w1", 2, sharedNote("w1", "first process")); err != nil {
		t.Fatal(err)
	}
	if _, err := other.UpdateWidget(t.Context(), "owner", "w2", 2, sharedNote("w2", "second process")); !errors.Is(err, errSharedLayout) {
		t.Fatalf("an outdated process overwrote the shared page: %v", err)
	}
	if got := other.Snapshot(); got.Page.Widgets[1].Text != "first process" {
		t.Fatal("the outdated process did not reload after the conflict")
	}
	if _, err := other.UpdateWidget(t.Context(), "owner", "w2", 2, sharedNote("w2", "second process")); err != nil {
		t.Fatalf("the reloaded process could not save: %v", err)
	}
	final := openTestSharedPage(t, openTestSettings(t, dir)).Snapshot()
	if final.Page.Widgets[1].Text != "first process" || final.Page.Widgets[2].Text != "second process" {
		t.Fatal("concurrent writers lost an edit")
	}
	if final.Revision != uint64(2+2*people+2) {
		t.Fatalf("unexpected final revision %d", final.Revision)
	}
}

func TestSharedPageFailedWriteChangesNothing(t *testing.T) {
	dir := t.TempDir()
	settings := openTestSettings(t, dir)
	page := openTestSharedPage(t, settings)
	enableShared(t, page)
	before := page.Snapshot()
	if _, err := settings.db.Exec("CREATE TRIGGER reject_shared BEFORE UPDATE ON shared_page BEGIN SELECT RAISE(ABORT,'fixture write failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := page.AddWidget(t.Context(), "owner", sharedNote("milk", "")); err == nil {
		t.Fatal("database failure did not reach the caller")
	}
	if !reflect.DeepEqual(before, page.Snapshot()) {
		t.Fatal("a failed write changed the live shared page")
	}
	if !reflect.DeepEqual(before, openTestSharedPage(t, openTestSettings(t, dir)).Snapshot()) {
		t.Fatal("a failed write changed the stored shared page")
	}
}

func TestSharedPageRestoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	page := openTestSharedPage(t, openTestSettings(t, dir))
	enableShared(t, page)
	for _, id := range []string{"shopping", "plans"} {
		if _, err := page.AddWidget(t.Context(), "owner", sharedNote(id, id+" text")); err != nil {
			t.Fatal(err)
		}
	}
	layout := page.Snapshot().Layout
	if _, err := page.UpdateLayout(t.Context(), sharedLayout{Layout: layout, Columns: 1, TimeZone: "Asia/Tokyo",
		Place: &Place{Label: "Home", Latitude: 35.68, Longitude: 139.76}, Order: []string{"plans", "shopping"}}); err != nil {
		t.Fatal(err)
	}
	backup := page.Snapshot().Page
	if _, err := page.RemoveWidget(t.Context(), "plans", 1); err != nil {
		t.Fatal(err)
	}
	current := page.Snapshot()
	if _, err := page.Restore(t.Context(), "owner", current.Revision-1, backup); !errors.Is(err, errSharedLayout) {
		t.Fatalf("a restore over newer changes was accepted: %v", err)
	}
	restored, err := page.Restore(t.Context(), "owner", current.Revision, backup)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored.Page, backup) {
		t.Fatalf("restore changed the page:\n%#v\n%#v", restored.Page, backup)
	}
	if restored.Changes["shopping"].Version != 2 || restored.Changes["plans"].Version != 1 {
		t.Fatalf("restore did not advance widget versions: %#v", restored.Changes)
	}
	if !reflect.DeepEqual(openTestSharedPage(t, openTestSettings(t, dir)).Snapshot(), restored) {
		t.Fatal("the restored page did not persist")
	}
	if _, err := page.Restore(t.Context(), "owner", restored.Revision, Page{Name: "Empty", Columns: 2}); err != nil {
		t.Fatalf("an empty backup was rejected: %v", err)
	}
	if d := page.Snapshot(); d.Page.Widgets == nil || len(d.Changes) != 0 {
		t.Fatal("an empty restore left widgets or change records")
	}
}

// A layout can set which widgets are wide together with the order. Leaving
// wide out keeps every width, and a wide list must name only widgets in the
// order, once each.
func TestSharedPageLayoutSetsWidths(t *testing.T) {
	page := openTestSharedPage(t, openTestSettings(t, t.TempDir()))
	enableShared(t, page)
	for _, id := range []string{"shopping", "plans", "chores"} {
		if _, err := page.AddWidget(t.Context(), "owner", sharedNote(id, "")); err != nil {
			t.Fatal(err)
		}
	}
	widths := func(d sharedDocument) string {
		var out []string
		for _, w := range d.Page.Widgets {
			if w.Wide {
				out = append(out, w.ID+"*")
			} else {
				out = append(out, w.ID)
			}
		}
		return strings.Join(out, " ")
	}
	order := []string{"plans", "shopping", "chores"}
	layout := page.Snapshot().Layout
	d, err := page.UpdateLayout(t.Context(), sharedLayout{Layout: layout, Columns: 3, Order: order, Wide: []string{"chores", "plans"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := widths(d); got != "plans* shopping chores*" {
		t.Fatalf("widths after setting wide: %q", got)
	}
	// An older page sends only the order: widths stay.
	d, err = page.UpdateLayout(t.Context(), sharedLayout{Layout: d.Layout, Columns: 3, Order: []string{"chores", "plans", "shopping"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := widths(d); got != "chores* plans* shopping" {
		t.Fatalf("an order-only layout changed widths: %q", got)
	}
	// An empty list makes every widget normal width.
	d, err = page.UpdateLayout(t.Context(), sharedLayout{Layout: d.Layout, Columns: 3, Order: []string{"chores", "plans", "shopping"}, Wide: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := widths(d); got != "chores plans shopping" {
		t.Fatalf("an empty wide list kept widths: %q", got)
	}
	before := widths(d)
	for _, wide := range [][]string{{"missing"}, {"plans", "plans"}, {""}, {sharedPageID}} {
		if _, err := page.UpdateLayout(t.Context(), sharedLayout{Layout: d.Layout, Columns: 3, Order: []string{"chores", "plans", "shopping"}, Wide: wide}); !errors.Is(err, errSharedLayout) {
			t.Fatalf("wide list %q was accepted: %v", wide, err)
		}
	}
	if got := page.Snapshot(); widths(got) != before || got.Layout != d.Layout {
		t.Fatalf("a refused layout changed the page: %q layout %d", widths(got), got.Layout)
	}
	if d.Changes["plans"].Version != 1 {
		t.Fatal("changing widths changed a widget version")
	}
}
