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
	"github.com/airencracken/comfylib/join"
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
	errJoinLimit  = errors.New("This Overlook has reached its account limit.")
)

type registration struct {
	accounts          *Accounts
	db                *sql.DB
	baseURL, adminKey string
	links             []Link
	attempts          *ratelimit.Window
	// requests takes requests to join; the two sets of pages serve its form
	// and waiting page over HTTPS and over allowed plain HTTP.
	requests                *join.Requests
	securePages, plainPages *join.Pages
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
	if baseURL != "" && !validSharedBaseURL(baseURL, a.plain) {
		return errors.New("OVERLOOK_BASE_URL must be an HTTPS origin or an HTTP loopback origin, or one OVERLOOK_HOME_HTTP allows")
	}
	if err := a.loadRegistered(context.Background(), appLinks); err != nil {
		return err
	}
	reg := &registration{
		accounts: a, db: a.settings.db, baseURL: strings.TrimRight(baseURL, "/"), adminKey: adminKey, links: appLinks,
		attempts: ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 10, Interval: 15 * time.Minute, Capacity: 2048, RejectNew: true}),
	}
	a.registration = reg
	return a.openJoin(context.Background(), reg, time.Now)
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

// registeredAccounts returns the members made on the web. Pending accounts
// are left out: they never join the roster until an admin approves them.
// Close the metadata query before loading dashboards through the same connection pool.
func registeredAccounts(ctx context.Context, db *sql.DB) ([]registeredAccount, error) {
	rows, err := db.QueryContext(ctx, "SELECT id, username, account_key, password_hash FROM registered_accounts WHERE join_nonce IS NULL")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []registeredAccount
	for rows.Next() {
		var member registeredAccount
		if err := rows.Scan(&member.id, &member.username, &member.key, &member.hash); err != nil {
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

// existingRegistration opens the database that holds web accounts, if any.
// members is the condition that leaves out pending accounts, or "1" for a
// database from before requests to join.
func existingRegistration(dataDir string) (db *sql.DB, members string, err error) {
	db, version, err := openExistingRegistration(dataDir)
	if err != nil || db == nil {
		return nil, "", err
	}
	if version >= 5 {
		return db, "join_nonce IS NULL", nil
	}
	return db, "1", nil
}

func openExistingRegistration(dataDir string) (*sql.DB, int, error) {
	for _, name := range []string{settingsFile, registrationFile} {
		if _, err := os.Lstat(filepath.Join(dataDir, name)); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, 0, err
		}
		db, err := openDashboardDB(dataDir, name)
		if err != nil || name == registrationFile {
			return db, 0, err
		}
		var version int
		err = db.QueryRow("PRAGMA user_version").Scan(&version)
		// Every version holds the account tables; version 5 adds pending
		// accounts to them. The service upgrades older versions when it next
		// starts.
		if err == nil && version >= 1 && version <= settingsVersion {
			return db, version, nil
		}
		db.Close()
		if err != nil {
			return nil, 0, err
		}
		if version != 0 {
			return nil, 0, fmt.Errorf("unsupported settings database version %d", version)
		}
	}
	return nil, 0, nil
}

// RegisteredAccountNames returns the accounts enrolled through the web. A
// missing registration database is normal for existing installations.
// Pending requests to join are not accounts yet and are left out.
func RegisteredAccountNames(dataDir string) ([]string, error) {
	return registeredNames(dataDir, true)
}

// ReservedAccountNames returns every username held in the database, by
// members and by pending requests to join, so the operator cannot rename an
// account onto a request.
func ReservedAccountNames(dataDir string) ([]string, error) {
	return registeredNames(dataDir, false)
}

func registeredNames(dataDir string, membersOnly bool) ([]string, error) {
	db, members, err := existingRegistration(dataDir)
	if err != nil || db == nil {
		return nil, err
	}
	defer db.Close()
	if !membersOnly {
		members = "1"
	}
	rows, err := db.Query("SELECT username FROM registered_accounts WHERE " + members + " ORDER BY username")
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
	db, members, err := existingRegistration(dataDir)
	if err != nil {
		return err
	}
	if db == nil {
		return fmt.Errorf("unknown registered account %q", previous)
	}
	defer db.Close()
	var hash any
	if secret != "" {
		if err := password.Validate(secret); err != nil {
			return err
		}
		hash, err = bcrypt.GenerateFromPassword([]byte(secret), bcryptCost)
		if err != nil {
			return err
		}
	}
	return db.QueryRow(`UPDATE registered_accounts SET username=?, password_hash=COALESCE(?,password_hash)
		WHERE username=? AND `+members+` RETURNING username`, next, hash, previous).Scan(&next)
}

// RemoveRegisteredAccount revokes a web account while retaining its dashboard
// data for recovery. The caller must hold the data directory lock.
func RemoveRegisteredAccount(dataDir, username string) error {
	db, members, err := existingRegistration(dataDir)
	if err != nil {
		return err
	}
	if db == nil {
		return fmt.Errorf("unknown registered account %q", username)
	}
	defer db.Close()
	return db.QueryRow("DELETE FROM registered_accounts WHERE username=? AND "+members+" RETURNING username", username).Scan(&username)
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

func (r *registration) invites(ctx context.Context, now time.Time, b invitation.Browse) ([]signupInvite, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, label, expires_at, used, revoked FROM invitations
		WHERE id<=? AND (NOT ? OR (revoked=0 AND used=0 AND (expires_at IS NULL OR expires_at>?)))
 ORDER BY id DESC LIMIT ?`, b.UpperID(), b.OnlyOpen, now.Unix(), invitation.PageSize+1)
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
	// The shared password rule, enforced here and not only by the form.
	if err := password.Validate(secret); err != nil {
		return err
	}
	if code != "" && !tokenShape(code) {
		return errInvite
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcryptCost)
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
	// A valid invitation always skips approval; without one, only open
	// registration makes an account at once.
	if mode != joinOpen || code != "" {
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
	// A pending request to join holds its username too.
	var held int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM registered_accounts WHERE username=?", username).Scan(&held); err != nil {
		return err
	}
	if held != 0 {
		return errJoinName
	}
	if len(a.users) >= maxAccounts {
		return errJoinLimit
	}
	random, _ := token.New()
	key := "member-" + random[:24]
	var id int64
	if err := tx.QueryRowContext(ctx, "INSERT INTO registered_accounts(username,account_key,password_hash) VALUES(?,?,?) RETURNING id", username, key, hash).Scan(&id); err != nil {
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
	store := &Store{settings: a.settings, key: key}
	store.publish(encoded)
	a.users[username] = account{id: id, key: key, store: store, hash: hash}
	return nil
}
