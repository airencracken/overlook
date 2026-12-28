// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
)

const appsSite = "https://home.example"

// connectApp is an app that serves the real connect.Provider and answers for
// the keys it made.
type connectApp struct {
	id     string
	server *httptest.Server
	scopes []string

	mu     sync.Mutex
	keys   map[string]bool
	ended  []string
	refuse error
	down   bool
	// reading, when set, runs before a shelf is answered.
	reading func()
	// forYou answers what waits for the member. Without it the app is a
	// release that has no such list.
	forYou http.HandlerFunc
	// search answers searches and thumbnails; without it the app is a
	// release that cannot be searched.
	search http.HandlerFunc
	// shared answers what was shared in a week, and the paper's photos.
	shared http.HandlerFunc
}

func newConnectApp(t *testing.T, id string) *connectApp {
	t.Helper()
	plain, err := connect.ParsePlainHTTP(id, "nas.local")
	if err != nil {
		t.Fatal(err)
	}
	a := &connectApp{id: id, scopes: []string{"read"}, keys: map[string]bool{}}
	provider, err := connect.NewProvider(connect.Config{
		App: id, Scopes: []apiscope.Scope{{Name: "read", Label: "Read", Description: "Read."}},
		Member:    func(*http.Request) (connect.Member, bool) { return connect.Member{ID: 1, Name: "alex"}, true },
		CSRF:      func(*http.Request) (string, string) { return "csrf", "ok" },
		CheckCSRF: func(*http.Request) bool { return true },
		Confirm:   func(*http.Request, connect.Member, string) error { return nil },
		Mint: func(context.Context, int64, string) (string, string, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.refuse != nil {
				return "", "", a.refuse
			}
			key := a.newKey()
			a.keys[key] = true
			return "alex", key, nil
		},
		Stamp: func(context.Context, int64) (string, error) { return "same", nil },
		End: func(_ context.Context, key string) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.keys[key] {
				delete(a.keys, key)
				a.ended = append(a.ended, key)
			}
			return nil
		},
		SignIn: "/login", Cookie: id, PlainHTTP: plain,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		down := a.down
		held := a.keys[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		scopes, reading, forYou, search, shared := a.scopes, a.reading, a.forYou, a.search, a.shared
		a.mu.Unlock()
		if reading != nil && r.URL.Path == "/api/v1/reading-shelf" {
			reading()
		}
		switch {
		case down:
			w.WriteHeader(http.StatusBadGateway)
		case provider.Handles(r):
			provider.ServeHTTP(w, r)
		case !held:
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/api/v1/for-you" && forYou != nil:
			forYou(w, r)
		case shared != nil && (r.URL.Path == "/api/v1/shared" || strings.HasPrefix(r.URL.Path, "/f/") || strings.HasPrefix(r.URL.Path, "/photos/")):
			shared(w, r)
		case search != nil && (r.URL.Path == "/api/v1/search" || strings.HasPrefix(r.URL.Path, "/f/")):
			search(w, r)
		case (r.URL.Path == "/api/v1/for-you" || r.URL.Path == "/api/v1/search") && id == "tidings":
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		case r.URL.Path == "/api/v1/me":
			sendJSON(w, http.StatusOK, map[string]any{"username": "alex", "scopes": scopes})
		case r.URL.Path == "/api/v1/reading-shelf":
			sendJSON(w, http.StatusOK, map[string]any{"shelf": r.URL.Query().Get("shelf"), "more": false,
				"stories": []map[string]any{{"id": 7, "title": "A story", "source": "News", "published": 1000, "read": false}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(a.server.Close)
	return a
}

func (a *connectApp) newKey() string {
	if a.id == "tidings" {
		raw, _ := token.New()
		return "tds_" + raw
	}
	return token.NewPrefixed(map[string]string{"imvault": "imv", "folkweave": "fwk", "witmoot": "wit", "songstead": "sgs"}[a.id]).Full
}

func (a *connectApp) held() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.keys)
}

func (a *connectApp) set(change func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change()
}

type appsHarness struct {
	t        *testing.T
	service  *Service
	settings *Settings
	accounts *Accounts
	cookies  map[string]*http.Cookie
	// site is where the browser opened Overlook, and client is that browser.
	site   string
	client http.Client
}

func newAppsHarness(t *testing.T, fixed []suite.App, tokens map[string]string) *appsHarness {
	t.Helper()
	return newAppsHarnessAt(t, appsSite, connect.ThisMachine, fixed, tokens)
}

func newAppsHarnessAt(t *testing.T, site string, plain connect.PlainHTTP, fixed []suite.App, tokens map[string]string) *appsHarness {
	t.Helper()
	h := &appsHarness{t: t, site: site, settings: openTestSettings(t, t.TempDir()), cookies: map[string]*http.Cookie{},
		accounts: &Accounts{users: map[string]account{}, sessions: map[string]accountSession{}}}
	for _, name := range []string{"owner", "guest"} {
		h.accounts.users[name] = account{key: name, store: terminalStore(t, name)}
	}
	h.accounts.AllowPlainHTTP(plain)
	h.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	h.service = NewService(h.accounts.users["owner"].store, Config{Accounts: h.accounts, Addresses: h.settings.AppAddresses(fixed, tokens), PlainHTTP: plain})
	if err := h.service.OpenApps(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name := range h.accounts.users {
		h.signIn(name)
	}
	return h
}

func (h *appsHarness) signIn(name string) {
	h.t.Helper()
	w := httptest.NewRecorder()
	if !h.accounts.issue(w, httptest.NewRequest(http.MethodGet, h.site+"/", nil), name) {
		h.t.Fatal("could not issue a session")
	}
	h.cookies[name] = w.Result().Cookies()[0]
}

func (h *appsHarness) send(user, method, path string, form url.Values, headers ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequest(method, h.site+path, strings.NewReader(form.Encode()))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", h.site)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	if user != "" {
		r.AddCookie(h.cookies[user])
	}
	w := httptest.NewRecorder()
	h.service.ServeHTTP(w, r)
	return w
}

func (h *appsHarness) act(user, action string, pairs ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	form := url.Values{"csrf": {token.SessionCSRF(h.cookies[user].Value, appsCSRFPurpose)}}
	for i := 0; i+1 < len(pairs); i += 2 {
		form.Set(pairs[i], pairs[i+1])
	}
	return h.send(user, http.MethodPost, "/settings/apps/"+action, form)
}

// approve presses Allow (or another decision) in the app and returns the path
// and query the browser comes back to Overlook with.
func (h *appsHarness) approve(started *httptest.ResponseRecorder, decision string) string {
	h.t.Helper()
	target, err := url.Parse(started.Header().Get("Location"))
	if err != nil || started.Code != http.StatusSeeOther || target.Path != connect.Path {
		h.t.Fatalf("connect: %d to %q\n%s", started.Code, started.Header().Get("Location"), started.Body)
	}
	form := target.Query()
	form.Set("decision", decision)
	origin := target.Scheme + "://" + target.Host
	r, err := http.NewRequestWithContext(h.t.Context(), http.MethodPost, origin+connect.Path, strings.NewReader(form.Encode()))
	if err != nil {
		h.t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", origin)
	response, err := h.client.Do(r)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	back, found := strings.CutPrefix(response.Header.Get("Location"), h.site)
	if !found {
		body, _ := io.ReadAll(response.Body)
		h.t.Fatalf("approval: %d to %q\n%s", response.StatusCode, response.Header.Get("Location"), body)
	}
	return back
}

func (h *appsHarness) connectTo(user, app string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.send(user, http.MethodGet, h.approve(h.act(user, "connect", "app", app), "allow"), nil)
}

func (h *appsHarness) state(user, app string) string {
	h.t.Helper()
	var reply struct{ Apps []appState }
	if err := json.Unmarshal(h.send(user, http.MethodGet, "/api/apps", nil).Body.Bytes(), &reply); err != nil {
		h.t.Fatal(err)
	}
	for _, state := range reply.Apps {
		if state.ID == app {
			return state.State
		}
	}
	return ""
}

func TestAppsConnectFromAddressToWidget(t *testing.T) {
	for _, id := range connectable {
		t.Run(id, func(t *testing.T) {
			app := newConnectApp(t, id)
			h := newAppsHarness(t, nil, nil)
			if got := h.state("owner", id); got != "missing" {
				t.Fatalf("before adding: %q", got)
			}
			if w := h.act("owner", "add", "address", app.server.URL+"/"); w.Code != http.StatusSeeOther {
				t.Fatalf("add: %d %s", w.Code, w.Body)
			}
			if got := h.state("owner", id); got != "ready" {
				t.Fatalf("after adding: %q", got)
			}
			w := h.connectTo("owner", id)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/?connected="+id+"#today" {
				t.Fatalf("return: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
			}
			if h.state("owner", id) != "connected" || h.state("guest", id) != "ready" || app.held() != 1 {
				t.Fatalf("owner %q, guest %q, %d keys", h.state("owner", id), h.state("guest", id), app.held())
			}
			page := h.send("owner", http.MethodGet, "/settings/apps", nil).Body.String()
			if !strings.Contains(page, "Connected as alex") {
				t.Errorf("page does not show the connection:\n%s", page)
			}
			for key := range app.keys {
				if strings.Contains(page, key) || strings.Contains(h.send("owner", http.MethodGet, "/api/export", nil).Body.String(), key) {
					t.Error("the key reached the browser")
				}
			}
			// Connecting again replaces the key and gives the old one up.
			if w := h.connectTo("owner", id); w.Code != http.StatusSeeOther || app.held() != 1 || len(app.ended) != 1 {
				t.Errorf("reconnect: %d, %d keys held, %d ended", w.Code, app.held(), len(app.ended))
			}
			if w := h.act("owner", "disconnect", "app", id); w.Code != http.StatusOK || app.held() != 0 || h.state("owner", id) != "ready" {
				t.Errorf("disconnect: %d, %d keys held, %q", w.Code, app.held(), h.state("owner", id))
			}
		})
	}
}

func TestOnlyTheAccountThatStartedAConnectionFinishesIt(t *testing.T) {
	app := newConnectApp(t, "imvault")
	h := newAppsHarness(t, []suite.App{{ID: "imvault", URL: app.server.URL}}, nil)
	back := h.approve(h.act("guest", "connect", "app", "imvault"), "allow")
	if w := h.send("owner", http.MethodGet, back, nil); w.Code != http.StatusBadRequest {
		t.Errorf("another account: %d", w.Code)
	}
	old := h.cookies["guest"]
	h.signIn("guest")
	if w := h.send("guest", http.MethodGet, back, nil); w.Code != http.StatusBadRequest {
		t.Errorf("another session: %d", w.Code)
	}
	if app.held() != 0 || h.state("owner", "imvault") != "ready" {
		t.Fatal("a connection was made for somebody else")
	}
	h.cookies["guest"] = old
	if w := h.send("guest", http.MethodGet, back, nil); w.Code != http.StatusSeeOther || h.state("guest", "imvault") != "connected" {
		t.Errorf("the right account: %d", w.Code)
	}
	if w := h.send("guest", http.MethodGet, back, nil); w.Code != http.StatusBadRequest {
		t.Errorf("a second return: %d", w.Code)
	}
	if w := h.send("", http.MethodGet, back, nil); w.Header().Get("Location") != "/login" {
		t.Errorf("signed out: %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestConnectionsThatFailLeaveNothingBehind(t *testing.T) {
	app := newConnectApp(t, "imvault")
	h := newAppsHarness(t, []suite.App{{ID: "imvault", URL: app.server.URL}}, nil)
	back := h.approve(h.act("owner", "connect", "app", "imvault"), "cancel")
	if w := h.send("owner", http.MethodGet, back, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Imvault was not connected.") {
		t.Errorf("cancel: %d", w.Code)
	}
	app.set(func() { app.refuse = connect.Problem("You have 10 keys <now>.") })
	if w := h.connectTo("owner", "imvault"); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Imvault said: You have 10 keys &lt;now&gt;.") {
		t.Errorf("refusal: %d %s", w.Code, w.Body)
	}
	// A key that can do more than read is refused and given back.
	app.set(func() { app.refuse, app.scopes = nil, []string{"read", "write"} })
	if w := h.connectTo("owner", "imvault"); w.Code != http.StatusBadGateway || app.held() != 0 || len(app.ended) != 1 {
		t.Errorf("powerful key: %d, %d held, %d ended", w.Code, app.held(), len(app.ended))
	}
	if h.state("owner", "imvault") != "ready" {
		t.Error("a failed connection was stored")
	}
	// An app that cannot be reached is still forgotten here.
	app.set(func() { app.scopes = []string{"read"} })
	h.connectTo("owner", "imvault")
	app.set(func() { app.down = true })
	if w := h.act("owner", "disconnect", "app", "imvault"); !strings.Contains(w.Body.String(), "Revoke Overlook’s key there too.") || h.state("owner", "imvault") != "ready" {
		t.Errorf("disconnect while down: %d, %q", w.Code, h.state("owner", "imvault"))
	}
}

func TestOnlyTheAdminChangesAddresses(t *testing.T) {
	app, fixed := newConnectApp(t, "tidings"), newConnectApp(t, "imvault")
	h := newAppsHarness(t, []suite.App{{ID: "imvault", URL: fixed.server.URL}}, nil)
	if w := h.act("guest", "add", "address", app.server.URL); w.Code != http.StatusForbidden || h.state("owner", "tidings") != "missing" {
		t.Errorf("guest added an app: %d", w.Code)
	}
	if page := h.send("guest", http.MethodGet, "/settings/apps", nil).Body.String(); strings.Contains(page, "Add an app") {
		t.Error("guest sees the address form")
	}
	h.act("owner", "add", "address", app.server.URL)
	if w := h.act("guest", "remove", "app", "tidings"); w.Code != http.StatusForbidden || h.state("owner", "tidings") != "ready" {
		t.Errorf("guest removed an app: %d", w.Code)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"replace a fixed app": h.act("owner", "add", "address", fixed.server.URL),
		"plain http":          h.act("owner", "add", "address", "http://10.0.0.8"),
		"not an address":      h.act("owner", "add", "address", "news example"),
		"not an app":          h.act("owner", "add", "address", fixed.server.URL+"/nothing"),
	} {
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := h.act("owner", "remove", "app", "imvault"); w.Code != http.StatusForbidden || h.state("owner", "imvault") != "ready" {
		t.Errorf("removed a fixed app: %d", w.Code)
	}
}

func TestAChangedAddressForgetsEveryKey(t *testing.T) {
	first, second := newConnectApp(t, "tidings"), newConnectApp(t, "tidings")
	h := newAppsHarness(t, nil, nil)
	h.act("owner", "add", "address", first.server.URL)
	h.connectTo("owner", "tidings")
	h.connectTo("guest", "tidings")
	if w := h.act("owner", "add", "address", first.server.URL+"/"); w.Code != http.StatusSeeOther || h.state("guest", "tidings") != "connected" {
		t.Error("the same address disconnected people")
	}
	h.act("owner", "add", "address", second.server.URL)
	if h.state("owner", "tidings") != "ready" || h.state("guest", "tidings") != "ready" {
		t.Error("a key for the old server would go to the new one")
	}
	h.connectTo("owner", "tidings")
	h.act("owner", "remove", "app", "tidings")
	if h.state("owner", "tidings") != "missing" {
		t.Error("the app stays")
	}
	var keys int
	if err := h.settings.db.QueryRow("SELECT count(*) FROM tidings_connections").Scan(&keys); err != nil || keys != 0 {
		t.Errorf("%d keys remain: %v", keys, err)
	}
}

func TestAnAddressChangedWhileConnectingKeepsNoKey(t *testing.T) {
	first, second := newConnectApp(t, "tidings"), newConnectApp(t, "tidings")
	h := newAppsHarness(t, nil, nil)
	h.act("owner", "add", "address", first.server.URL)
	back := h.approve(h.act("guest", "connect", "app", "tidings"), "allow")
	h.act("owner", "add", "address", second.server.URL)
	if w := h.send("guest", http.MethodGet, back, nil); w.Code != http.StatusConflict || first.held() != 0 || h.state("guest", "tidings") != "ready" {
		t.Errorf("changed before the return: %d, %d held, %q", w.Code, first.held(), h.state("guest", "tidings"))
	}
	// Changed after the exchange, while the new key is being checked.
	back = h.approve(h.act("guest", "connect", "app", "tidings"), "allow")
	second.set(func() { second.reading = func() { h.act("owner", "add", "address", first.server.URL) } })
	if w := h.send("guest", http.MethodGet, back, nil); w.Code != http.StatusBadGateway || second.held() != 0 || h.state("guest", "tidings") != "ready" {
		t.Errorf("changed during the check: %d, %d held, %q", w.Code, second.held(), h.state("guest", "tidings"))
	}
}

func TestAppFormsAreGuarded(t *testing.T) {
	app := newConnectApp(t, "imvault")
	h := newAppsHarness(t, []suite.App{{ID: "imvault", URL: app.server.URL}}, nil)
	good := url.Values{"csrf": {token.SessionCSRF(h.cookies["owner"].Value, appsCSRFPurpose)}, "app": {"imvault"}}
	bad := url.Values{"csrf": {token.SessionCSRF(h.cookies["guest"].Value, appsCSRFPurpose)}, "app": {"imvault"}}
	for _, action := range []string{"add", "connect", "disconnect", "remove"} {
		if w := h.send("owner", http.MethodPost, "/settings/apps/"+action, bad); w.Code != http.StatusForbidden {
			t.Errorf("%s with another session's token: %d", action, w.Code)
		}
		if w := h.send("owner", http.MethodPost, "/settings/apps/"+action, good, "Origin", "https://evil.example"); w.Code != http.StatusForbidden {
			t.Errorf("%s from another site: %d", action, w.Code)
		}
	}
	if w := h.send("owner", http.MethodPost, "/settings/apps/connect", good, "Origin", "http://home.example"); w.Code != http.StatusConflict {
		t.Errorf("connect over plain http: %d", w.Code)
	}
	if w := h.act("owner", "connect", "app", "nope"); w.Code != http.StatusBadRequest {
		t.Errorf("unknown app: %d", w.Code)
	}
	if w := h.act("owner", "other", "app", "imvault"); w.Code != http.StatusNotFound {
		t.Errorf("unknown action: %d", w.Code)
	}
	page := h.send("owner", http.MethodGet, "/settings/apps", nil)
	if !strings.Contains(page.Header().Get("Content-Security-Policy"), "form-action 'self' "+app.server.URL) {
		t.Errorf("policy %q", page.Header().Get("Content-Security-Policy"))
	}
}

func TestAppsNeedSignIn(t *testing.T) {
	settings := openTestSettings(t, t.TempDir())
	service := NewService(terminalStore(t, "x"), Config{Addresses: settings.AppAddresses(nil, nil)})
	for path, want := range map[string]string{"/settings/apps": "OVERLOOK_PASSWORD_FILE", "/api/apps": `"signedIn":false`} {
		w := httptest.NewRecorder()
		service.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), "/settings/apps/add") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "http://localhost/settings/apps/add", strings.NewReader("address=https://a.example"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	service.ServeHTTP(httptest.NewRecorder(), r)
	if apps, err := service.addresses.list(t.Context()); err != nil || len(apps) != 0 {
		t.Errorf("an open Overlook stored %v, %v", apps, err)
	}
}

func TestTidingsFileConnectionsStayInTheFile(t *testing.T) {
	app := newConnectApp(t, "tidings")
	raw := app.newKey()
	app.keys[raw] = true
	h := newAppsHarness(t, []suite.App{{ID: "tidings", URL: app.server.URL}}, map[string]string{"owner": raw})
	if w := h.act("owner", "disconnect", "app", "tidings"); w.Code != http.StatusConflict || app.held() != 1 {
		t.Errorf("disconnect: %d, %d held", w.Code, app.held())
	}
	if w := h.send("owner", http.MethodGet, "/api/tidings/"+todayID, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "A story") {
		t.Errorf("shelf: %d %s", w.Code, w.Body)
	}
	bad := h.settings.AppAddresses([]suite.App{{ID: "tidings", URL: "http://read.example"}}, map[string]string{"owner": raw})
	if _, err := bad.open(t.Context()); err == nil || strings.Contains(err.Error(), raw) {
		t.Errorf("a cleartext address with a token file: %v", err)
	}
}

func TestTodayWidgets(t *testing.T) {
	app := newConnectApp(t, "tidings")
	h := newAppsHarness(t, []suite.App{{ID: "tidings", URL: app.server.URL}}, nil)
	if w := h.send("owner", http.MethodGet, "/api/tidings/"+todayID, nil); w.Code != http.StatusNotFound {
		t.Errorf("unconnected: %d", w.Code)
	}
	h.connectTo("owner", "tidings")
	if w := h.send("owner", http.MethodGet, "/api/tidings/"+todayID, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "A story") {
		t.Errorf("connected: %d %s", w.Code, w.Body)
	}
	if w := h.send("guest", http.MethodGet, "/api/tidings/"+todayID, nil); w.Code != http.StatusNotFound {
		t.Errorf("another account: %d", w.Code)
	}
	for _, kind := range []string{"weather", "feeds", "agenda", "headlines"} {
		if w := h.send("owner", http.MethodGet, "/api/"+kind+"/"+todayID, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", kind, w.Code)
		}
	}
	if ValidDashboardID(todayID) {
		t.Error("a saved widget could take Today's ID")
	}
	for _, id := range connectable {
		w, ok := todayWidget(id)
		if !ok {
			t.Errorf("no Today widget for %s", id)
		}
		if err := errors.Join(validateHubWidget(w)); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
}

func TestVisitsMarkTheEndOfTheLastOne(t *testing.T) {
	settings := openTestSettings(t, t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	for _, step := range []struct {
		account string
		after   time.Duration
		want    int64
	}{
		{"alex", 0, 0},
		{"alex", 10 * time.Minute, 0},
		{"alex", 39 * time.Minute, 0},
		{"alex", 69 * time.Minute, start.Add(39 * time.Minute).Unix()},
		{"alex", 80 * time.Minute, start.Add(39 * time.Minute).Unix()},
		{"sam", 80 * time.Minute, 0},
		{"alex", time.Minute, start.Add(39 * time.Minute).Unix()},
		{"alex", 24 * time.Hour, start.Add(80 * time.Minute).Unix()},
	} {
		got, err := settings.visit(t.Context(), step.account, start.Add(step.after))
		if err != nil || got != step.want {
			t.Errorf("%s after %v: %d %v, want %d", step.account, step.after, got, err, step.want)
		}
	}
	h := newAppsHarness(t, nil, nil)
	if w := h.send("owner", http.MethodPost, "/api/today/visit", nil); w.Code != http.StatusForbidden {
		t.Errorf("without the request header: %d", w.Code)
	}
	if w := h.send("owner", http.MethodPost, "/api/today/visit", nil, "X-Dashboard-Request", "1"); w.Code != http.StatusOK || w.Body.String() != "{\"since\":0}\n" {
		t.Errorf("visit: %d %s", w.Code, w.Body)
	}
}

func TestAppsSchemaUpgradesAndRefusesBadRows(t *testing.T) {
	directory := t.TempDir()
	settings := openTestSettings(t, directory)
	if _, err := settings.db.Exec("DROP TABLE app_addresses; DROP TABLE tidings_connections; DROP TABLE today_visits; PRAGMA user_version = 5"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded := openTestSettings(t, directory)
	var version int
	if err := upgraded.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != settingsVersion {
		t.Fatalf("version %d, %v", version, err)
	}
	good := "tds_" + strings.Repeat("a", 64)
	for name, statement := range map[string]string{
		"unknown app":   "INSERT INTO app_addresses VALUES('overlook','https://a.example',1)",
		"other scheme":  "INSERT INTO app_addresses VALUES('tidings','file:///etc/passwd',1)",
		"short token":   "INSERT INTO tidings_connections VALUES('alex','tds_aa','',1)",
		"other key":     "INSERT INTO tidings_connections VALUES('alex','imv_" + strings.Repeat("a", 64) + "','',1)",
		"no account":    "INSERT INTO tidings_connections VALUES('','" + good + "','',1)",
		"future visits": "INSERT INTO today_visits VALUES('alex',5,6)",
	} {
		if _, err := upgraded.db.Exec(statement); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
	if _, err := upgraded.db.Exec(fmt.Sprintf("INSERT INTO tidings_connections VALUES('alex','%s','alex',1)", good)); err != nil {
		t.Error(err)
	}
}

const homeSite = "http://192.168.1.20:8086"

// Overlook and an app on a home network, over plain HTTP throughout.
func TestAppsConnectOnAHomeNetwork(t *testing.T) {
	listed, err := connect.ParsePlainHTTP("overlook", "nas.local")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("address", func(t *testing.T) { connectAtHome(t, connect.HomeNetwork, homeSite, "192.168.1.30:8084") })
	t.Run("name", func(t *testing.T) { connectAtHome(t, listed, "http://nas.local:8086", "nas.local:8084") })
}

func connectAtHome(t *testing.T, plain connect.PlainHTTP, site, host string) {
	t.Helper()
	address := "http://" + host
	app := newConnectApp(t, "folkweave")
	h := newAppsHarnessAt(t, site, plain, []suite.App{{ID: "folkweave", URL: address}}, nil)
	if c := h.cookies["owner"]; c.Secure || !c.HttpOnly {
		t.Fatalf("a browser would drop this cookie over plain HTTP: %+v", c)
	}
	// The home address stands for the test server.
	transport := &http.Transport{DialContext: func(ctx context.Context, network, to string) (net.Conn, error) {
		if to != host {
			return nil, errors.New("dialed " + to)
		}
		return (&net.Dialer{}).DialContext(ctx, network, app.server.Listener.Addr().String())
	}}
	h.client.Transport = transport
	h.service.connect.HTTP = &http.Client{Transport: transport}
	h.service.apps().hubs.client("folkweave").client.Transport = transport

	page := h.send("owner", http.MethodGet, "/settings/apps", nil)
	if !strings.Contains(page.Header().Get("Content-Security-Policy"), "form-action 'self' "+address) || !strings.Contains(page.Body.String(), "Plain HTTP is allowed on this home network.") {
		t.Errorf("policy %q\n%s", page.Header().Get("Content-Security-Policy"), page.Body)
	}
	if w := h.connectTo("owner", "folkweave"); w.Code != http.StatusSeeOther || h.state("owner", "folkweave") != "connected" || app.held() != 1 {
		t.Fatalf("connect: %d %s", w.Code, w.Body)
	}
	if w := h.act("owner", "disconnect", "app", "folkweave"); w.Code != http.StatusOK || app.held() != 0 {
		t.Errorf("disconnect: %d, %d keys held", w.Code, app.held())
	}
}

func TestHomeNetworkIsOffByDefault(t *testing.T) {
	apps := []suite.App{{ID: "folkweave", URL: "http://192.168.1.30:8084"}, {ID: "imvault", URL: "https://photos.example"}}
	h := newAppsHarnessAt(t, homeSite, connect.ThisMachine, apps, nil)
	if !h.cookies["owner"].Secure {
		t.Error("a session may travel over plain HTTP")
	}
	if got := h.state("owner", "folkweave"); got != "unsafe" {
		t.Errorf("a plain address is %q", got)
	}
	if w := h.act("owner", "connect", "app", "imvault"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "OVERLOOK_HOME_HTTP=true") {
		t.Errorf("connecting from a plain address: %d %s", w.Code, w.Body)
	}
	if w := h.act("owner", "add", "address", "http://192.168.1.30:8085"); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "OVERLOOK_HOME_HTTP=true") {
		t.Errorf("adding a plain address: %d %s", w.Code, w.Body)
	}
	if page := h.send("owner", http.MethodGet, "/settings/apps", nil).Body.String(); strings.Contains(page, "Plain HTTP is allowed") {
		t.Error("the page says plain HTTP is allowed")
	}
}

// A name that isn't allowed yet is told how it can be, and a site's never is.
func TestAddingAnUnlistedHomeName(t *testing.T) {
	for _, test := range []struct {
		plain         connect.PlainHTTP
		address, want string
	}{
		{connect.ThisMachine, "http://nas.local:8085", "OVERLOOK_HOME_HTTP=nas.local."},
		{connect.HomeNetwork, "http://nas.local:8085", "OVERLOOK_HOME_HTTP with nas.local added to it."},
		{connect.HomeNetwork, "http://news.example.org", "OVERLOOK_HOME_HTTP allows."},
	} {
		h := newAppsHarnessAt(t, "https://overlook.example", test.plain, nil, nil)
		w := h.act("owner", "add", "address", test.address)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), test.want) {
			t.Errorf("%s: %d, want %q in %s", test.address, w.Code, test.want, w.Body)
		}
	}
}

// 127.0.0.1 on a phone is the phone.
func TestAppsOnThisMachineCannotConnectFromAnotherDevice(t *testing.T) {
	app := newConnectApp(t, "imvault")
	h := newAppsHarnessAt(t, homeSite, connect.HomeNetwork, []suite.App{{ID: "imvault", URL: app.server.URL}}, nil)
	if w := h.act("owner", "connect", "app", "imvault"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "only works on the machine it runs on") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestKeysTravelOnlyWhereAllowed(t *testing.T) {
	for address, want := range map[string][2]bool{
		"https://a.example": {true, true}, "http://127.0.0.1:1": {true, true}, "http://[::1]": {true, true},
		"http://192.168.1.2": {false, true}, "http://[fd12::1]:80": {false, true},
		"http://nas.local": {false, false}, "http://localhost": {false, false}, "http://8.8.8.8": {false, false}, "http://[fe80::1]": {false, false},
	} {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := [2]bool{carriesKeys(u, connect.ThisMachine), carriesKeys(u, connect.HomeNetwork)}; got != want {
			t.Errorf("%s: %v, want %v", address, got, want)
		}
	}
}
