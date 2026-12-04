// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type terminalConnection struct{ io.Closer }

type TerminalAccess struct {
	db     *sql.DB
	mu     sync.Mutex
	active map[int64]map[*terminalConnection]struct{}
}

type credential struct {
	ID                 int64
	Kind, Label, Value string
	Created            time.Time
}

func OpenTerminalAccess(ctx context.Context, dataDir, legacyFile string, accounts *Accounts, ownerProtected bool) (*TerminalAccess, error) {
	disabled := accounts == nil && !ownerProtected && legacyFile == ""
	if disabled {
		if _, err := os.Lstat(filepath.Join(dataDir, "terminal-credentials.db")); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
	}
	db, err := openDashboardDB(dataDir, "terminal-credentials.db")
	if err != nil {
		return nil, err
	}
	access := &TerminalAccess{db: db, active: make(map[int64]map[*terminalConnection]struct{})}
	if err := access.initialize(ctx, legacyFile, accounts, ownerProtected); err != nil {
		db.Close()
		return nil, err
	}
	if disabled {
		return nil, access.Close()
	}
	return access, nil
}

func (a *TerminalAccess) Close() error { return a.db.Close() }

func (a *TerminalAccess) initialize(ctx context.Context, legacyFile string, accounts *Accounts, ownerProtected bool) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS terminal_credentials (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT NOT NULL,
		kind TEXT NOT NULL CHECK(kind IN ('token','key')),
		label TEXT NOT NULL,
		value TEXT NOT NULL,
		created INTEGER NOT NULL,
		UNIQUE(kind,value)
	);
	CREATE INDEX IF NOT EXISTS terminal_credentials_owner ON terminal_credentials(username);
	CREATE TABLE IF NOT EXISTS terminal_migrations(name TEXT PRIMARY KEY);`); err != nil {
		return err
	}
	var imported bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM terminal_migrations WHERE name='legacy-enrollment')").Scan(&imported); err != nil {
		return err
	}
	if !imported && legacyFile != "" {
		legacy, err := readLegacyTerminalAccess(legacyFile, accounts, ownerProtected)
		if err != nil {
			return err
		}
		for kind, values := range map[string]map[string]string{"token": legacy.tokens, "key": legacy.keys} {
			for value, username := range values {
				if _, err := tx.ExecContext(ctx, "INSERT INTO terminal_credentials(username,kind,label,value,created) VALUES(?,?,?,?,?)", username, kind, "Imported", value, time.Now().Unix()); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO terminal_migrations VALUES('legacy-enrollment')"); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT username FROM terminal_credentials")
	if err != nil {
		return err
	}
	var remove []string
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			rows.Close()
			return err
		}
		known := ownerProtected && username == "owner"
		if accounts != nil {
			known = accounts.nameForKey(username) != ""
		}
		if !known {
			remove = append(remove, username)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, username := range remove {
		if _, err := tx.ExecContext(ctx, "DELETE FROM terminal_credentials WHERE username=?", username); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (a *TerminalAccess) lookup(ctx context.Context, kind, value string) (string, int64) {
	var name string
	var id int64
	if err := a.db.QueryRowContext(ctx, "SELECT username,id FROM terminal_credentials WHERE kind=? AND value=?", kind, value).Scan(&name, &id); err != nil {
		return "", 0
	}
	return name, id
}

func (a *TerminalAccess) list(ctx context.Context, username string) ([]credential, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id,kind,label, CASE WHEN kind='key' THEN value ELSE '' END,created
		FROM terminal_credentials WHERE username=? ORDER BY id DESC`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []credential
	for rows.Next() {
		var entry credential
		var created int64
		if err := rows.Scan(&entry.ID, &entry.Kind, &entry.Label, &entry.Value, &created); err != nil {
			return nil, err
		}
		entry.Created = time.Unix(created, 0).UTC()
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (a *TerminalAccess) enroll(ctx context.Context, username, kind, label, value string) (bool, error) {
	result, err := a.db.ExecContext(ctx, `INSERT INTO terminal_credentials(username,kind,label,value,created)
		SELECT ?,?,?,?,? WHERE (SELECT count(*) FROM terminal_credentials WHERE username=?) < 32
		ON CONFLICT(kind,value) DO NOTHING`, username, kind, label, value, time.Now().Unix(), username)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

func (a *TerminalAccess) revoke(ctx context.Context, username string, id int64) (bool, error) {
	a.mu.Lock()
	result, err := a.db.ExecContext(ctx, "DELETE FROM terminal_credentials WHERE username=? AND id=?", username, id)
	if err != nil {
		a.mu.Unlock()
		return false, err
	}
	count, err := result.RowsAffected()
	var clients map[*terminalConnection]struct{}
	if count > 0 {
		clients = a.active[id]
		delete(a.active, id)
	}
	a.mu.Unlock()
	for client := range clients {
		_ = client.Close()
	}
	return count > 0, err
}

func (a *TerminalAccess) track(ctx context.Context, username, fingerprint string, connection io.Closer) (func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	name, id := a.lookup(ctx, "key", fingerprint)
	if id == 0 || name != username {
		return nil, errors.New("SSH key is no longer enrolled")
	}
	if a.active[id] == nil {
		a.active[id] = make(map[*terminalConnection]struct{})
	}
	client := &terminalConnection{connection}
	a.active[id][client] = struct{}{}
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.active[id], client)
		if len(a.active[id]) == 0 {
			delete(a.active, id)
		}
	}, nil
}
