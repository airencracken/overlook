// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/clientip"
	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/password"
	"github.com/airencracken/comfylib/ratelimit"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookie = "overlook_session"
	loginCookie   = "overlook_login"
	sessionTTL    = 7 * 24 * time.Hour
	loginTTL      = 10 * time.Minute
)

var usernamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func ValidUsername(name string) bool { return usernamePattern.MatchString(name) }

type viewer struct {
	key    string
	Store  *Store
	Name   string
	Logout string
}

func (v viewer) accountKey() string {
	if v.key != "" {
		return v.key
	}
	return v.Name
}

type viewerKey struct{}

func currentViewer(r *http.Request) viewer { return r.Context().Value(viewerKey{}).(viewer) }

type account struct {
	// id is the row id of an account made on the web, and zero for one in
	// OVERLOOK_USERS_FILE.
	id    int64
	key   string
	store *Store
	hash  []byte
}

func (a account) accountKey(name string) string {
	if a.key != "" {
		return a.key
	}
	return name
}

func (a *Accounts) nameForKey(key string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.nameForKeyLocked(key)
}

// nameForKeyLocked is nameForKey for a caller that holds a.mu.
func (a *Accounts) nameForKeyLocked(key string) string {
	for name, user := range a.users {
		if user.accountKey(name) == key {
			return name
		}
	}
	return ""
}

// adminKey names the account that manages invitations and the shared page.
func (a *Accounts) adminKey() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.adminKeyLocked()
}

// adminKeyLocked is adminKey for a caller that holds a.mu.
func (a *Accounts) adminKeyLocked() string {
	if a.registration != nil {
		return a.registration.adminKey
	}
	if a.nameForKeyLocked("owner") != "" {
		return "owner"
	}
	return ""
}

type accountSession struct {
	user  string
	until time.Time
}

type Accounts struct {
	settings     *Settings
	shared       *suite.Auth
	registration *registration
	users        map[string]account
	attempts     *ratelimit.Window
	// proxies names the reverse proxies whose X-Forwarded-For is believed
	// when the sign-in, registration and request limits find the visitor.
	proxies clientip.Resolver
	// plain says where a session may go without HTTPS.
	plain    connect.PlainHTTP
	dummy    []byte
	mu       sync.RWMutex
	sessions map[string]accountSession
}

// OpenAccounts reads an operator-managed bcrypt user file. The owner account
// uses the prototype dashboard, so enabling accounts preserves existing data.
func OpenAccounts(filePath string, owner *Store, appLinks []Link) (*Accounts, error) {
	raw, _, err := readAccountFile(filePath, maxUsersFileBytes)
	if err != nil {
		return nil, err
	}
	users, err := userHashes(string(raw))
	if err != nil {
		return nil, err
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("an unused password value"), 12)
	if err != nil {
		return nil, err
	}
	a := &Accounts{
		settings: owner.settings,
		users:    make(map[string]account, len(users)), sessions: make(map[string]accountSession), dummy: dummy,
		attempts: ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 20, Interval: time.Minute, Capacity: 2048, RejectNew: true}),
	}
	for username, user := range users {
		store := owner
		if key := user.accountKey(username); key != "owner" {
			store, err = a.settings.dashboard(context.Background(), key, appLinks)
			if err != nil {
				return nil, fmt.Errorf("open dashboard for %s: %w", username, err)
			}
		}
		user.store = store
		a.users[username] = user
	}
	return a, nil
}

func userHashes(raw string) (map[string]account, error) {
	users := map[string]account{}
	keys := map[string]bool{}
	for i, row := range strings.Split(raw, "\n") {
		row = strings.TrimSpace(row)
		if row == "" || strings.HasPrefix(row, "#") {
			continue
		}
		name, rest, found := strings.Cut(row, ":")
		hash, key, hasKey := strings.Cut(rest, ":")
		if !hasKey {
			key = name
		}
		if _, duplicate := users[name]; !found || duplicate || !ValidUsername(name) ||
			!ValidUsername(key) || keys[key] || len(hash) != 60 {
			return nil, fmt.Errorf("invalid or duplicate user on line %d", i+1)
		}
		cost, err := bcrypt.Cost([]byte(hash))
		if err != nil || cost < 10 || cost > 14 {
			return nil, fmt.Errorf("use a bcrypt password hash on line %d", i+1)
		}
		users[name] = account{key: key, hash: []byte(hash)}
		keys[key] = true
	}
	if len(users) == 0 || len(users) > maxAccounts {
		return nil, errors.New("configure between 1 and 128 users")
	}
	return users, nil
}

// AllowPlainHTTP is OVERLOOK_HOME_HTTP: how far people may sign in without
// HTTPS. Call it before OpenRegistration and serving.
func (a *Accounts) AllowPlainHTTP(plain connect.PlainHTTP) { a.plain = plain }

// plainRequest reports whether r came over plain HTTP that the server allows,
// so its cookies cannot be Secure. Anything else is taken for an HTTPS proxy.
func (a *Accounts) plainRequest(r *http.Request) bool {
	return !a.proxies.ForwardedHTTPS(r) && a.plain.Allows(r.Host)
}

func (a *Accounts) setAuthCookie(w http.ResponseWriter, r *http.Request, name, path, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: path, Value: value, MaxAge: maxAge,
		HttpOnly: true, Secure: !a.plainRequest(r), SameSite: http.SameSiteLaxMode})
}

func (a *Accounts) lookup(r *http.Request) (viewer, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || len(cookie.Value) != token.Size*2 {
		return viewer{}, false
	}
	key := token.Hash(cookie.Value)
	a.mu.Lock()
	defer a.mu.Unlock()
	session, found := a.sessions[key]
	if found && !time.Now().Before(session.until) {
		delete(a.sessions, key)
		found = false
	}
	if !found {
		return viewer{}, false
	}
	user := a.users[session.user]
	return viewer{Store: user.store, Name: session.user, key: user.accountKey(session.user), Logout: token.SessionCSRF(cookie.Value, "overlook-sign-out")}, true
}

func (a *Accounts) issue(w http.ResponseWriter, r *http.Request, username string) bool {
	value, digest := token.New()
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.users[username]; !ok {
		return false
	}
	for key, session := range a.sessions {
		if !now.Before(session.until) {
			delete(a.sessions, key)
		}
	}
	if len(a.sessions) >= 4096 {
		return false
	}
	a.sessions[digest] = accountSession{username, now.Add(sessionTTL)}
	a.setAuthCookie(w, r, sessionCookie, "/", value, int(sessionTTL/time.Second))
	return true
}

var signInTemplate = template.Must(template.ParseFS(assets, "login.html"))

func (a *Accounts) signInPage(w http.ResponseWriter, r *http.Request, status int, message string) {
	csrf, _ := token.New()
	a.setAuthCookie(w, r, loginCookie, "/login", csrf, int(loginTTL/time.Second))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	joinLabel, joinPath := a.joinLink(r.Context())
	if err := signInTemplate.Execute(w, struct {
		CSRF, Message       string
		SharedSignIn        bool
		JoinLabel, JoinPath string
		Joined              bool
	}{csrf, message, a.sharedSignInEnabled(), joinLabel, joinPath, r.URL.Query().Get("joined") == "1"}); err != nil {
		slog.Warn("could not render sign-in", "error", err)
	}
}

func (a *Accounts) login(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.lookup(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.Method == http.MethodGet {
		a.signInPage(w, r, http.StatusOK, "")
		return
	}
	if !parseAccountForm(w, r) {
		return
	}
	csrf, err := r.Cookie(loginCookie)
	if err != nil || len(csrf.Value) != token.Size*2 || !token.Equal(csrf.Value, r.PostForm.Get("csrf")) {
		a.signInPage(w, r, http.StatusForbidden, "Open this page again to sign in.")
		return
	}
	host := a.clientKey(r)
	if allowed, retry := a.attempts.Allow(host); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Round(time.Second)/time.Second)+1))
		a.signInPage(w, r, http.StatusTooManyRequests, "Too many attempts. Try again in a minute.")
		return
	}
	username, secret := r.PostForm.Get("user"), r.PostForm.Get("password")
	if !password.Fits(secret) {
		a.signInPage(w, r, http.StatusUnauthorized, errSignIn.Error())
		return
	}
	id, err := a.authenticate(r.Context(), username, secret)
	if errors.Is(err, join.ErrPending) {
		// A pending account proved its password: it gets the waiting page,
		// never a session.
		a.attempts.Refund(host)
		a.setAuthCookie(w, r, loginCookie, "/login", "", -1)
		if a.registration != nil && a.registration.requests != nil && a.joinPages(r).SignedIn(w, r, id) == nil {
			return
		}
		err = errSignIn
	}
	if errors.Is(err, errSignIn) {
		a.signInPage(w, r, http.StatusUnauthorized, errSignIn.Error())
		return
	}
	if err != nil {
		slog.Error("check Overlook sign-in", "error", err)
		a.signInPage(w, r, http.StatusServiceUnavailable, "Sign-in is unavailable. Try again later.")
		return
	}
	a.attempts.Refund(host)
	if !a.issue(w, r, username) {
		a.signInPage(w, r, http.StatusServiceUnavailable, "The sign-in limit is reached. Try again later.")
		return
	}
	a.setAuthCookie(w, r, loginCookie, "/login", "", -1)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *Accounts) findAccount(username string) (account, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	user, ok := a.users[username]
	return user, ok
}

// TrustProxies sets the reverse proxies whose forwarding headers count
// when the limits find the visitor. Call it before serving. The zero Resolver,
// the default, believes no header and keys by the connecting address.
func (a *Accounts) TrustProxies(proxies clientip.Resolver) { a.proxies = proxies }

// clientKey is the visitor's key for the sign-in, registration and request
// limits: the client behind trusted proxies, grouped by clientip.NetworkKey.
func (a *Accounts) clientKey(r *http.Request) string {
	return clientip.NetworkKey(a.proxies.Client(r))
}

func parseAccountForm(w http.ResponseWriter, r *http.Request) bool {
	if !sameOrigin(r) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "Cross-site request blocked", http.StatusForbidden)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return false
	}
	return true
}

func (a *Accounts) logout(w http.ResponseWriter, r *http.Request) {
	if !parseAccountForm(w, r) {
		return
	}
	v, signedIn := a.lookup(r)
	if !signedIn || !token.Equal(v.Logout, r.PostForm.Get("csrf")) {
		http.Error(w, "Sign out from your dashboard", http.StatusForbidden)
		return
	}
	cookie, _ := r.Cookie(sessionCookie)
	a.mu.Lock()
	delete(a.sessions, token.Hash(cookie.Value))
	a.mu.Unlock()
	a.setAuthCookie(w, r, sessionCookie, "/", "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
