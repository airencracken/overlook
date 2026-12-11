// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/airencracken/comfylib/clientip"
	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
	"golang.org/x/crypto/bcrypt"
)

// Requests to join keep the pending state on registered_accounts. A pending
// account never enters Accounts.users, so no session, terminal token, SSH key,
// shared sign-in or dashboard can name it. Approval adds it there.

const (
	joinRequests = "requests"
	askPrefix    = "/ask"
	// bcryptCost is the cost of every password Overlook hashes.
	bcryptCost = 12
)

// operatorApprover is the approver id join sees for an account in
// OVERLOOK_USERS_FILE, which has no row id. Only the admin, always such an
// account, approves requests. No row will reach this id.
const operatorApprover int64 = math.MaxInt64

//nolint:staticcheck // ST1005: user-facing sentences.
var (
	errJoinConflict = errors.New("That username now belongs to another account. Decline the request.")
	errNoApprover   = errors.New("join: the approver is not an account")
)

// joinStore implements join.Store on registered_accounts. Create and Approve
// hold Accounts.mu, so usernames stay unique across the users file and the
// database and the in-memory roster matches what was committed.
type joinStore struct {
	a *Accounts
}

var _ join.Store = joinStore{}

func (s joinStore) db() *sql.DB { return s.a.settings.db }

func (s joinStore) Create(ctx context.Context, account join.NewAccount, limit int) (join.Request, error) {
	if !account.Identity.IsZero() || len(account.PasswordHash) != 60 || !join.ValidNonce(account.Nonce) {
		return join.Request{}, fmt.Errorf("overlook makes password requests only: %w", join.ErrConfig)
	}
	requested := account.Requested.UTC().Truncate(time.Second)
	random, _ := token.New()
	key := "member-" + random[:24]
	s.a.mu.Lock()
	defer s.a.mu.Unlock()
	tx, err := s.db().BeginTx(ctx, nil)
	if err != nil {
		return join.Request{}, err
	}
	defer func() { _ = tx.Rollback() }()
	// Take the write lock first, so concurrent writers wait here rather than
	// fail on upgrading a read lock.
	if _, err := tx.ExecContext(ctx, "UPDATE registration_policy SET id=id WHERE id=1"); err != nil {
		return join.Request{}, err
	}
	var waiting int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM registered_accounts
		WHERE join_nonce IS NOT NULL AND join_requested_at > ?`, requested.Add(-join.Lifetime).Unix()).Scan(&waiting); err != nil {
		return join.Request{}, err
	}
	if waiting >= limit {
		return join.Request{}, join.ErrPaused
	}
	if _, member := s.a.users[account.Username]; member || account.Username == "owner" {
		return join.Request{}, join.ErrTaken
	}
	var held int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM registered_accounts WHERE username=?", account.Username).Scan(&held); err != nil {
		return join.Request{}, err
	}
	if held != 0 {
		return join.Request{}, join.ErrTaken
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO registered_accounts
		(username,account_key,password_hash,join_nonce,join_requested_at,join_message,join_via)
		VALUES (?,?,?,?,?,?,?) RETURNING id`, account.Username, key, []byte(account.PasswordHash), account.Nonce,
		requested.Unix(), account.Message, account.Via).Scan(&id); err != nil {
		return join.Request{}, err
	}
	if err := tx.Commit(); err != nil {
		return join.Request{}, err
	}
	return join.Request{ID: id, Username: account.Username, Message: account.Message, Via: account.Via,
		Requested: requested, Nonce: account.Nonce, State: join.Pending}, nil
}

// joinRow is a registered account as the join columns hold it.
type joinRow struct {
	request  join.Request
	approver string
}

const joinColumns = `id, username, join_nonce, join_requested_at, join_message, join_via, join_approved_at, join_approved_by`

func scanJoinRow(scan func(...any) error) (joinRow, error) {
	var row joinRow
	var nonce, approver sql.NullString
	var requested, approved sql.NullInt64
	r := &row.request
	if err := scan(&r.ID, &r.Username, &nonce, &requested, &r.Message, &r.Via, &approved, &approver); err != nil {
		return joinRow{}, err
	}
	r.State = join.Member
	if nonce.Valid {
		r.State, r.Nonce = join.Pending, nonce.String
	}
	if requested.Valid && (nonce.Valid || approved.Valid) {
		r.Requested = time.Unix(requested.Int64, 0).UTC()
	}
	if approved.Valid && !nonce.Valid {
		r.Approved = time.Unix(approved.Int64, 0).UTC()
		row.approver = approver.String
	}
	if !r.Requested.IsZero() || r.State == join.Pending {
		return row, nil
	}
	// A member who did not join by request has no record.
	r.Message, r.Via = "", ""
	return row, nil
}

// approverID returns the id join sees for the account key that approved a
// request, or zero when that account is gone.
func (s joinStore) approverID(ctx context.Context, key string) (int64, error) {
	if key == "" {
		return 0, nil
	}
	var id int64
	err := s.db().QueryRowContext(ctx, "SELECT id FROM registered_accounts WHERE account_key=? AND join_nonce IS NULL", key).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if s.a.nameForKey(key) != "" {
		return operatorApprover, nil
	}
	return 0, nil
}

func (s joinStore) Lookup(ctx context.Context, id int64) (join.Request, error) {
	row, err := scanJoinRow(s.db().QueryRowContext(ctx, "SELECT "+joinColumns+" FROM registered_accounts WHERE id=?", id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return join.Request{}, join.ErrNotFound
	}
	if err != nil {
		return join.Request{}, err
	}
	if row.request.JoinedByRequest() {
		if row.request.Approver, err = s.approverID(ctx, row.approver); err != nil {
			return join.Request{}, err
		}
	}
	return row.request, nil
}

func (s joinStore) List(ctx context.Context, since time.Time) ([]join.Request, error) {
	rows, err := s.db().QueryContext(ctx, "SELECT "+joinColumns+` FROM registered_accounts
		WHERE join_nonce IS NOT NULL AND join_requested_at > ? ORDER BY join_requested_at, id`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []join.Request
	for rows.Next() {
		row, err := scanJoinRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		list = append(list, row.request)
	}
	return list, rows.Err()
}

func (s joinStore) Count(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := s.db().QueryRowContext(ctx, `SELECT count(*) FROM registered_accounts
		WHERE join_nonce IS NOT NULL AND join_requested_at > ?`, since.Unix()).Scan(&n)
	return n, err
}

// Approve makes a pending account a member and adds it to the roster with a
// new dashboard, in one transaction. It refuses when Overlook is at its
// account limit, or when the users file now holds the username.
func (s joinStore) Approve(ctx context.Context, key join.Key, approver int64, at, since time.Time) (bool, error) {
	if !join.ValidNonce(key.Nonce) {
		return false, nil
	}
	s.a.mu.Lock()
	defer s.a.mu.Unlock()
	approverKey := ""
	if approver == operatorApprover {
		approverKey = s.a.adminKeyLocked()
	} else {
		err := s.db().QueryRowContext(ctx, "SELECT account_key FROM registered_accounts WHERE id=? AND join_nonce IS NULL", approver).Scan(&approverKey)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	if approverKey == "" {
		return false, errNoApprover
	}
	tx, err := s.db().BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var username, accountKey string
	var hash []byte
	err = tx.QueryRowContext(ctx, `UPDATE registered_accounts SET join_nonce=NULL, join_approved_by=?, join_approved_at=?
		WHERE id=? AND join_nonce=? AND join_requested_at > ? RETURNING username, account_key, password_hash`,
		approverKey, at.Unix(), key.ID, key.Nonce, since.Unix()).Scan(&username, &accountKey, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, taken := s.a.users[username]; taken || s.a.nameForKeyLocked(accountKey) != "" {
		return false, errJoinConflict
	}
	if len(s.a.users) >= maxAccounts {
		return false, errJoinLimit
	}
	var links []Link
	if s.a.registration != nil {
		links = s.a.registration.links
	}
	d := initial(links)
	encoded, err := encodeDashboard(d)
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO dashboard_documents (account_key,revision,document)
		VALUES (?,?,?)`, accountKey, d.Revision, string(encoded)); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	store := &Store{settings: s.a.settings, key: accountKey}
	store.publish(encoded)
	s.a.users[username] = account{id: key.ID, key: accountKey, store: store, hash: hash}
	return true, nil
}

func (s joinStore) Remove(ctx context.Context, key join.Key) (bool, error) {
	if !join.ValidNonce(key.Nonce) {
		return false, nil
	}
	result, err := s.db().ExecContext(ctx, "DELETE FROM registered_accounts WHERE id=? AND join_nonce=?", key.ID, key.Nonce)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s joinStore) Expire(ctx context.Context, before time.Time) (int, error) {
	result, err := s.db().ExecContext(ctx, "DELETE FROM registered_accounts WHERE join_nonce IS NOT NULL AND join_requested_at <= ?", before.Unix())
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	return int(n), err
}

// joinedByRequest returns the members who joined by request, newest first,
// with the name of the account that approved each, or "" when it is gone.
func (s joinStore) joinedByRequest(ctx context.Context) ([]join.Record, error) {
	rows, err := s.db().QueryContext(ctx, "SELECT "+joinColumns+` FROM registered_accounts
		WHERE join_nonce IS NULL AND join_approved_at IS NOT NULL ORDER BY join_approved_at DESC, id DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	var joined []joinRow
	for rows.Next() {
		row, err := scanJoinRow(rows.Scan)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		joined = append(joined, row)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	records := make([]join.Record, 0, len(joined))
	for _, row := range joined {
		if row.request.Approver, err = s.approverID(ctx, row.approver); err != nil {
			return nil, err
		}
		name := ""
		if row.request.Approver != 0 {
			name = s.a.nameForKey(row.approver)
		}
		records = append(records, join.Record{Request: row.request, Approver: name})
	}
	return records, nil
}

// authenticate checks a username and password for the sign-in form. It
// returns join.ErrPending, with the account's id, for a pending account
// whose password matched, and errSignIn for anything else that fails. Every
// failure costs one bcrypt comparison.
func (a *Accounts) authenticate(ctx context.Context, username, secret string) (int64, error) {
	user, member := a.findAccount(username)
	hash, pending := a.dummy, int64(0)
	if member {
		hash = user.hash
	} else if a.registration != nil {
		var stored []byte
		err := a.settings.db.QueryRowContext(ctx, `SELECT id, password_hash FROM registered_accounts
			WHERE username=? AND join_nonce IS NOT NULL`, username).Scan(&pending, &stored)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if err == nil {
			hash = stored
		}
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(secret)) != nil {
		return 0, errSignIn
	}
	switch {
	case member:
		return user.id, nil
	case pending > 0:
		return pending, join.ErrPending
	}
	return 0, errSignIn
}

var errSignIn = errors.New( //nolint:staticcheck // ST1005: user-facing sentence.
	"The username or password was incorrect.")

func joinMode(mode string) join.Mode {
	switch mode {
	case joinOpen:
		return join.ModeOpen
	case joinRequests:
		return join.ModeRequests
	case joinInvite:
		return join.ModeInviteOnly
	}
	return join.ModeClosed
}

// joinLimits reads the admin's limits.
func (r *registration) joinLimits(ctx context.Context) (join.Limits, error) {
	var l join.Limits
	err := r.db.QueryRowContext(ctx, "SELECT join_waiting, join_per_hour FROM registration_policy WHERE id=1").Scan(&l.Waiting, &l.PerHour)
	return l, err
}

func (r *registration) setJoinLimits(ctx context.Context, l join.Limits) error {
	if !l.Valid() {
		return join.ErrLimits
	}
	_, err := r.db.ExecContext(ctx, "UPDATE registration_policy SET join_waiting=?, join_per_hour=? WHERE id=1", l.Waiting, l.PerHour)
	return err
}

func validJoinUsername(name string) error {
	if !ValidUsername(name) || name == "owner" {
		return errJoinName
	}
	return nil
}

func hashPassword(secret string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcryptCost)
	return string(hash), err
}

func joinRateKey(r *http.Request) string {
	host := accountClientHost(r)
	if addr, err := netip.ParseAddr(host); err == nil {
		return clientip.NetworkKey(addr)
	}
	return host
}

var joinPageTemplate = template.Must(template.ParseFS(assets, "ask.html"))

func joinLayout(w http.ResponseWriter, r *http.Request, status int, title string, content template.HTML) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	_ = joinPageTemplate.Execute(w, struct {
		Title   string
		Content template.HTML
		Palette template.HTMLAttr
	}{title, content, ui.PaletteAttrs(ui.Sage)})
}

// openJoin connects requests to join to the registration settings. It makes
// two sets of pages, for HTTPS and for plain loopback HTTP, so the request
// cookies follow the same Secure rule as Overlook's own.
func (a *Accounts) openJoin(ctx context.Context, r *registration, now func() time.Time) error {
	var secret []byte
	if err := r.db.QueryRowContext(ctx, "SELECT join_secret FROM registration_policy WHERE id=1").Scan(&secret); err != nil {
		return fmt.Errorf("read the join secret: %w", err)
	}
	requests, err := join.New(join.Config{
		Store: joinStore{a: a},
		Mode: func(ctx context.Context) (join.Mode, error) {
			mode, err := r.mode(ctx)
			return joinMode(mode), err
		},
		Hash:     hashPassword,
		Username: validJoinUsername,
		Secret:   secret,
		Limits:   r.joinLimits,
		Taken:    errJoinName.Error(),
		Now:      now,
	})
	if err != nil {
		return err
	}
	pages := func(secure bool) (*join.Pages, error) {
		return requests.Pages(join.PagesConfig{
			Prefix: askPrefix, SignIn: "/login", Cookie: "overlook", Secure: secure,
			RateKey: joinRateKey, Site: "Overlook",
			UsernameHint: "Start with a lowercase letter. Use up to 32 lowercase letters, numbers, hyphens or underscores.",
			Layout:       joinLayout,
		})
	}
	if r.securePages, err = pages(true); err != nil {
		return err
	}
	if r.plainPages, err = pages(false); err != nil {
		return err
	}
	r.requests = requests
	_, err = requests.Expire(ctx)
	return err
}

// pages returns the join pages for the request's scheme, by the rule
// setAuthCookie uses.
func (r *registration) pages(req *http.Request) *join.Pages {
	if req.TLS != nil || !Loopback(req.Host) {
		return r.securePages
	}
	return r.plainPages
}

// redirectPending sends a browser with a waiting ticket to the waiting page.
func (a *Accounts) redirectPending(w http.ResponseWriter, r *http.Request) bool {
	return a.registration != nil && a.registration.requests != nil && a.registration.pages(r).RedirectPending(w, r)
}

// joinBadge is the count of waiting requests for the admin's menu.
func (a *Accounts) joinBadge(ctx context.Context) template.HTML {
	if a == nil || a.registration == nil || a.registration.requests == nil {
		return ""
	}
	n, err := a.registration.requests.Count(ctx)
	if err != nil {
		return ""
	}
	return join.Badge(n)
}

// askPath reports whether a path belongs to the join pages.
func askPath(path string) bool { return path == askPrefix || strings.HasPrefix(path, askPrefix+"/") }

// ask serves the request form and the waiting page. A signed-in member has
// nothing to ask for.
func (a *Accounts) ask(w http.ResponseWriter, r *http.Request) {
	// The form posts back to Overlook; keep the Origin on it.
	w.Header().Set("Referrer-Policy", "strict-origin")
	if _, ok := a.lookup(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	a.registration.pages(r).ServeHTTP(w, r)
}
