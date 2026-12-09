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
	db                *sql.DB
	baseURL, adminKey string
	links             []Link
	attempts          *ratelimit.Window
}

// OpenRegistration loads accounts created through the website. The operator's
// users file remains the authority for manually managed accounts and the owner.
// Like the other state stores, it runs under the service's data directory lock.
func (a *Accounts) OpenRegistration(baseURL, adminUser string, appLinks []Link) error {
	var adminKey string
	if adminUser != "" {
		admin, ok := a.findAccount(adminUser)
		if !ok {
			return errors.New("OVERLOOK_ADMIN_USER must name an account in OVERLOOK_USERS_FILE")
		}
		adminKey = admin.accountKey(adminUser)
	} else if a.nameForKey("owner") != "" {
		adminKey = "owner"
	}
	if baseURL != "" && !validSharedBaseURL(baseURL) {
		return errors.New("OVERLOOK_BASE_URL must be an HTTPS origin or an HTTP loopback origin")
	}
	if err := a.loadRegistered(context.Background(), appLinks); err != nil {
		return err
	}
	a.registration = &registration{
		db: a.settings.db, baseURL: strings.TrimRight(baseURL, "/"), adminKey: adminKey, links: appLinks,
		attempts: ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 10, Interval: 15 * time.Minute, Capacity: 2048, RejectNew: true}),
	}
	return nil
}

func (a *Accounts) loadRegistered(ctx context.Context, links []Link) error {
	members, err := registeredAccounts(ctx, a.settings.db)
	if err != nil {
		return err
	}
	for _, member := range members {
		username, user := member.username, member.account
		if _, exists := a.users[username]; exists || a.nameForKey(user.key) != "" {
			return fmt.Errorf("registered account %q conflicts with OVERLOOK_USERS_FILE", username)
		}
		user.store, err = a.settings.dashboard(ctx, user.key, links)
		if err != nil {
			return fmt.Errorf("open dashboard for %s: %w", username, err)
		}
		a.users[username] = user
	}
	return nil
}

type registeredAccount struct {
	username string
	account
}

// Close the metadata query before loading dashboards through the same connection pool.
func registeredAccounts(ctx context.Context, db *sql.DB) ([]registeredAccount, error) {
	rows, err := db.QueryContext(ctx, "SELECT username, account_key, password_hash FROM registered_accounts")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []registeredAccount
	for rows.Next() {
		var member registeredAccount
		if err := rows.Scan(&member.username, &member.key, &member.hash); err != nil {
			return nil, err
		}
		cost, err := bcrypt.Cost(member.hash)
		if !ValidUsername(member.username) || member.username == "owner" || !validMemberKey(member.key) || err != nil || cost < 10 || cost > 14 {
			return nil, errors.New("invalid registered account")
		}
		members = append(members, member)
	}
	return members, rows.Err()
}

func validMemberKey(key string) bool {
	return len(key) == len("member-")+24 && strings.HasPrefix(key, "member-") && ValidUsername(key)
}

func existingRegistration(dataDir string) (*sql.DB, error) {
	for _, name := range []string{settingsFile, registrationFile} {
		if _, err := os.Lstat(filepath.Join(dataDir, name)); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		db, err := openDashboardDB(dataDir, name)
		if err != nil || name == registrationFile {
			return db, err
		}
		var version int
		err = db.QueryRow("PRAGMA user_version").Scan(&version)
		// Every version holds the same account tables. The service upgrades
		// older versions when it next starts.
		if err == nil && version >= 1 && version <= settingsVersion {
			return db, nil
		}
		db.Close()
		if err != nil {
			return nil, err
		}
		if version != 0 {
			return nil, fmt.Errorf("unsupported settings database version %d", version)
		}
	}
	return nil, nil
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
// data for recovery. The caller must hold the data directory lock.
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
	d := initial(r.links)
	encoded, err := encodeDashboard(d)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO dashboard_documents (account_key,revision,document)
		VALUES (?,?,?)`, key, d.Revision, string(encoded)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	store := &Store{settings: a.settings, key: key, data: encoded}
	a.users[username] = account{key: key, store: store, hash: hash}
	return nil
}
