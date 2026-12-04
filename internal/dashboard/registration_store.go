// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/airencracken/comfylib/invitation"
	"github.com/airencracken/comfylib/password"
	"github.com/airencracken/comfylib/ratelimit"
	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/bcrypt"
)

const (
	registrationFile = "registration.db"
	joinInvite       = "invite"
	joinOpen         = "open"
	joinClosed       = "closed"
	maxAccounts      = 128
)

var (
	errJoinClosed = errors.New("Registration is closed.")
	errInvite     = errors.New("Enter an invitation that is still available.")
	errJoinName   = errors.New("Choose an available username beginning with a lowercase letter, up to 32 letters, numbers, hyphens or underscores.")
	errJoinSecret = errors.New("Use a password of 12 to 72 bytes on one line.")
	errJoinLimit  = errors.New("This Overlook has reached its account limit.")
)

type registration struct {
	db                         *sql.DB
	dataDir, baseURL, adminKey string
	links                      []Link
	attempts                   *ratelimit.Window
}

// OpenRegistration loads accounts created through the website. The operator's
// users file remains the authority for manually managed accounts and the owner.
// Like the other state stores, it runs under the service's data directory lock.
func (a *Accounts) OpenRegistration(dataDir, baseURL, adminUser string, appLinks []Link) (*sql.DB, error) {
	var adminKey string
	if adminUser != "" {
		admin, ok := a.findAccount(adminUser)
		if !ok {
			return nil, errors.New("OVERLOOK_ADMIN_USER must name an account in OVERLOOK_USERS_FILE")
		}
		adminKey = admin.accountKey(adminUser)
	} else if a.nameForKey("owner") != "" {
		adminKey = "owner"
	}
	if baseURL != "" && !validSharedBaseURL(baseURL) {
		return nil, errors.New("OVERLOOK_BASE_URL must be an HTTPS origin or an HTTP loopback origin")
	}
	db, err := openDashboardDB(dataDir, registrationFile)
	if err != nil {
		return nil, err
	}
	setup := func() error {
		if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS registration_policy (
			id INTEGER PRIMARY KEY CHECK(id=1),
			mode TEXT NOT NULL CHECK(mode IN ('invite','open','closed'))
		);
		INSERT INTO registration_policy(id,mode) VALUES(1,'invite') ON CONFLICT(id) DO NOTHING;
		CREATE TABLE IF NOT EXISTS registered_accounts (
			username TEXT PRIMARY KEY NOT NULL,
			account_key TEXT NOT NULL UNIQUE,
			password_hash BLOB NOT NULL CHECK(length(password_hash)=60)
		);
		CREATE TABLE IF NOT EXISTS invitations (
			id INTEGER PRIMARY KEY,
			token_hash TEXT NOT NULL UNIQUE CHECK(length(token_hash)=64),
			label TEXT NOT NULL,
			expires_at INTEGER,
			used INTEGER NOT NULL DEFAULT 0 CHECK(used IN (0,1)),
			revoked INTEGER NOT NULL DEFAULT 0 CHECK(revoked IN (0,1))
		);`); err != nil {
			return err
		}
		return a.loadRegistered(db, dataDir, appLinks)
	}
	if err := setup(); err != nil {
		db.Close()
		return nil, err
	}
	a.registration = &registration{
		db: db, dataDir: dataDir, baseURL: strings.TrimRight(baseURL, "/"), adminKey: adminKey, links: appLinks,
		attempts: ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 10, Interval: 15 * time.Minute, Capacity: 2048, RejectNew: true}),
	}
	return db, nil
}

func (a *Accounts) loadRegistered(db *sql.DB, dataDir string, links []Link) error {
	rows, err := db.Query("SELECT username, account_key, password_hash FROM registered_accounts")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var username string
		var user account
		if err := rows.Scan(&username, &user.key, &user.hash); err != nil {
			return err
		}
		cost, err := bcrypt.Cost(user.hash)
		if !ValidUsername(username) || username == "owner" || !validMemberKey(user.key) || err != nil || cost < 10 || cost > 14 {
			return errors.New("invalid registered account")
		}
		if _, exists := a.users[username]; exists || a.nameForKey(user.key) != "" {
			return fmt.Errorf("registered account %q conflicts with OVERLOOK_USERS_FILE", username)
		}
		user.store, err = Open(filepath.Join(dataDir, "users", user.key), links)
		if err != nil {
			return fmt.Errorf("open dashboard for %s: %w", username, err)
		}
		a.users[username] = user
	}
	return rows.Err()
}

func validMemberKey(key string) bool {
	return len(key) == len("member-")+24 && strings.HasPrefix(key, "member-") && ValidUsername(key)
}

func existingRegistration(dataDir string) (*sql.DB, error) {
	if _, err := os.Lstat(filepath.Join(dataDir, registrationFile)); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return openDashboardDB(dataDir, registrationFile)
}

// RegisteredAccountNames returns the accounts enrolled through the web. A
// missing registration database is normal for existing installations.
func RegisteredAccountNames(dataDir string) ([]string, error) {
	db, err := existingRegistration(dataDir)
	if err != nil || db == nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query("SELECT username FROM registered_accounts ORDER BY username")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// ChangeRegisteredAccount changes the login and/or password of a web account
// without changing its private dashboard key. The caller must hold the data lock.
func ChangeRegisteredAccount(dataDir, previous, next, secret string) error {
	if !ValidUsername(next) || next == "owner" {
		return errJoinName
	}
	db, err := existingRegistration(dataDir)
	if err != nil {
		return err
	}
	if db == nil {
		return fmt.Errorf("unknown registered account %q", previous)
	}
	defer db.Close()
	var hash any
	if secret != "" {
		if !password.Fits(secret) {
			return errJoinSecret
		}
		hash, err = bcrypt.GenerateFromPassword([]byte(secret), 12)
		if err != nil {
			return err
		}
	}
	return db.QueryRow(`UPDATE registered_accounts SET username=?, password_hash=COALESCE(?,password_hash)
		WHERE username=? RETURNING username`, next, hash, previous).Scan(&next)
}

// RemoveRegisteredAccount revokes a web account while retaining its dashboard
// files for recovery. The caller must hold the data directory lock.
func RemoveRegisteredAccount(dataDir, username string) error {
	db, err := existingRegistration(dataDir)
	if err != nil {
		return err
	}
	if db == nil {
		return fmt.Errorf("unknown registered account %q", username)
	}
	defer db.Close()
	return db.QueryRow("DELETE FROM registered_accounts WHERE username=? RETURNING username", username).Scan(&username)
}

func (r *registration) mode(ctx context.Context) (string, error) {
	var mode string
	err := r.db.QueryRowContext(ctx, "SELECT mode FROM registration_policy WHERE id=1").Scan(&mode)
	return mode, err
}

func (r *registration) setMode(ctx context.Context, mode string) error {
	_, err := r.db.ExecContext(ctx, "UPDATE registration_policy SET mode=? WHERE id=1", mode)
	return err
}

type signupInvite struct {
	ID      int64
	Label   string
	Expires *time.Time
	Status  invitation.Status
}

func (r *registration) invites(ctx context.Context, now time.Time) ([]signupInvite, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, label, expires_at, used, revoked FROM invitations
		ORDER BY id DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var invites []signupInvite
	for rows.Next() {
		var invite signupInvite
		var expiry sql.NullInt64
		state := invitation.State{MaxUses: 1}
		if err := rows.Scan(&invite.ID, &invite.Label, &expiry, &state.Uses, &state.Revoked); err != nil {
			return nil, err
		}
		if expiry.Valid {
			date := time.Unix(expiry.Int64, 0).UTC()
			invite.Expires = &date
		}
		state.ExpiresAt = invite.Expires
		invite.Status = state.Status(now)
		invites = append(invites, invite)
	}
	return invites, rows.Err()
}

func (r *registration) invite(ctx context.Context, label string, expiry *time.Time) (string, error) {
	raw, digest := token.New()
	var deadline sql.NullInt64
	if expiry != nil {
		deadline = sql.NullInt64{Int64: expiry.Unix(), Valid: true}
	}
	var id int64
	err := r.db.QueryRowContext(ctx, `INSERT INTO invitations(token_hash,label,expires_at)
		SELECT ?,?,? FROM registration_policy WHERE id=1 AND mode<>'closed' RETURNING id`, digest, label, deadline).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errJoinClosed
	}
	return raw, err
}

func (r *registration) revoke(ctx context.Context, id int64) error {
	var revokedID int64
	return r.db.QueryRowContext(ctx, "UPDATE invitations SET revoked=1 WHERE id=? RETURNING id", id).Scan(&revokedID)
}

func (a *Accounts) joinAccount(ctx context.Context, username, secret, code string) error {
	if !ValidUsername(username) || username == "owner" {
		return errJoinName
	}
	if !password.Fits(secret) {
		return errJoinSecret
	}
	if code != "" && !tokenShape(code) {
		return errInvite
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), 12)
	if err != nil {
		return err
	}
	r := a.registration
	a.mu.Lock()
	defer a.mu.Unlock()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var mode string
	if err := tx.QueryRowContext(ctx, "SELECT mode FROM registration_policy WHERE id=1").Scan(&mode); err != nil {
		return err
	}
	if mode == joinClosed {
		return errJoinClosed
	}
	if mode == joinInvite || code != "" {
		var id int64
		err := tx.QueryRowContext(ctx, `UPDATE invitations SET used=1 WHERE token_hash=? AND used=0 AND revoked=0
			AND (expires_at IS NULL OR expires_at>?) RETURNING id`, token.Hash(code), time.Now().Unix()).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return errInvite
		}
		if err != nil {
			return err
		}
	}
	if _, exists := a.users[username]; exists {
		return errJoinName
	}
	if len(a.users) >= maxAccounts {
		return errJoinLimit
	}
	random, _ := token.New()
	key := "member-" + random[:24]
	if _, err := tx.ExecContext(ctx, "INSERT INTO registered_accounts(username,account_key,password_hash) VALUES(?,?,?)", username, key, hash); err != nil {
		return err
	}
	dir := filepath.Join(r.dataDir, "users", key)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(filepath.Join(dir, "dashboard.json"))
			_ = os.Remove(dir)
		}
	}()
	store, err := Open(dir, r.links)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	a.users[username] = account{key: key, store: store, hash: hash}
	return nil
}
