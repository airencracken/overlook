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
	"time"

	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/bcrypt"
)

func writeLegacyDashboard(t *testing.T, directory, key string, dashboard Dashboard) string {
	t.Helper()
	if key != "owner" {
		directory = filepath.Join(directory, "users", key)
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "dashboard.json")
	raw, err := json.MarshalIndent(dashboard, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func legacyRegistrationFixture(t *testing.T, directory, key string) (invite string, hash []byte) {
	t.Helper()
	db, err := openDashboardDB(directory, registrationFile)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE registration_policy (id INTEGER PRIMARY KEY, mode TEXT NOT NULL);
		CREATE TABLE registered_accounts (username TEXT PRIMARY KEY, account_key TEXT NOT NULL UNIQUE, password_hash BLOB NOT NULL);
		CREATE TABLE invitations (id INTEGER PRIMARY KEY,token_hash TEXT NOT NULL UNIQUE,label TEXT NOT NULL,
			expires_at INTEGER,used INTEGER NOT NULL DEFAULT 0,revoked INTEGER NOT NULL DEFAULT 0);
		INSERT INTO registration_policy VALUES(1,'open');`); err != nil {
		t.Fatal(err)
	}
	hash, err = bcrypt.GenerateFromPassword([]byte(registrationPassword), 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO registered_accounts VALUES(?,?,?)", "member", key, hash); err != nil {
		t.Fatal(err)
	}
	invite, digest := token.New()
	_, used := token.New()
	_, revoked := token.New()
	if _, err := db.Exec("INSERT INTO invitations VALUES(7,?,?,?,0,0),(8,?,?,NULL,1,0),(9,?,?,NULL,0,1)",
		digest, "Future visit", time.Now().Add(time.Hour).Unix(), used, "Used invite", revoked, "Revoked invite"); err != nil {
		t.Fatal(err)
	}
	return invite, hash
}

func legacyCalendarFixture(t *testing.T, directory, id string) {
	t.Helper()
	db, err := openDashboardDB(directory, settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE calendar_connections (account_key TEXT NOT NULL,id TEXT NOT NULL,
		label TEXT NOT NULL,address TEXT NOT NULL,PRIMARY KEY(account_key,id)) WITHOUT ROWID, STRICT;`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO calendar_connections VALUES('owner',?,'Personal','https://example.net/private-calendar')", id); err != nil {
		t.Fatal(err)
	}
}

func fileBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSettingsMigrationImportsLegacyStateOnce(t *testing.T) {
	directory := t.TempDir()
	const memberKey = "member-0123456789abcdef01234567"
	const calendarID = "cal-0123456789abcdef0123456789abcdef"
	owner := initial(nil)
	owner.Revision, owner.Palette, owner.Providers.Weather = 12, "slate", "off"
	owner.Pages[0].Name = "Legacy owner"
	owner.Pages[0].Widgets = append(owner.Pages[0].Widgets, Widget{ID: "dates", Kind: "agenda", Title: "Dates", Calendars: []string{calendarID}})
	member := initial(nil)
	member.Revision, member.Theme, member.Pages[0].Name = 4, "dark", "Legacy member"
	retired := initial(nil)
	retired.Pages[0].Name = "Retired account"
	ownerPath := writeLegacyDashboard(t, directory, "owner", owner)
	memberPath := writeLegacyDashboard(t, directory, memberKey, member)
	writeLegacyDashboard(t, directory, "retired", retired)
	invite, hash := legacyRegistrationFixture(t, directory, memberKey)
	legacyCalendarFixture(t, directory, calendarID)
	legacy := map[string][]byte{}
	for _, path := range []string{ownerPath, memberPath, filepath.Join(directory, registrationFile)} {
		legacy[path] = fileBytes(t, path)
	}
	users := filepath.Join(directory, "users")
	roster := filepath.Join(directory, "users-file")
	if err := os.WriteFile(roster, []byte("renamed:"+string(hash)+":owner\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if names, err := RegisteredAccountNames(directory); err != nil || len(names) != 1 || names[0] != "member" {
		t.Fatalf("could not list legacy registered accounts before migration: %v, %v", names, err)
	}
	settings := openTestSettings(t, directory)
	store, err := settings.Owner(t.Context(), nil)
	if err != nil || !reflect.DeepEqual(store.Snapshot(), owner) {
		t.Fatalf("owner dashboard lost data: %v", err)
	}
	dormant, err := settings.dashboard(t.Context(), "retired", nil)
	if err != nil || !reflect.DeepEqual(dormant.Snapshot(), retired) {
		t.Fatalf("retired dashboard lost data: %v", err)
	}
	accounts, err := OpenAccounts(roster, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.OpenRegistration(registrationOrigin, "", nil); err != nil {
		t.Fatal(err)
	}
	if got, ok := accounts.findAccount("renamed"); !ok || got.store != store {
		t.Fatal("renamed owner lost the prototype dashboard")
	}
	if got, ok := accounts.findAccount("member"); !ok || got.key != memberKey || !reflect.DeepEqual(got.store.Snapshot(), member) {
		t.Fatal("registered member lost the legacy dashboard or stable key")
	}
	if mode, err := accounts.registration.mode(t.Context()); mode != joinOpen || err != nil {
		t.Fatalf("migration changed registration mode: %q %v", mode, err)
	}
	var digest string
	var used, revoked int
	if err := settings.db.QueryRow(`SELECT token_hash,(SELECT used FROM invitations WHERE id=8),
		(SELECT revoked FROM invitations WHERE id=9) FROM invitations WHERE id=7 AND expires_at>?`, time.Now().Unix()).Scan(&digest, &used, &revoked); err != nil || digest != token.Hash(invite) || used != 1 || revoked != 1 {
		t.Fatalf("legacy invitation records were altered: %v", err)
	}
	sources, err := settings.CalendarConnections().sources(t.Context(), "owner")
	if err != nil || len(sources) != 1 || sources[0].ID != calendarID || sources[0].Address != "https://example.net/private-calendar" {
		t.Fatalf("calendar connection was lost: %v", err)
	}
	edited := store.Snapshot()
	edited.Pages[0].Name = "SQLite owner"
	edited, err = store.Save(edited)
	if err != nil || edited.Revision != 13 {
		t.Fatalf("SQLite save did not preserve revision history: %d %v", edited.Revision, err)
	}
	for path, raw := range legacy {
		if !bytes.Equal(fileBytes(t, path), raw) {
			t.Fatalf("migration or subsequent save rewrote the rollback file %s", path)
		}
	}
	if err := settings.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRegisteredAccount(directory, "member"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ownerPath, []byte("Legacy file changed after the upgrade"), 0600); err != nil {
		t.Fatal(err)
	}
	reopened := openTestSettings(t, directory)
	persisted, err := reopened.Owner(t.Context(), nil)
	if err != nil || !reflect.DeepEqual(edited, persisted.Snapshot()) {
		t.Fatalf("restart fell back to JSON or reset the dashboard: %v", err)
	}
	if names, err := RegisteredAccountNames(directory); err != nil || len(names) != 0 {
		t.Fatalf("restart brought back the deleted account: %v, %v", names, err)
	}
	if _, err := os.Stat(filepath.Join(users, memberKey, "dashboard.json")); err != nil {
		t.Fatal("removing the account removed its rollback copy")
	}
}

func TestSettingsMigrationRollsBackWhenOneDashboardIsInvalid(t *testing.T) {
	dir := t.TempDir()
	owner := writeLegacyDashboard(t, dir, "owner", initial(nil))
	original := fileBytes(t, owner)
	guest := writeLegacyDashboard(t, dir, "guest", initial(nil))
	if err := os.WriteFile(guest, []byte(`{"schema":-1}`), 0600); err != nil {
		t.Fatal(err)
	}
	legacyRegistrationFixture(t, dir, "member-0123456789abcdef01234567")
	legacyCalendarFixture(t, dir, "cal-0123456789abcdef0123456789abcdef")
	if s, err := OpenSettings(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "users/guest/dashboard.json") {
		if s != nil {
			s.Close()
		}
		t.Fatalf("malformed dashboard did not block the migration: %v", err)
	}
	db, err := openDashboardDB(dir, settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	var version, newTables, sources int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 0 {
		t.Fatalf("failed migration changed the schema version: %d %v", version, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('dashboard_documents','registered_accounts')").Scan(&newTables); err != nil || newTables != 0 {
		t.Fatalf("failed migration left SQL state behind: %d %v", newTables, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM calendar_connections").Scan(&sources); err != nil || sources != 1 {
		t.Fatalf("failed migration changed existing calendar settings: %d %v", sources, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, fileBytes(t, owner)) {
		t.Fatal("failed migration rewrote valid JSON")
	}
	writeLegacyDashboard(t, dir, "guest", initial(nil))
	s := openTestSettings(t, dir)
	var imported int
	if err := s.db.QueryRow("SELECT count(*) FROM dashboard_documents").Scan(&imported); err != nil || imported != 2 {
		t.Fatalf("retry after repair did not import both dashboards: %d %v", imported, err)
	}
}

func TestDashboardSQLConstraintsAndMigrationPaths(t *testing.T) {
	dir := t.TempDir()
	settings := openTestSettings(t, dir)
	store, err := settings.Owner(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, attempt := range []struct {
		revision int64
		json     string
	}{
		{1, "broken"},
		{1, `{"revision":2}`},
		{1, `{"revision":"1"}`},
		{maxRevision + 1, `{"revision":9007199254740992}`},
		{1, `{"revision":1,"text":"` + strings.Repeat("é", maxStateBytes/2) + `"}`},
	} {
		if _, err := settings.db.Exec("UPDATE dashboard_documents SET revision=?, document=?",
			attempt.revision, attempt.json); err == nil {
			t.Fatalf("schema accepted invalid dashboard revision or payload: %d, %d bytes", attempt.revision, len(attempt.json))
		}
	}
	snapshot := store.Snapshot()
	snapshot.Pages[0].Widgets[1].Text = "Mutation without save"
	if store.Snapshot().Pages[0].Widgets[1].Text != "" {
		t.Fatal("settings snapshots share mutable dashboard data")
	}
	for _, key := range []string{"", "../owner", "owner/extra", "UPPERCASE"} {
		if _, err := settings.dashboard(t.Context(), key, nil); err == nil {
			t.Fatalf("accepted invalid account key %q", key)
		}
	}
	legacyDir := t.TempDir()
	escaped := writeLegacyDashboard(t, t.TempDir(), "owner", initial(nil))
	if err := os.Symlink(escaped, filepath.Join(legacyDir, "dashboard.json")); err != nil {
		t.Fatal(err)
	}
	if settings, err := OpenSettings(t.Context(), legacyDir); err == nil {
		settings.Close()
		t.Fatal("migration followed a dashboard path outside the data directory")
	}
	if _, err := os.Stat(escaped); errors.Is(err, os.ErrNotExist) {
		t.Fatal("migration removed an unrelated file")
	}
}

func TestMigrationAllowsUsersRosterInsideDataDirectory(t *testing.T) {
	dir := t.TempDir()
	before := initial(nil)
	before.Pages[0].Name = "Owner with an in-directory roster"
	writeLegacyDashboard(t, dir, "owner", before)
	path := filepath.Join(dir, "users")
	roster := []byte("the operator's account roster")
	if err := os.WriteFile(path, roster, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openTestDashboard(t, dir, nil)
	if err != nil || !reflect.DeepEqual(store.Snapshot(), before) {
		t.Fatalf("users roster blocked the owner dashboard migration: %v", err)
	}
	if !bytes.Equal(fileBytes(t, path), roster) {
		t.Fatal("dashboard migration changed the account roster")
	}
}
