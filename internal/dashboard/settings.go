// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync"
)

const settingsFile = "settings.db"
const settingsVersion = 6

//go:embed settings.sql
var settingsSchema string

// Version 2 adds the installation's shared household page.
//
//go:embed settings_shared.sql
var sharedPageSchema string

// Version 3 adds each account's read-only Imvault key.
//
//go:embed settings_imvault.sql
var imvaultSchema string

// Version 4 adds each account's read-only Folkweave, Songstead, and Witmoot
// keys.
//
//go:embed settings_hub.sql
var hubSchema string

// Version 5 adds requests to join: the requests mode, the admin's limits,
// and the pending state on web accounts.
//
//go:embed settings_join.sql
var joinSchema string

// Version 6 adds app addresses the admin enters, each account's Tidings
// token, and when each account last opened Today.
//
//go:embed settings_apps.sql
var appsSchema string

type Settings struct {
	db *sql.DB
}

func OpenSettings(ctx context.Context, directory string) (*Settings, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	db, err := openDashboardDB(directory, settingsFile)
	if err != nil {
		return nil, err
	}
	if err := migrateSettings(ctx, db, directory); err != nil {
		db.Close()
		return nil, err
	}
	return &Settings{db: db}, nil
}

func (s *Settings) Close() error { return s.db.Close() }

func (s *Settings) CalendarConnections() *CalendarConnections { return &CalendarConnections{db: s.db} }

func (s *Settings) ImvaultConnections() *ImvaultConnections { return &ImvaultConnections{db: s.db} }

func (s *Settings) HubConnections() *HubConnections { return &HubConnections{db: s.db} }

func (s *Settings) Owner(ctx context.Context, links []Link) (*Store, error) {
	return s.dashboard(ctx, "owner", links)
}

func migrateSettings(ctx context.Context, db *sql.DB, directory string) (failure error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == settingsVersion {
		return nil
	}
	if version >= 1 && version < settingsVersion {
		return upgradeSettings(ctx, conn, version)
	}
	if version != 0 {
		return fmt.Errorf("unsupported settings database version %d", version)
	}

	legacy, err := legacyRegistrationURL(directory)
	if err != nil {
		return err
	}
	if legacy != "" {
		if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS legacy_registration", legacy); err != nil {
			return fmt.Errorf("open legacy registration database: %w", err)
		}
		defer func() {
			_, err := conn.ExecContext(context.WithoutCancel(ctx), "DETACH DATABASE legacy_registration")
			failure = errors.Join(failure, err)
		}()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, settingsSchema); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, sharedPageSchema); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, imvaultSchema); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, hubSchema); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, joinSchema); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, appsSchema); err != nil {
		return err
	}
	if legacy != "" {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO registration_policy (id,mode) SELECT id,mode FROM legacy_registration.registration_policy;
INSERT INTO registered_accounts (username,account_key,password_hash)
    SELECT username,account_key,password_hash FROM legacy_registration.registered_accounts;
INSERT INTO invitations (id,token_hash,label,expires_at,used,revoked)
    SELECT id,token_hash,label,expires_at,used,revoked FROM legacy_registration.invitations;`); err != nil {
			return fmt.Errorf("import legacy registration: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO registration_policy (id,mode) VALUES (1,'invite') ON CONFLICT (id) DO NOTHING"); err != nil {
		return err
	}
	if err := importDashboards(ctx, tx, directory); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", settingsVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

// upgradeSettings brings a version 1 to 5 settings database up to date in
// one transaction, so a failed step leaves the old version untouched.
func upgradeSettings(ctx context.Context, conn *sql.Conn, version int) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if version < 2 {
		if _, err := tx.ExecContext(ctx, sharedPageSchema); err != nil {
			return fmt.Errorf("add the shared page: %w", err)
		}
	}
	if version < 3 {
		if _, err := tx.ExecContext(ctx, imvaultSchema); err != nil {
			return fmt.Errorf("add Imvault connections: %w", err)
		}
	}
	if version < 4 {
		if _, err := tx.ExecContext(ctx, hubSchema); err != nil {
			return fmt.Errorf("add app connections: %w", err)
		}
	}
	if version < 5 {
		if _, err := tx.ExecContext(ctx, joinSchema); err != nil {
			return fmt.Errorf("add requests to join: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, appsSchema); err != nil {
		return fmt.Errorf("add app addresses: %w", err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", settingsVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

func legacyRegistrationURL(directory string) (string, error) {
	path, err := filepath.Abs(filepath.Join(directory, registrationFile))
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("%s must be a private regular file", registrationFile)
	}
	address := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	return address.String(), nil
}

func importDashboards(ctx context.Context, tx *sql.Tx, directory string) error {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := importDashboard(ctx, tx, root, "owner", "dashboard.json"); err != nil {
		return err
	}
	info, err := root.Stat("users")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// An owner-only installation may use data/users as its account roster.
	if !info.IsDir() {
		return nil
	}
	users, err := fs.ReadDir(root.FS(), "users")
	if err != nil {
		return err
	}
	for _, user := range users {
		key := user.Name()
		if key == "owner" || !ValidUsername(key) || (!user.IsDir() && user.Type()&fs.ModeSymlink == 0) {
			continue
		}
		if err := importDashboard(ctx, tx, root, key, filepath.Join("users", key, "dashboard.json")); err != nil {
			return err
		}
	}
	return nil
}

func importDashboard(ctx context.Context, tx *sql.Tx, root *os.Root, key, path string) error {
	info, err := root.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("import %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("import %s: expected a regular file", path)
	}
	file, err := root.Open(path)
	if err != nil {
		return fmt.Errorf("import %s: %w", path, err)
	}
	defer file.Close()
	data, err := decode(file)
	if err != nil {
		return fmt.Errorf("import %s: %w", path, err)
	}
	encoded, err := encodeDashboard(data)
	if err != nil {
		return fmt.Errorf("import %s: %w", path, err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO dashboard_documents (account_key,revision,document)
		VALUES (?,?,?)`, key, data.Revision, string(encoded))
	if err != nil {
		return fmt.Errorf("import %s: %w", path, err)
	}
	return nil
}

type Store struct {
	settings *Settings
	key      string
	mu       sync.RWMutex
	data     []byte
	// view is data decoded once, when it is loaded or saved. Every reader
	// shares it, so nothing may change its slices, maps, or pointers.
	view Dashboard
}

// publish makes validated, stored bytes the dashboard readers see. The caller
// holds s.mu for writing, or owns s before anyone else can read it.
func (s *Store) publish(data []byte) {
	var view Dashboard
	// The bytes were validated before they were stored.
	_ = json.Unmarshal(data, &view)
	s.data, s.view = data, view
}

func (s *Settings) dashboard(ctx context.Context, key string, links []Link) (*Store, error) {
	if !ValidUsername(key) {
		return nil, errors.New("invalid dashboard account key")
	}
	store := &Store{settings: s, key: key}
	data, err := store.load(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		d := initial(links)
		encoded, encodeErr := encodeDashboard(d)
		if encodeErr != nil {
			return nil, encodeErr
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO dashboard_documents (account_key,revision,document)
			VALUES (?,?,?) ON CONFLICT (account_key) DO NOTHING`, key, d.Revision, string(encoded)); err != nil {
			return nil, err
		}
		data, err = store.load(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("read saved dashboard: %w", err)
	}
	store.publish(data)
	return store, nil
}

func (s *Store) load(ctx context.Context) ([]byte, error) {
	var data []byte
	if err := s.settings.db.QueryRowContext(ctx, "SELECT document FROM dashboard_documents WHERE account_key=?", s.key).Scan(&data); err != nil {
		return nil, err
	}
	if _, err := decode(bytes.NewReader(data)); err != nil {
		return nil, err
	}
	return data, nil
}

// Snapshot returns a private copy of the dashboard for a caller to change.
func (s *Store) Snapshot() Dashboard {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var data Dashboard
	// The snapshot is published only after a successful database write.
	_ = json.Unmarshal(s.data, &data)
	return data
}

// current returns the dashboard every reader shares, without decoding it
// again. Treat it as read-only: copy a slice before appending to it, and use
// Snapshot to edit. Rendering a page asks for it once per widget, so a
// decode here cost a large dashboard a tenth of a millisecond and a quarter
// of a megabyte each time.
func (s *Store) current() Dashboard {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.view
}

func (s *Store) Save(next Dashboard) (Dashboard, error) {
	revision := next.Revision
	if revision == 0 || revision > maxRevision {
		return Dashboard{}, errors.New("unsupported dashboard schema or revision")
	}
	if revision == maxRevision {
		return Dashboard{}, errors.New("dashboard revision limit reached")
	}
	next.Revision++
	encoded, err := encodeDashboard(next)
	if err != nil {
		return Dashboard{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.Background()
	result, err := s.settings.db.ExecContext(ctx, `UPDATE dashboard_documents SET revision=?,document=?
		WHERE account_key=? AND revision=?`, next.Revision, string(encoded), s.key, revision)
	if err != nil {
		return Dashboard{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return Dashboard{}, err
	}
	if count == 0 {
		data, err := s.load(ctx)
		if err != nil {
			return Dashboard{}, err
		}
		s.publish(data)
		return Dashboard{}, errConflict
	}
	s.publish(encoded)
	return next, nil
}

func encodeDashboard(data Dashboard) ([]byte, error) {
	if err := validate(data); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(data)
	if len(encoded) > maxStateBytes {
		return nil, errTooLarge
	}
	return encoded, err
}
