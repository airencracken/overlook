// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"database/sql"
	"errors"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/quick"
	"time"

	"github.com/airencracken/comfylib/clientip"
	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/join/jointest"
	"github.com/airencracken/comfylib/ratelimit"
	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/bcrypt"
)

// testClock is a clock the join tests move by hand.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// joinFixture is a named-accounts Overlook with its admin "marcus", whose
// account key is "owner", in OVERLOOK_USERS_FILE.
type joinFixture struct {
	accounts *Accounts
	owner    *Store
	dir      string
	clock    *testClock
	terminal *TerminalAccess
	handler  http.Handler
}

const joinAdminPassword = "fixture admin password"

func newJoinFixture(t *testing.T) *joinFixture {
	t.Helper()
	dir := t.TempDir()
	owner := terminalStoreIn(t, dir, "private owner note")
	hash, err := bcrypt.GenerateFromPassword([]byte(joinAdminPassword), 10)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "users-file")
	if err := os.WriteFile(file, []byte("marcus:"+string(hash)+":owner\n"), 0600); err != nil {
		t.Fatal(err)
	}
	accounts, err := OpenAccounts(file, owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.OpenRegistration(registrationOrigin, "", nil); err != nil {
		t.Fatal(err)
	}
	f := &joinFixture{accounts: accounts, owner: owner, dir: dir, clock: &testClock{now: time.Now().UTC().Truncate(time.Second)}}
	if err := accounts.openJoin(t.Context(), accounts.registration, f.clock.Now); err != nil {
		t.Fatal(err)
	}
	f.terminal, err = OpenTerminalAccess(t.Context(), dir, "", accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.terminal.Close() })
	shared, err := owner.settings.SharedPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.handler = NewService(owner, Config{Accounts: accounts, Terminal: f.terminal, Shared: shared})
	return f
}

func (f *joinFixture) setMode(t *testing.T, mode string) {
	t.Helper()
	if err := f.accounts.registration.setMode(t.Context(), mode); err != nil {
		t.Fatal(err)
	}
}

func (f *joinFixture) requests() *join.Requests { return f.accounts.registration.requests }

// submit makes a request to join directly, past the form.
func (f *joinFixture) submit(t *testing.T, username string) join.Request {
	t.Helper()
	r, err := f.requests().Submit(t.Context(), join.Submission{Username: username, Password: jointest.Password, Confirm: jointest.Password, Message: "Hello from " + username})
	if err != nil {
		t.Fatalf("Submit %s: %v", username, err)
	}
	return r
}

// browser is a cookie-keeping client for the join tests.
type joinBrowser struct {
	t       *testing.T
	h       http.Handler
	origin  string
	cookies map[string]*http.Cookie
}

func (f *joinFixture) browser(t *testing.T) *joinBrowser {
	return &joinBrowser{t: t, h: f.handler, origin: registrationOrigin, cookies: map[string]*http.Cookie{}}
}

func (b *joinBrowser) do(method, path string, form url.Values, headers ...string) *httptest.ResponseRecorder {
	b.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, b.origin+path, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", b.origin)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	for _, c := range b.cookies {
		r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return w
}

// signIn posts the real sign-in form and returns the response.
func (b *joinBrowser) signIn(username, secret string) *httptest.ResponseRecorder {
	b.t.Helper()
	page := b.do(http.MethodGet, "/login", nil)
	if page.Code != http.StatusOK {
		b.t.Fatalf("GET /login = %d", page.Code)
	}
	return b.do(http.MethodPost, "/login", url.Values{"csrf": {b.cookies[loginCookie].Value}, "user": {username}, "password": {secret}})
}

// ask fills in the request form.
func (b *joinBrowser) ask(username, secret, confirm, message string) *httptest.ResponseRecorder {
	b.t.Helper()
	page := b.do(http.MethodGet, askPrefix, nil)
	if page.Code != http.StatusOK {
		b.t.Fatalf("GET %s = %d:\n%s", askPrefix, page.Code, page.Body)
	}
	return b.do(http.MethodPost, askPrefix, url.Values{join.CSRFField: {csrfField(b.t, page.Body.String(), join.CSRFField)},
		"username": {username}, "password": {secret}, "confirm": {confirm}, "message": {message}})
}

func csrfField(t *testing.T, body, name string) string {
	t.Helper()
	_, after, ok := strings.Cut(body, `name="`+name+`" value="`)
	value, _, _ := strings.Cut(after, `"`)
	if !ok || value == "" {
		t.Fatalf("no %s field on the page:\n%s", name, body)
	}
	return value
}

// addTestMember inserts a web member with a cheap password hash and adds it
// to the roster, as loading it at startup would.
func addTestMember(t *testing.T, a *Accounts, username, secret string) int64 {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	random, _ := token.New()
	key := "member-" + random[:24]
	var id int64
	if err := a.settings.db.QueryRow("INSERT INTO registered_accounts(username,account_key,password_hash) VALUES(?,?,?) RETURNING id",
		username, key, hash).Scan(&id); err != nil {
		t.Fatal(err)
	}
	store, err := a.settings.dashboard(t.Context(), key, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.users[username] = account{id: id, key: key, store: store, hash: hash}
	a.mu.Unlock()
	return id
}

func privilegedAccount(t *testing.T, a *Accounts, id int64) bool {
	t.Helper()
	var key string
	err := a.settings.db.QueryRow("SELECT account_key FROM registered_accounts WHERE id=?", id).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return key == a.adminKey()
}

func TestJoinStoreContract(t *testing.T) {
	jointest.CheckStore(t, jointest.StoreSetup{
		Open: func(t *testing.T) (join.Store, int64) {
			f := newJoinFixture(t)
			return joinStore{a: f.accounts}, addTestMember(t, f.accounts, jointest.Existing, jointest.ExistingPassword)
		},
		Hash: func(secret string) (string, error) {
			hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.MinCost)
			return string(hash), err
		},
		Authenticate: func(t *testing.T, s join.Store, username, secret string) (int64, error) {
			return s.(joinStore).a.authenticate(t.Context(), username, secret)
		},
		Privileged: func(t *testing.T, s join.Store, id int64) bool {
			return privilegedAccount(t, s.(joinStore).a, id)
		},
	})
}

func TestJoinRoutesContract(t *testing.T) {
	f := newJoinFixture(t)
	addTestMember(t, f.accounts, "existingmember", "existing member password")
	jointest.CheckRoutes(t, jointest.RoutesSetup{
		Handler: f.handler, Requests: f.requests(), Pages: f.accounts.registration.securePages,
		Open: func(t *testing.T) {
			f.setMode(t, joinRequests)
			// Every request in the check comes from one address.
			if err := f.accounts.registration.setJoinLimits(t.Context(), join.Limits{Waiting: 50, PerHour: 60}); err != nil {
				t.Fatal(err)
			}
		},
		SignIn: func(t *testing.T, username, secret string) []*http.Cookie {
			b := f.browser(t)
			res := b.signIn(username, secret)
			return res.Result().Cookies()
		},
		MemberRoutes: memberRoutes,
		APIRoutes:    apiRoutes,
		APICredential: func(t *testing.T, id int64) func(*http.Request) {
			return plantTerminalToken(t, f, id)
		},
		Owner:      operatorApprover,
		Privileged: func(t *testing.T, id int64) bool { return privilegedAccount(t, f.accounts, id) },
		Advance:    func(t *testing.T, d time.Duration) { f.clock.Advance(d) },
		Forbidden:  []string{"private owner note", "existingmember", "marcus"},
	})
}

// memberRoutes are the pages a signed-in member opens. The first answers 200.
var memberRoutes = []string{"/", "/settings/terminal", "/settings/calendars", "/settings/imvault",
	"/settings/folkweave", "/settings/songstead", "/settings/witmoot", "/settings/invitations", "/search?q=lake"}

// apiRoutes carry dashboard, widget, household page and app data.
var apiRoutes = []jointest.Route{
	{Method: "GET", Path: "/api/dashboard"}, {Method: "PUT", Path: "/api/dashboard"}, {Method: "GET", Path: "/api/export"},
	{Method: "GET", Path: "/api/pages/home/template"}, {Method: "GET", Path: "/api/feeds/x"}, {Method: "GET", Path: "/api/headlines/x"},
	{Method: "GET", Path: "/api/agenda/x"}, {Method: "GET", Path: "/api/tidings/x"}, {Method: "GET", Path: "/api/imvault/x"},
	{Method: "GET", Path: "/api/imvault/x/tiles/0"}, {Method: "GET", Path: "/api/folkweave/x"}, {Method: "GET", Path: "/api/folkweave/x/photos/0"},
	{Method: "GET", Path: "/api/songstead/x"}, {Method: "GET", Path: "/api/witmoot/x"}, {Method: "GET", Path: "/api/app-health/x"},
	{Method: "GET", Path: "/api/weather/x"}, {Method: "GET", Path: "/api/places?q=oslo"}, {Method: "GET", Path: "/api/tasks/x"}, {Method: "GET", Path: "/api/for-you/tidings"},
	{Method: "GET", Path: "/api/search/photos/abc/0123456789abcdef"},
	{Method: "GET", Path: "/api/shared-page"}, {Method: "GET", Path: "/api/shared-page/export"}, {Method: "PUT", Path: "/api/shared-page/settings"},
	{Method: "GET", Path: "/terminal"}, {Method: "GET", Path: "/terminal/pages/home"}, {Method: "GET", Path: "/terminal/widgets/x"},
}

// memberForms are settings forms; a pending account posting them is sent to
// the waiting page with nothing changed.
var memberForms = []string{"/settings/terminal/create", "/settings/calendars/add", "/settings/imvault/connect",
	"/settings/invitations/create", "/settings/invitations/mode", "/settings/invitations/requests", "/settings/invitations/limits", "/logout"}

// plantTerminalToken stores a terminal token for an account by its row id,
// past the settings page, and returns what presents it.
func plantTerminalToken(t *testing.T, f *joinFixture, id int64) func(*http.Request) {
	t.Helper()
	var key string
	if err := f.accounts.settings.db.QueryRow("SELECT account_key FROM registered_accounts WHERE id=?", id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	secret, digest := token.New()
	if _, err := f.terminal.db.Exec("INSERT INTO terminal_credentials(username,kind,label,value,created) VALUES(?,?,?,?,?)",
		key, "token", "Planted", digest, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	return func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set("User-Agent", "curl/8.0")
	}
}

func TestJoinPendingAccountReachesNothing(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	b := f.browser(t)
	if w := b.ask("pending", jointest.Password, jointest.Password, "Let me in"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != askPrefix+"/waiting" {
		t.Fatalf("asking = %d to %q:\n%s", w.Code, w.Header().Get("Location"), w.Body)
	}
	list, err := f.requests().List(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %v, %v", list, err)
	}
	credential := plantTerminalToken(t, f, list[0].ID)
	for _, path := range memberRoutes {
		if w := b.do(http.MethodGet, path, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != askPrefix+"/waiting" {
			t.Errorf("GET %s = %d to %q, want the waiting page", path, w.Code, w.Header().Get("Location"))
		}
	}
	for _, route := range apiRoutes {
		for _, headers := range [][]string{nil, {"User-Agent", "curl/8.0", "Authorization", ""}} {
			r := httptest.NewRequest(route.Method, registrationOrigin+route.Path, nil)
			for _, c := range b.cookies {
				r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
			}
			if headers != nil {
				credential(r)
			}
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
				t.Errorf("%s %s (token %v) = %d, want 401 or 403", route.Method, route.Path, headers != nil, w.Code)
			}
			if strings.Contains(w.Body.String(), "private owner note") {
				t.Errorf("%s %s leaked the owner's dashboard", route.Method, route.Path)
			}
		}
	}
	for _, path := range memberForms {
		w := b.do(http.MethodPost, path, url.Values{"mode": {"open"}, "label": {"x"}})
		if path == "/logout" {
			if w.Code != http.StatusForbidden {
				t.Errorf("POST /logout = %d, want 403", w.Code)
			}
			continue
		}
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != askPrefix+"/waiting" {
			t.Errorf("POST %s = %d to %q, want the waiting page", path, w.Code, w.Header().Get("Location"))
		}
	}
	if mode, err := f.accounts.registration.mode(t.Context()); err != nil || mode != joinRequests {
		t.Fatalf("a pending account changed the mode to %q, %v", mode, err)
	}
	// The pending account never reaches the roster, so nothing that names an
	// account can name it.
	if _, ok := f.accounts.findAccount("pending"); ok {
		t.Fatal("a pending account joined the roster")
	}
	if f.accounts.nameForKey(memberKey(t, f, list[0].ID)) != "" {
		t.Fatal("a pending account's key names an account")
	}
	if v, ok := f.handler.(*Service).accountViewer("pending"); ok || v.Store != nil {
		t.Fatal("a pending account has a terminal or SSH viewer")
	}
	var dashboards int
	if err := f.accounts.settings.db.QueryRow("SELECT count(*) FROM dashboard_documents WHERE account_key=?", memberKey(t, f, list[0].ID)).Scan(&dashboards); err != nil || dashboards != 0 {
		t.Fatalf("a pending account has %d dashboards, %v", dashboards, err)
	}
	if names, err := RegisteredAccountNames(f.dir); err != nil || len(names) != 0 {
		t.Fatalf("a pending account is listed as a member: %v, %v", names, err)
	}
	if names, err := ReservedAccountNames(f.dir); err != nil || strings.Join(names, ",") != "pending" {
		t.Fatalf("a pending account must hold its name: %v, %v", names, err)
	}
	// Signing in with the password shows the waiting page, never a session.
	again := f.browser(t)
	res := again.signIn("pending", jointest.Password)
	if res.Code != http.StatusSeeOther || res.Header().Get("Location") != askPrefix+"/waiting" {
		t.Fatalf("signing in = %d to %q", res.Code, res.Header().Get("Location"))
	}
	if _, ok := again.cookies[sessionCookie]; ok {
		t.Fatal("a pending account got a session")
	}
	if w := again.do(http.MethodGet, askPrefix+"/waiting", nil); !strings.Contains(w.Body.String(), "waiting for an owner to approve it") || !strings.Contains(w.Body.String(), "Let me in") {
		t.Fatalf("the waiting page after signing in:\n%s", w.Body)
	}
	// A wrong password says only what any wrong password says.
	if res := f.browser(t).signIn("pending", "a wrong password 1"); res.Code != http.StatusUnauthorized || strings.Contains(res.Body.String(), "waiting") {
		t.Fatalf("a wrong password = %d:\n%s", res.Code, res.Body)
	}
}

func memberKey(t *testing.T, f *joinFixture, id int64) string {
	t.Helper()
	var key string
	if err := f.accounts.settings.db.QueryRow("SELECT account_key FROM registered_accounts WHERE id=?", id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}

// adminPage signs the admin in and returns the browser and the page's CSRF.
func (f *joinFixture) admin(t *testing.T) (*joinBrowser, string) {
	t.Helper()
	b := f.browser(t)
	if w := b.signIn("marcus", joinAdminPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("the admin could not sign in: %d", w.Code)
	}
	return b, token.SessionCSRF(b.cookies[sessionCookie].Value, "overlook-invitations")
}

func TestJoinAdminQueueApprovesAndDeclines(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	admin, csrf := f.admin(t)
	alex := f.submit(t, "alex")
	sam := f.submit(t, "sam")
	home := admin.do(http.MethodGet, "/", nil)
	if !strings.Contains(home.Body.String(), `class="comfy-join-badge" title="2 requests to join"`) {
		t.Fatalf("the admin's menu has no badge:\n%s", home.Body)
	}
	page := admin.do(http.MethodGet, "/settings/invitations", nil)
	body := page.Body.String()
	for _, want := range []string{"Requests to join", "alex", "Hello from sam", `value="` + join.RequestField(alex.Key()) + `"`,
		`name="waiting_limit"`, `value="requests" selected`, "2 requests to join"} {
		if !strings.Contains(body, want) {
			t.Errorf("the admin page lacks %q", want)
		}
	}
	decide := func(form url.Values) *httptest.ResponseRecorder {
		return admin.do(http.MethodPost, "/settings/invitations/requests", form)
	}
	if w := decide(url.Values{"request": {join.RequestField(alex.Key())}, "decision": {"approve"}}); w.Code != http.StatusForbidden {
		t.Fatalf("a decision without CSRF = %d", w.Code)
	}
	if w := decide(url.Values{"csrf": {csrf}, "request": {join.RequestField(join.Key{ID: alex.ID, Nonce: sam.Nonce})}, "decision": {"approve"}}); w.Code != http.StatusConflict ||
		!strings.Contains(w.Body.String(), "no longer waiting") {
		t.Fatalf("a spoofed key = %d:\n%s", w.Code, w.Body)
	}
	for _, bad := range []url.Values{
		{"csrf": {csrf}, "request": {"1.zz"}, "decision": {"approve"}},
		{"csrf": {csrf}, "request": {join.RequestField(alex.Key())}, "decision": {"promote"}},
		{"csrf": {csrf}, "request": {join.RequestField(alex.Key()), join.RequestField(sam.Key())}, "decision": {"approve"}},
	} {
		if w := decide(bad); w.Code != http.StatusBadRequest {
			t.Errorf("a malformed decision %v = %d", bad, w.Code)
		}
	}
	if w := decide(url.Values{"csrf": {csrf}, "request": {join.RequestField(alex.Key())}, "decision": {"approve"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("approving = %d:\n%s", w.Code, w.Body)
	}
	if w := decide(url.Values{"csrf": {csrf}, "request": {join.RequestField(alex.Key())}, "decision": {"decline"}}); w.Code != http.StatusConflict {
		t.Fatalf("a replayed decision = %d", w.Code)
	}
	if w := decide(url.Values{"csrf": {csrf}, "request": {join.RequestField(sam.Key())}, "decision": {"decline"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("declining = %d", w.Code)
	}
	if _, err := f.requests().Lookup(t.Context(), sam.ID); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("a declined account remains: %v", err)
	}
	// The approved member signs in to a dashboard of their own and is no admin.
	member := f.browser(t)
	if w := member.signIn("alex", jointest.Password); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("the approved member could not sign in: %d to %q", w.Code, w.Header().Get("Location"))
	}
	dashboard := member.do(http.MethodGet, "/api/dashboard", nil)
	if dashboard.Code != http.StatusOK || strings.Contains(dashboard.Body.String(), "private owner note") || !strings.Contains(dashboard.Body.String(), `"pages":[{`) {
		t.Fatalf("the approved member's dashboard = %d:\n%s", dashboard.Code, dashboard.Body)
	}
	if w := member.do(http.MethodGet, "/settings/invitations", nil); w.Code != http.StatusForbidden {
		t.Fatalf("an approved member opened the admin page: %d", w.Code)
	}
	late := f.submit(t, "late")
	if w := member.do(http.MethodGet, "/", nil); strings.Contains(w.Body.String(), "comfy-join-badge") {
		t.Fatal("a member sees the admin's badge")
	}
	if err := f.requests().Decline(t.Context(), late.Key()); err != nil {
		t.Fatal(err)
	}
	// The record says who approved and keeps the message.
	page = admin.do(http.MethodGet, "/settings/invitations", nil)
	if body := page.Body.String(); !strings.Contains(body, "Joined by request") || !strings.Contains(body, "approved by <bdi class=\"comfy-join-username\">marcus</bdi>") ||
		!strings.Contains(body, "Hello from alex") || strings.Contains(body, "comfy-join-badge") {
		t.Fatalf("the record of how alex joined:\n%s", body)
	}
	if names, err := RegisteredAccountNames(f.dir); err != nil || strings.Join(names, ",") != "alex" {
		t.Fatalf("members = %v, %v", names, err)
	}
}

func TestJoinLimitsForm(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	admin, csrf := f.admin(t)
	post := func(values url.Values) *httptest.ResponseRecorder {
		return admin.do(http.MethodPost, "/settings/invitations/limits", values)
	}
	if w := post(url.Values{"waiting_limit": {"3"}, "hourly_limit": {"2"}}); w.Code != http.StatusForbidden {
		t.Fatalf("limits without CSRF = %d", w.Code)
	}
	for _, bad := range []url.Values{
		{"csrf": {csrf}, "waiting_limit": {"0"}, "hourly_limit": {"5"}},
		{"csrf": {csrf}, "waiting_limit": {"1001"}, "hourly_limit": {"5"}},
		{"csrf": {csrf}, "waiting_limit": {"50"}, "hourly_limit": {"61"}},
		{"csrf": {csrf}, "waiting_limit": {"-1"}, "hourly_limit": {"5"}},
		{"csrf": {csrf}, "waiting_limit": {"5e1"}, "hourly_limit": {"5"}},
		{"csrf": {csrf}, "waiting_limit": {"٥"}, "hourly_limit": {"5"}},
		{"csrf": {csrf}, "waiting_limit": {"5", "6"}, "hourly_limit": {"5"}},
	} {
		if w := post(bad); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Choose 1 to 1000") {
			t.Errorf("limits %v = %d", bad, w.Code)
		}
	}
	if l, err := f.accounts.registration.joinLimits(t.Context()); err != nil || l != join.DefaultLimits() {
		t.Fatalf("refused limits changed the settings: %+v, %v", l, err)
	}
	if w := post(url.Values{"csrf": {csrf}, "waiting_limit": {"2"}, "hourly_limit": {"7"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("saving limits = %d:\n%s", w.Code, w.Body)
	}
	if page := admin.do(http.MethodGet, "/settings/invitations", nil); !strings.Contains(page.Body.String(), `name="waiting_limit" type="number" inputmode="numeric" required min="1" max="1000" value="2"`) {
		t.Fatalf("the saved limits do not show:\n%s", page.Body)
	}
	// The new cap applies at once: two wait, the form says paused.
	f.submit(t, "first")
	f.submit(t, "second")
	if _, err := f.requests().Submit(t.Context(), join.Submission{Username: "third", Password: jointest.Password, Confirm: jointest.Password}); !errors.Is(err, join.ErrPaused) {
		t.Fatalf("a request past the admin's cap = %v", err)
	}
	if w := f.browser(t).do(http.MethodGet, askPrefix, nil); !strings.Contains(w.Body.String(), "paused") {
		t.Fatalf("the form does not say requests are paused:\n%s", w.Body)
	}
	// The limits are stored with the other registration settings and
	// survive a restart.
	var waiting, perHour int
	if err := f.accounts.settings.db.QueryRow("SELECT join_waiting, join_per_hour FROM registration_policy").Scan(&waiting, &perHour); err != nil || waiting != 2 || perHour != 7 {
		t.Fatalf("stored limits = %d, %d, %v", waiting, perHour, err)
	}
	if _, err := f.accounts.settings.db.Exec("UPDATE registration_policy SET join_per_hour=61"); err == nil {
		t.Fatal("the schema accepted an hourly limit past 60")
	}
}

func TestJoinOnlyInRequestsMode(t *testing.T) {
	f := newJoinFixture(t)
	for _, mode := range []string{joinInvite, joinOpen, joinClosed} {
		f.setMode(t, mode)
		if w := f.browser(t).do(http.MethodGet, askPrefix, nil); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "not taking requests") {
			t.Errorf("%s: GET %s = %d", mode, askPrefix, w.Code)
		}
		if _, err := f.requests().Submit(t.Context(), join.Submission{Username: "guest", Password: jointest.Password, Confirm: jointest.Password}); !errors.Is(err, join.ErrClosed) {
			t.Errorf("%s: Submit = %v", mode, err)
		}
		if label, _ := f.accounts.joinLink(t.Context()); label == "Ask to join" {
			t.Errorf("%s: the sign-in page offers to ask", mode)
		}
	}
	f.setMode(t, joinRequests)
	if label, path := f.accounts.joinLink(t.Context()); label != "Ask to join" || path != askPrefix {
		t.Fatalf("the sign-in link in requests mode = %q %q", label, path)
	}
	if w := f.browser(t).do(http.MethodGet, "/login", nil); !strings.Contains(w.Body.String(), `<a href="/ask">Ask to join</a>`) {
		t.Fatalf("the sign-in page does not link the request form:\n%s", w.Body)
	}
	// /join without an invitation sends people to ask instead; with one, it
	// still makes an account at once.
	if w := f.browser(t).do(http.MethodGet, "/join", nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != askPrefix {
		t.Fatalf("GET /join in requests mode = %d to %q", w.Code, w.Header().Get("Location"))
	}
	code, err := f.accounts.registration.invite(t.Context(), "Friend", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.accounts.joinAccount(t.Context(), "uninvited", registrationPassword, ""); !errors.Is(err, errInvite) {
		t.Fatalf("requests mode made an account without an invitation: %v", err)
	}
	b := f.browser(t)
	page := b.do(http.MethodGet, "/join?code="+code, nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `name="code"`) {
		t.Fatalf("the invitation form = %d", page.Code)
	}
	if w := b.do(http.MethodPost, "/join", url.Values{"csrf": {b.cookies[joinCookie].Value}, "user": {"invited"}, "password": {registrationPassword}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /join without a code in requests mode = %d", w.Code)
	}
	b.do(http.MethodGet, "/join?code="+code, nil)
	if w := b.do(http.MethodPost, "/join", url.Values{"csrf": {b.cookies[joinCookie].Value}, "code": {code}, "user": {"invited"}, "password": {registrationPassword}}); w.Code != http.StatusSeeOther {
		t.Fatalf("an invitation in requests mode = %d:\n%s", w.Code, w.Body)
	}
	if _, ok := f.accounts.findAccount("invited"); !ok {
		t.Fatal("an invitation must skip approval")
	}
	// Closed means closed, invitation or not.
	other, err := f.accounts.registration.invite(t.Context(), "Late", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.setMode(t, joinClosed)
	if err := f.accounts.joinAccount(t.Context(), "latecomer", registrationPassword, other); !errors.Is(err, errJoinClosed) {
		t.Fatalf("an invitation in closed mode = %v", err)
	}
}

func TestJoinUnavailableWithoutNamedAccounts(t *testing.T) {
	for name, config := range map[string]Config{"one owner": {Password: "owner password for basic"}, "no sign-in": {}} {
		handler := NewService(terminalStore(t, "private owner note"), config)
		for _, path := range []string{askPrefix, askPrefix + "/waiting"} {
			r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8086"+path, nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Requests to join are unavailable") || strings.Contains(w.Body.String(), "private owner note") {
				t.Errorf("%s: GET %s = %d: %s", name, path, w.Code, w.Body)
			}
		}
	}
}

func TestJoinFormRefusesAdversarialInput(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	if err := f.accounts.registration.setJoinLimits(t.Context(), join.Limits{Waiting: 50, PerHour: 60}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, username, secret, confirm, message, want string
		status                                         int
	}{
		{"short password", "guest", "elevenchars", "elevenchars", "", "Use at least 12 characters.", 400},
		{"long password", "guest", strings.Repeat("a", 73), strings.Repeat("a", 73), "", "Use a shorter password.", 400},
		{"mismatch", "guest", jointest.Password, jointest.Password + "x", "", "do not match", 400},
		{"oversized message", "guest", jointest.Password, jointest.Password, strings.Repeat("m", 501), "500 characters", 400},
		{"invalid UTF-8 message", "guest", jointest.Password, jointest.Password, "\xff\xfe", "500 characters", 400},
		{"bidi username", "gu\u202eest", jointest.Password, jointest.Password, "", "invisible characters", 400},
		{"space username", "gu est", jointest.Password, jointest.Password, "", "invisible characters", 400},
		{"unicode username", "gäst", jointest.Password, jointest.Password, "", "Choose an available username", 400},
		{"oversized username", strings.Repeat("a", 65), jointest.Password, jointest.Password, "", "invisible characters", 400},
		{"long username", "a" + strings.Repeat("b", 32), jointest.Password, jointest.Password, "", "Choose an available username", 400},
		{"upper case", "Guest", jointest.Password, jointest.Password, "", "Choose an available username", 400},
		{"reserved owner", "owner", jointest.Password, jointest.Password, "", "Choose an available username", 400},
		{"the admin's name", "marcus", jointest.Password, jointest.Password, "", "Choose an available username", 409},
		{"path", "../owner", jointest.Password, jointest.Password, "", "Choose an available username", 400},
	} {
		w := f.browser(t).ask(test.username, test.secret, test.confirm, test.message)
		if w.Code != test.status || !strings.Contains(w.Body.String(), test.want) {
			t.Errorf("%s: %d, want %d with %q:\n%s", test.name, w.Code, test.status, test.want, w.Body)
		}
	}
	if n, err := f.requests().Count(t.Context()); err != nil || n != 0 {
		t.Fatalf("refused forms made %d requests, %v", n, err)
	}
	// Missing or foreign CSRF changes nothing.
	b := f.browser(t)
	b.do(http.MethodGet, askPrefix, nil)
	if w := b.do(http.MethodPost, askPrefix, url.Values{"username": {"guest"}, "password": {jointest.Password}, "confirm": {jointest.Password}}); w.Code != http.StatusForbidden {
		t.Fatalf("a request without CSRF = %d", w.Code)
	}
	// A message with markup and direction controls is cleaned and escaped.
	if w := f.browser(t).ask("guest", jointest.Password, jointest.Password, "<script>alert(1)</script>\u202e reversed\nline two"); w.Code != http.StatusSeeOther {
		t.Fatalf("a request with markup = %d:\n%s", w.Code, w.Body)
	}
	list, err := f.requests().List(t.Context())
	if err != nil || len(list) != 1 || strings.ContainsRune(list[0].Message, '\u202e') {
		t.Fatalf("stored message = %+v, %v", list, err)
	}
	admin, _ := f.admin(t)
	page := admin.do(http.MethodGet, "/settings/invitations", nil).Body.String()
	if strings.Contains(page, "<script>alert") || !strings.Contains(page, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("the queue shows the message unescaped:\n%s", page)
	}
	// A username that a pending request holds is taken for registration too.
	f.setMode(t, joinOpen)
	if err := f.accounts.joinAccount(t.Context(), "guest", registrationPassword, ""); !errors.Is(err, errJoinName) {
		t.Fatalf("registration took a pending account's name: %v", err)
	}
}

func TestJoinApprovalKeepsTheRosterSafe(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	r := f.submit(t, "guest")
	// The operator adds the same name to the users file and restarts: the
	// request can no longer be approved, and nothing changes.
	f.accounts.mu.Lock()
	f.accounts.users["guest"] = account{key: "guest", store: f.owner}
	f.accounts.mu.Unlock()
	if err := f.requests().Approve(t.Context(), r.Key(), operatorApprover); !errors.Is(err, errJoinConflict) {
		t.Fatalf("approving a name the users file holds = %v", err)
	}
	if got, err := f.requests().Lookup(t.Context(), r.ID); err != nil || got.State != join.Pending {
		t.Fatalf("a refused approval changed the request: %+v, %v", got, err)
	}
	f.accounts.mu.Lock()
	delete(f.accounts.users, "guest")
	// At the account limit, approval is refused and rolled back.
	for i := len(f.accounts.users); i < maxAccounts; i++ {
		f.accounts.users["filler"+string(rune('a'+i%26))+strings.Repeat("x", i/26)] = account{key: "filler", store: f.owner}
	}
	f.accounts.mu.Unlock()
	if err := f.requests().Approve(t.Context(), r.Key(), operatorApprover); !errors.Is(err, errJoinLimit) {
		t.Fatalf("approving past the account limit = %v", err)
	}
	if got, err := f.requests().Lookup(t.Context(), r.ID); err != nil || got.State != join.Pending {
		t.Fatalf("a refused approval changed the request: %+v, %v", got, err)
	}
	var dashboards int
	if err := f.accounts.settings.db.QueryRow("SELECT count(*) FROM dashboard_documents WHERE account_key=?", memberKey(t, f, r.ID)).Scan(&dashboards); err != nil || dashboards != 0 {
		t.Fatalf("a refused approval left %d dashboards, %v", dashboards, err)
	}
	// An approver that is no account is refused.
	if err := f.requests().Approve(t.Context(), r.Key(), 999); err == nil {
		t.Fatal("an unknown approver approved a request")
	}
}

func TestJoinConcurrentDecisionsHaveOneWinner(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	for round := range 10 {
		r := f.submit(t, "racer"+string(rune('a'+round)))
		var wg sync.WaitGroup
		errs := make([]error, 2)
		wg.Go(func() { errs[0] = f.requests().Approve(context.Background(), r.Key(), operatorApprover) })
		wg.Go(func() { errs[1] = f.requests().Decline(context.Background(), r.Key()) })
		wg.Wait()
		approved, declined := errs[0] == nil, errs[1] == nil
		if approved == declined {
			t.Fatalf("round %d: approve %v, decline %v; exactly one must win", round, errs[0], errs[1])
		}
		_, member := f.accounts.findAccount(r.Username)
		if member != approved {
			t.Fatalf("round %d: approved %v but in the roster %v", round, approved, member)
		}
	}
}

func TestJoinSurvivesRestart(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	waiting := f.browser(t)
	if w := waiting.ask("waiter", jointest.Password, jointest.Password, "Still here"); w.Code != http.StatusSeeOther {
		t.Fatalf("asking = %d", w.Code)
	}
	approved := f.submit(t, "approved")
	if err := f.requests().Approve(t.Context(), approved.Key(), operatorApprover); err != nil {
		t.Fatal(err)
	}
	// Restart: a new roster from the same files.
	restarted, err := OpenAccounts(filepath.Join(f.dir, "users-file"), f.owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.OpenRegistration(registrationOrigin, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := restarted.findAccount("waiter"); ok {
		t.Fatal("a pending account was loaded as a member")
	}
	if user, ok := restarted.findAccount("approved"); !ok || user.id != approved.ID {
		t.Fatalf("the approved member did not load with its id: %+v %v", user, ok)
	}
	waiting.h = NewService(f.owner, Config{Accounts: restarted})
	if w := waiting.do(http.MethodGet, askPrefix+"/waiting", nil); !strings.Contains(w.Body.String(), "waiting for an owner to approve it") {
		t.Fatalf("the waiting ticket did not survive the restart:\n%s", w.Body)
	}
}

func TestJoinUpgradeFromVersion4(t *testing.T) {
	dir := t.TempDir()
	db, err := openDashboardDB(dir, settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(registrationPassword), 10)
	if err != nil {
		t.Fatal(err)
	}
	// The version 4 schema exactly as Overlook 0.7.0 makes it, with two
	// accounts whose rowids have a gap.
	for _, statement := range []string{settingsSchema, sharedPageSchema, imvaultSchema, hubSchema,
		"INSERT INTO registration_policy (id,mode) VALUES (1,'closed')",
		"PRAGMA user_version = 4"} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for i, name := range []string{"alpha", "gone", "bravo"} {
		if _, err := db.Exec("INSERT INTO registered_accounts (username,account_key,password_hash) VALUES (?,?,?)",
			name, "member-"+strings.Repeat(string(rune('a'+i)), 24), hash); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("DELETE FROM registered_accounts WHERE username='gone'"); err != nil {
		t.Fatal(err)
	}
	rowids := map[string]int64{}
	rows, err := db.Query("SELECT rowid, username FROM registered_accounts")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		rowids[name] = id
	}
	_ = rows.Close()
	_ = db.Close()
	// The command line reads a version 4 database without upgrading it.
	if names, err := RegisteredAccountNames(dir); err != nil || strings.Join(names, ",") != "alpha,bravo" {
		t.Fatalf("a version 4 database lists %v, %v", names, err)
	}
	if err := ChangeRegisteredAccount(dir, "bravo", "charlie", ""); err != nil {
		t.Fatalf("renaming in a version 4 database: %v", err)
	}
	settings := openTestSettings(t, dir)
	var version int
	if err := settings.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != settingsVersion || settingsVersion != 6 {
		t.Fatalf("version = %d, %v", version, err)
	}
	var mode string
	var waiting, perHour int
	var secret []byte
	if err := settings.db.QueryRow("SELECT mode, join_waiting, join_per_hour, join_secret FROM registration_policy").Scan(&mode, &waiting, &perHour, &secret); err != nil ||
		mode != joinClosed || waiting != 50 || perHour != 5 || len(secret) != 32 {
		t.Fatalf("policy after the upgrade = %q %d %d %d bytes, %v", mode, waiting, perHour, len(secret), err)
	}
	for name, want := range map[string]int64{"alpha": rowids["alpha"], "charlie": rowids["bravo"]} {
		var id int64
		var nonce, approver any
		if err := settings.db.QueryRow("SELECT id, join_nonce, join_approved_by FROM registered_accounts WHERE username=?", name).Scan(&id, &nonce, &approver); err != nil ||
			id != want || nonce != nil || approver != nil {
			t.Errorf("%s after the upgrade: id %d (want %d), nonce %v, approver %v, %v", name, id, want, nonce, approver, err)
		}
	}
	// Requests are off on upgrade: the mode is kept as it was.
	if _, err := settings.db.Exec("UPDATE registration_policy SET mode='requests'"); err != nil {
		t.Fatalf("the upgraded schema refuses requests mode: %v", err)
	}
	for _, bad := range []string{
		"UPDATE registration_policy SET mode='everyone'",
		"UPDATE registration_policy SET join_waiting=0",
		"UPDATE registration_policy SET join_secret=x'00'",
		"UPDATE registered_accounts SET join_nonce='NOTHEX' WHERE username='alpha'",
		"UPDATE registered_accounts SET join_nonce='" + strings.Repeat("a", 32) + "' WHERE username='alpha'",
		"UPDATE registered_accounts SET join_message='" + strings.Repeat("m", 501) + "' WHERE username='alpha'",
		"INSERT INTO registered_accounts (username,account_key,password_hash) VALUES ('alpha','member-zzzzzzzzzzzzzzzzzzzzzzzz','" + string(hash) + "')",
	} {
		if _, err := settings.db.Exec(bad); err == nil {
			t.Errorf("the schema accepted %s", bad)
		}
	}
	// A second open is a no-op, and the members still load and sign in.
	_ = settings.Close()
	owner, err := openTestDashboard(t, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "users-file")
	if err := os.WriteFile(file, []byte("marcus:"+string(hash)+":owner\n"), 0600); err != nil {
		t.Fatal(err)
	}
	accounts, err := OpenAccounts(file, owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.OpenRegistration(registrationOrigin, "", nil); err != nil {
		t.Fatal(err)
	}
	if id, err := accounts.authenticate(t.Context(), "charlie", registrationPassword); err != nil || id != rowids["bravo"] {
		t.Fatalf("an upgraded member signs in as %d, %v", id, err)
	}
}

func TestJoinFreshInstallSchema(t *testing.T) {
	settings := openTestSettings(t, t.TempDir())
	var version int
	var mode string
	var secret []byte
	if err := settings.db.QueryRow("SELECT (SELECT user_version FROM pragma_user_version), mode, join_secret FROM registration_policy").Scan(&version, &mode, &secret); err != nil ||
		version != settingsVersion || mode != joinInvite || len(secret) != 32 {
		t.Fatalf("a fresh install: version %d, mode %q, secret %d bytes, %v", version, mode, len(secret), err)
	}
	other := openTestSettings(t, t.TempDir())
	var otherSecret []byte
	if err := other.db.QueryRow("SELECT join_secret FROM registration_policy").Scan(&otherSecret); err != nil || string(otherSecret) == string(secret) {
		t.Fatal("two installs share a ticket secret")
	}
	var index string
	if err := settings.db.QueryRow("SELECT sql FROM sqlite_master WHERE name='registered_accounts_join_pending'").Scan(&index); err != nil || !strings.Contains(index, "WHERE join_nonce IS NOT NULL") {
		t.Fatalf("the pending index = %q, %v", index, err)
	}
}

func TestJoinUsesTheSharedPasswordRuleEverywhere(t *testing.T) {
	accounts, owner, dir := testRegistration(t)
	if err := accounts.registration.setMode(t.Context(), joinOpen); err != nil {
		t.Fatal(err)
	}
	for _, short := range []string{"elevenchars", "ééééééééééé", "           "} {
		if err := accounts.joinAccount(t.Context(), "shorty", short, ""); err == nil || err.Error() != "Use at least 12 characters." {
			t.Errorf("registration accepted %q: %v", short, err)
		}
	}
	if err := accounts.joinAccount(t.Context(), "longer", strings.Repeat("é", 37), ""); err == nil {
		t.Error("registration accepted 74 bytes")
	}
	// Twelve characters of several bytes each are within the rule.
	if err := accounts.joinAccount(t.Context(), "accented", "ééééééééééééé", ""); err != nil {
		t.Errorf("registration refused 12 accented characters: %v", err)
	}
	handler := NewService(owner, Config{Accounts: accounts})
	page := registrationRequest(handler, http.MethodGet, "/join", "", nil)
	cookie := page.Result().Cookies()[0]
	w := registrationRequest(handler, http.MethodPost, "/join", registrationOrigin, url.Values{"csrf": {cookie.Value}, "user": {"shorty"}, "password": {"elevenchars"}}, cookie)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Use at least 12 characters.") {
		t.Fatalf("the form accepted a short password: %d", w.Code)
	}
	if _, ok := accounts.findAccount("shorty"); ok {
		t.Fatal("a short password made an account")
	}
	if err := ChangeRegisteredAccount(dir, "accented", "accented", "elevenchars"); err == nil {
		t.Error("a password reset accepted a short password")
	}
	file := filepath.Join(dir, "users-file")
	if err := ChangeAccount(file, "marcus", "marcus", "elevenchars"); err == nil {
		t.Error("a users-file reset accepted a short password")
	}
	ownerFile := filepath.Join(dir, "owner-password")
	if err := os.WriteFile(ownerFile, []byte("the old owner password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ResetOwnerPassword(ownerFile, "elevenchars"); err == nil {
		t.Error("an owner reset accepted a short password")
	}
	if err := ResetOwnerPassword(ownerFile, "twelve chars\nmore"); err == nil {
		t.Error("an owner reset accepted two lines")
	}
}

func TestJoinedMemberDashboardIsReadyAtOnce(t *testing.T) {
	accounts, _, _ := testRegistration(t)
	if err := accounts.registration.setMode(t.Context(), joinOpen); err != nil {
		t.Fatal(err)
	}
	if err := accounts.joinAccount(t.Context(), "fresh", registrationPassword, ""); err != nil {
		t.Fatal(err)
	}
	user, _ := accounts.findAccount("fresh")
	if user.id <= 0 || len(user.store.current().Pages) == 0 {
		t.Fatalf("a new member's dashboard has %d pages and id %d before a restart", len(user.store.current().Pages), user.id)
	}
}

func TestJoinCookiesFollowOverlooksSecureRule(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	for origin, want := range map[string]string{
		"https://overlook.example.test": "__Host-overlook_join_form",
		"http://overlook.example.test":  "__Host-overlook_join_form",
		"http://127.0.0.1:8086":         "overlook_join_form",
		"http://localhost:8086":         "overlook_join_form",
	} {
		b := f.browser(t)
		b.origin = origin
		w := b.do(http.MethodGet, askPrefix, nil)
		cookies := w.Result().Cookies()
		if w.Code != http.StatusOK || len(cookies) != 1 || cookies[0].Name != want || cookies[0].Secure != strings.HasPrefix(want, "__Host-") ||
			!cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
			t.Errorf("%s: %d with cookies %+v, want %s", origin, w.Code, cookies, want)
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "strict-origin" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s: headers %v", origin, w.Header())
		}
	}
	// A signed-in member has nothing to ask for.
	admin, _ := f.admin(t)
	if w := admin.do(http.MethodGet, askPrefix, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("a member asking = %d to %q", w.Code, w.Header().Get("Location"))
	}
}

// TestJoinSubmissionProperty sends many generated requests: each is refused
// with a reason the requester can read, or makes one pending account with a
// clean message and a valid username, never a member.
func TestJoinSubmissionProperty(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	if err := f.accounts.registration.setJoinLimits(t.Context(), join.Limits{Waiting: 1000, PerHour: 60}); err != nil {
		t.Fatal(err)
	}
	pieces := []string{"a", "z", "0", "-", "_", "A", " ", "\u202e", "\u200f", "\x00", "\n", "é", "漢", "<b>", "owner", "marcus", "\xff"}
	made := 0
	check := func(nameParts, messageParts []uint8, repeat uint8) bool {
		var name, message strings.Builder
		name.WriteString("p")
		for _, p := range nameParts[:min(len(nameParts), 3)] {
			name.WriteString(pieces[int(p)%len(pieces)])
		}
		for _, p := range messageParts {
			message.WriteString(strings.Repeat(pieces[int(p)%len(pieces)], int(repeat)%40))
		}
		r, err := f.requests().Submit(t.Context(), join.Submission{Username: name.String(), Password: jointest.Password, Confirm: jointest.Password, Message: message.String()})
		if err != nil {
			return join.IsProblem(err)
		}
		made++
		_, member := f.accounts.findAccount(r.Username)
		return !member && r.State == join.Pending && ValidUsername(r.Username) && len([]rune(r.Message)) <= join.MaxMessage &&
			!strings.ContainsAny(r.Message, "\u202e\u200f\x00")
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 80, Rand: rand.New(rand.NewSource(7))}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.requests().Count(t.Context()); err != nil || n != made || made == 0 {
		t.Fatalf("Count = %d, %v; %d were made", n, err, made)
	}
}

func TestLimitsFindTheVisitorBehindTrustedProxies(t *testing.T) {
	f := newJoinFixture(t)
	f.setMode(t, joinRequests)
	if err := f.accounts.registration.setJoinLimits(t.Context(), join.Limits{Waiting: 50, PerHour: 1}); err != nil {
		t.Fatal(err)
	}
	from := func(peer, forwarded string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, registrationOrigin+"/login", nil)
		r.RemoteAddr = peer
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		return r
	}
	// By default no header is believed, not even from loopback.
	if got := f.accounts.clientKey(from("127.0.0.1:4000", "198.51.100.7")); got != "127.0.0.1" {
		t.Fatalf("without trusted proxies the key = %q", got)
	}
	trusted, err := clientip.ParseTrusted("127.0.0.1/32, ::1", "OVERLOOK_TRUSTED_PROXIES")
	if err != nil {
		t.Fatal(err)
	}
	f.accounts.TrustProxies(clientip.Resolver{Trusted: trusted})
	for _, test := range []struct{ peer, forwarded, want string }{
		{"127.0.0.1:4000", "198.51.100.7", "198.51.100.7"},
		{"[::1]:4000", "2001:db8:1:2:3:4:5:6", "2001:db8:1:2::/64"},
		{"127.0.0.1:4000", "198.51.100.7, 127.0.0.1", "198.51.100.7"},
		{"203.0.113.9:4000", "198.51.100.7", "203.0.113.9"},
		{"127.0.0.1:4000", "not-an-address", "127.0.0.1"},
		{"127.0.0.1:4000", "", "127.0.0.1"},
	} {
		if got := f.accounts.clientKey(from(test.peer, test.forwarded)); got != test.want {
			t.Errorf("peer %s forwarding %q: key %q, want %q", test.peer, test.forwarded, got, test.want)
		}
	}
	ask := func(peer, forwarded, name string) int {
		b := f.browser(t)
		page := b.do(http.MethodGet, askPrefix, nil)
		r := httptest.NewRequest(http.MethodPost, registrationOrigin+askPrefix, strings.NewReader(url.Values{
			join.CSRFField: {csrfField(t, page.Body.String(), join.CSRFField)}, "username": {name},
			"password": {jointest.Password}, "confirm": {jointest.Password}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", registrationOrigin)
		r.RemoteAddr = peer
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		for _, c := range b.cookies {
			r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w.Code
	}
	// Behind the trusted proxy each visitor has a budget of their own.
	if a, b := ask("127.0.0.1:4000", "198.51.100.1", "visitora"), ask("127.0.0.1:4001", "198.51.100.2", "visitorb"); a != http.StatusSeeOther || b != http.StatusSeeOther {
		t.Fatalf("two visitors behind the proxy = %d, %d", a, b)
	}
	if code := ask("127.0.0.1:4002", "198.51.100.1", "visitorc"); code != http.StatusTooManyRequests {
		t.Fatalf("the same visitor again = %d, want 429", code)
	}
	// A visitor that is not a proxy cannot claim new budgets by forging the header.
	if code := ask("203.0.113.9:4000", "198.51.100.3", "forgera"); code != http.StatusSeeOther {
		t.Fatalf("the first forged request = %d", code)
	}
	if code := ask("203.0.113.9:4000", "198.51.100.4", "forgerb"); code != http.StatusTooManyRequests {
		t.Fatalf("a second forged request = %d, want 429", code)
	}
	// The sign-in and registration limits use the same key.
	f.accounts.attempts = ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 1, Interval: time.Minute, Capacity: 16, RejectNew: true})
	f.accounts.registration.attempts = ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 1, Interval: time.Minute, Capacity: 16, RejectNew: true})
	signIn := func(peer, forwarded string) int {
		b := f.browser(t)
		b.do(http.MethodGet, "/login", nil)
		r := httptest.NewRequest(http.MethodPost, registrationOrigin+"/login", strings.NewReader(url.Values{
			"csrf": {b.cookies[loginCookie].Value}, "user": {"nobody"}, "password": {"a wrong password 1"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr, r.Header["X-Forwarded-For"] = peer, []string{forwarded}
		r.AddCookie(&http.Cookie{Name: loginCookie, Value: b.cookies[loginCookie].Value})
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w.Code
	}
	if a, b := signIn("127.0.0.1:1", "198.51.100.1"), signIn("127.0.0.1:2", "198.51.100.2"); a != http.StatusUnauthorized || b != http.StatusUnauthorized {
		t.Fatalf("two visitors signing in behind the proxy = %d, %d", a, b)
	}
	if a, b := signIn("203.0.113.9:1", "198.51.100.5"), signIn("203.0.113.9:1", "198.51.100.6"); a != http.StatusUnauthorized || b != http.StatusTooManyRequests {
		t.Fatalf("forged sign-ins = %d, %d; want 401 then 429", a, b)
	}
	f.setMode(t, joinOpen)
	register := func(peer, forwarded string) int {
		b := f.browser(t)
		b.do(http.MethodGet, "/join", nil)
		r := httptest.NewRequest(http.MethodPost, registrationOrigin+"/join", strings.NewReader(url.Values{
			"csrf": {b.cookies[joinCookie].Value}, "user": {"../bad"}, "password": {registrationPassword}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr, r.Header["X-Forwarded-For"] = peer, []string{forwarded}
		r.AddCookie(&http.Cookie{Name: joinCookie, Value: b.cookies[joinCookie].Value})
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w.Code
	}
	if a, b := register("127.0.0.1:1", "198.51.100.1"), register("127.0.0.1:2", "198.51.100.2"); a != http.StatusUnprocessableEntity || b != http.StatusUnprocessableEntity {
		t.Fatalf("two visitors registering behind the proxy = %d, %d", a, b)
	}
	if a, b := register("203.0.113.9:1", "198.51.100.5"), register("203.0.113.9:1", "198.51.100.6"); a != http.StatusUnprocessableEntity || b != http.StatusTooManyRequests {
		t.Fatalf("forged registrations = %d, %d; want 422 then 429", a, b)
	}
}
