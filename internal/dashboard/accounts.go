// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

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
	Store  *Store
	Name   string
	Logout string
}

type viewerKey struct{}

func currentViewer(r *http.Request) viewer { return r.Context().Value(viewerKey{}).(viewer) }

type account struct {
	store *Store
	hash  []byte
}

type accountSession struct {
	user  string
	until time.Time
}

type Accounts struct {
	shared   *suite.Auth
	users    map[string]account
	attempts *ratelimit.Window
	dummy    []byte
	mu       sync.Mutex
	sessions map[string]accountSession
}

// OpenAccounts reads an operator-managed bcrypt user file. The owner account
// uses the prototype dashboard, so enabling accounts preserves existing data.
func OpenAccounts(filePath, dataDir string, owner *Store, appLinks []Link) (*Accounts, error) {
	const maxBytes = 16 << 10
	info, err := os.Lstat(filePath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxBytes {
		return nil, errors.New("the user file must be private, regular, and under 16 KiB")
	}
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBytes {
		return nil, errors.New("the user file exceeds 16 KiB")
	}
	hashes, err := userHashes(string(raw))
	if err != nil {
		return nil, err
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("an unused password value"), 12)
	if err != nil {
		return nil, err
	}
	a := &Accounts{
		users: make(map[string]account, len(hashes)), sessions: make(map[string]accountSession), dummy: dummy,
		attempts: ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 20, Interval: time.Minute, Capacity: 2048, RejectNew: true}),
	}
	for username, hash := range hashes {
		store := owner
		if username != "owner" {
			store, err = Open(filepath.Join(dataDir, "users", username), appLinks)
			if err != nil {
				return nil, fmt.Errorf("open dashboard for %s: %w", username, err)
			}
		}
		a.users[username] = account{store: store, hash: hash}
	}
	return a, nil
}

func userHashes(raw string) (map[string][]byte, error) {
	hashes := make(map[string][]byte)
	for i, row := range strings.Split(raw, "\n") {
		row = strings.TrimSpace(row)
		if row == "" || strings.HasPrefix(row, "#") {
			continue
		}
		name, hash, found := strings.Cut(row, ":")
		if !found || !ValidUsername(name) || hashes[name] != nil || len(hash) != 60 {
			return nil, fmt.Errorf("invalid or duplicate user on line %d", i+1)
		}
		cost, err := bcrypt.Cost([]byte(hash))
		if err != nil || cost < 10 || cost > 14 {
			return nil, fmt.Errorf("use a bcrypt password hash on line %d", i+1)
		}
		hashes[name] = []byte(hash)
	}
	if len(hashes) == 0 || len(hashes) > 128 {
		return nil, errors.New("configure between 1 and 128 users")
	}
	return hashes, nil
}

func setAuthCookie(w http.ResponseWriter, r *http.Request, name, path, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: path, Value: value, MaxAge: maxAge,
		HttpOnly: true, Secure: r.TLS != nil || !Loopback(r.Host), SameSite: http.SameSiteLaxMode})
}

func (a *Accounts) lookup(r *http.Request) (viewer, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || len(cookie.Value) != token.Size*2 {
		return viewer{}, false
	}
	key := token.Hash(cookie.Value)
	a.mu.Lock()
	session, found := a.sessions[key]
	if found && !time.Now().Before(session.until) {
		delete(a.sessions, key)
		found = false
	}
	a.mu.Unlock()
	if !found {
		return viewer{}, false
	}
	return viewer{Store: a.users[session.user].store, Name: session.user, Logout: token.SessionCSRF(cookie.Value, "overlook-sign-out")}, true
}

func (a *Accounts) issue(w http.ResponseWriter, r *http.Request, username string) bool {
	value, digest := token.New()
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, session := range a.sessions {
		if !now.Before(session.until) {
			delete(a.sessions, key)
		}
	}
	if len(a.sessions) >= 4096 {
		return false
	}
	a.sessions[digest] = accountSession{username, now.Add(sessionTTL)}
	setAuthCookie(w, r, sessionCookie, "/", value, int(sessionTTL/time.Second))
	return true
}

var signInTemplate = template.Must(template.ParseFS(assets, "login.html"))

func (a *Accounts) signInPage(w http.ResponseWriter, r *http.Request, status int, message string) {
	csrf, _ := token.New()
	setAuthCookie(w, r, loginCookie, "/login", csrf, int(loginTTL/time.Second))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := signInTemplate.Execute(w, struct {
		CSRF, Message string
		SharedSignIn  bool
	}{csrf, message, a.sharedSignInEnabled()}); err != nil {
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
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if allowed, retry := a.attempts.Allow(host); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Round(time.Second)/time.Second)+1))
		a.signInPage(w, r, http.StatusTooManyRequests, "Too many attempts. Try again in a minute.")
		return
	}
	username, secret := r.PostForm.Get("user"), r.PostForm.Get("password")
	user, exists := a.users[username]
	hash := a.dummy
	if exists {
		hash = user.hash
	}
	if !password.Fits(secret) || bcrypt.CompareHashAndPassword(hash, []byte(secret)) != nil || !exists {
		a.signInPage(w, r, http.StatusUnauthorized, "The username or password was incorrect.")
		return
	}
	a.attempts.Refund(host)
	if !a.issue(w, r, username) {
		a.signInPage(w, r, http.StatusServiceUnavailable, "The sign-in limit is reached. Try again later.")
		return
	}
	setAuthCookie(w, r, loginCookie, "/login", "", -1)
	http.Redirect(w, r, "/", http.StatusSeeOther)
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
	setAuthCookie(w, r, sessionCookie, "/", "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
