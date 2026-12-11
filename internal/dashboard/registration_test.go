// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airencracken/comfylib/invitation"
	"github.com/airencracken/comfylib/ratelimit"
	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/bcrypt"
)

const registrationOrigin = "https://overlook.example.test"
const registrationPassword = "fixture password for testing"

func testRegistration(t *testing.T) (*Accounts, *Store, string) {
	t.Helper()
	dir := t.TempDir()
	owner := terminalStoreIn(t, dir, "private owner note")
	hash, err := bcrypt.GenerateFromPassword([]byte(registrationPassword), 10)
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
	return accounts, owner, dir
}

func registrationRequest(handler http.Handler, method, path, origin string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, registrationOrigin+path, strings.NewReader(form.Encode()))
	r.Header.Set("Origin", origin)
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func testSession(t *testing.T, accounts *Accounts, name string) *http.Cookie {
	t.Helper()
	w := httptest.NewRecorder()
	if !accounts.issue(w, httptest.NewRequest(http.MethodGet, registrationOrigin, nil), name) {
		t.Fatalf("could not open %s session", name)
	}
	return w.Result().Cookies()[0]
}

func TestRegistrationRoutesAndModes(t *testing.T) {
	accounts, owner, dir := testRegistration(t)
	handler := NewService(owner, Config{Accounts: accounts})
	get := func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		return registrationRequest(handler, http.MethodGet, path, "", nil, cookies...)
	}
	post := func(path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		return registrationRequest(handler, http.MethodPost, path, registrationOrigin, form, cookie)
	}
	admin := testSession(t, accounts, "marcus")
	csrf := token.SessionCSRF(admin.Value, "overlook-invitations")
	if w := get("/settings/invitations", admin); w.Code != 200 || !strings.Contains(w.Body.String(), `value="invite" selected`) {
		t.Fatalf("renamed owner did not see the default policy: %d %q", w.Code, w.Body)
	}
	if w := get("/settings/invitations"); w.Code != 303 {
		t.Fatalf("anonymous invitation settings returned %d", w.Code)
	}
	join := func(code, user string) *httptest.ResponseRecorder {
		t.Helper()
		page := get("/join?code=" + url.QueryEscape(code))
		if page.Code != 200 || page.Header().Get("Referrer-Policy") != "strict-origin" || page.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("join page did not protect its invitation: %d %v", page.Code, page.Header())
		}
		cookie := page.Result().Cookies()[0]
		return post("/join", url.Values{"csrf": {cookie.Value}, "code": {code}, "user": {user}, "password": {registrationPassword}}, cookie)
	}
	if w := join("", "guest"); w.Code != 422 {
		t.Fatalf("default mode accepted an uninvited signup: %d", w.Code)
	}
	if w := post("/settings/invitations/create", url.Values{"csrf": {csrf}, "expires_days": {"3651"}}, admin); w.Code != 422 {
		t.Fatalf("out-of-range expiry returned %d", w.Code)
	}
	created := post("/settings/invitations/create", url.Values{"csrf": {csrf}, "expires_days": {"0"}, "label": {"Guest"}}, admin)
	const linkPrefix = registrationOrigin + "/join?code="
	_, after, ok := strings.Cut(created.Body.String(), linkPrefix)
	code, _, _ := strings.Cut(after, `"`)
	if created.Code != 200 || !ok || !tokenShape(code) || !strings.Contains(created.Body.String(), "No expiry") {
		t.Fatalf("valid invitation did not produce a shareable link: %d %q", created.Code, created.Body)
	}
	if w := get("/settings/invitations", admin); strings.Contains(w.Body.String(), code) {
		t.Fatal("invitation secret was displayed again")
	}
	var digest string
	if err := accounts.registration.db.QueryRow("SELECT token_hash FROM invitations").Scan(&digest); err != nil || digest != token.Hash(code) {
		t.Fatalf("registration stored the wrong token digest: %v", err)
	}
	if w := join(code, "marcus"); w.Code != 422 {
		t.Fatalf("duplicate username accepted: %d", w.Code)
	}
	if w := join(code, "guest"); w.Code != 303 || w.Header().Get("Location") != "/login?joined=1" {
		t.Fatalf("duplicate username spent the invitation or guest could not join: %d", w.Code)
	}
	if w := join(code, "other"); w.Code != 422 {
		t.Fatalf("used invitation accepted: %d", w.Code)
	}
	login := get("/login")
	loginCookie := login.Result().Cookies()[0]
	signedIn := post("/login", url.Values{"csrf": {loginCookie.Value}, "user": {"guest"}, "password": {registrationPassword}}, loginCookie)
	if signedIn.Code != 303 {
		t.Fatalf("registered member could not sign in: %d", signedIn.Code)
	}
	guest := signedIn.Result().Cookies()[0]
	if w := get("/api/dashboard", guest); w.Code != 200 || strings.Contains(w.Body.String(), "private owner note") {
		t.Fatalf("registered account could not open a private dashboard: %d", w.Code)
	}
	if w := post("/settings/invitations/mode", url.Values{"csrf": {token.SessionCSRF(guest.Value, "overlook-invitations")}, "mode": {"open"}}, guest); w.Code != 403 {
		t.Fatalf("guest could access invitation settings: %d", w.Code)
	}
	for _, cases := range []struct{ mode, origin, csrf string }{{"open", "https://foreign.test", csrf}, {"open", registrationOrigin, "bad"}} {
		w := registrationRequest(handler, http.MethodPost, "/settings/invitations/mode", cases.origin, url.Values{"csrf": {cases.csrf}, "mode": {cases.mode}}, admin)
		if w.Code != 403 {
			t.Fatalf("unsafe mode change accepted: %d", w.Code)
		}
	}
	if w := post("/settings/invitations/mode", url.Values{"csrf": {csrf}, "mode": {"open"}}, admin); w.Code != 303 {
		t.Fatalf("owner could not open registration: %d", w.Code)
	}
	if w := join("", "another"); w.Code != 303 {
		t.Fatalf("open registration required an invite: %d", w.Code)
	}
	if w := post("/settings/invitations/mode", url.Values{"csrf": {csrf}, "mode": {"closed"}}, admin); w.Code != 303 {
		t.Fatalf("owner could not close registration: %d", w.Code)
	}
	if w := get("/join"); w.Code != 404 {
		t.Fatalf("closed registration exposed a signup form: %d", w.Code)
	}
	if mode, err := accounts.registration.mode(t.Context()); err != nil || mode != joinClosed {
		t.Fatalf("closed policy was not persisted: %s, %v", mode, err)
	}
	if names, err := RegisteredAccountNames(dir); err != nil || strings.Join(names, ",") != "another,guest" {
		t.Fatalf("registered accounts were not persisted: %v, %v", names, err)
	}
}

func TestRegistrationInviteRedemptionIsAtomic(t *testing.T) {
	accounts, _, _ := testRegistration(t)
	r := accounts.registration
	if err := accounts.joinAccount(t.Context(), "uninvited", registrationPassword, ""); !errors.Is(err, errInvite) {
		t.Fatalf("invite-only mode created an uninvited account: %v", err)
	}
	code, err := r.invite(t.Context(), "Concurrent", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A failed dashboard initialization rolls back the invitation consumption.
	if _, err := r.db.Exec(`CREATE TRIGGER reject_dashboard BEFORE INSERT ON dashboard_documents
		BEGIN SELECT RAISE(ABORT,'test dashboard failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := accounts.joinAccount(t.Context(), "broken", registrationPassword, code); err == nil {
		t.Fatal("signup continued after it failed to make a private dashboard")
	}
	var enrolled, used int
	if err := r.db.QueryRow(`SELECT (SELECT count(*) FROM registered_accounts WHERE username='broken'),
		(SELECT used FROM invitations WHERE token_hash=?)`, token.Hash(code)).Scan(&enrolled, &used); err != nil || enrolled != 0 || used != 0 {
		t.Fatalf("failed signup changed the registration database: enrolled %d, invite used %d, %v", enrolled, used, err)
	}
	if _, err := r.db.Exec("DROP TRIGGER reject_dashboard"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, name := range []string{"first", "second"} {
		wg.Go(func() { results <- accounts.joinAccount(t.Context(), name, registrationPassword, code) })
	}
	wg.Wait()
	close(results)
	passed, refused := 0, 0
	for err := range results {
		if err == nil {
			passed++
		} else if errors.Is(err, errInvite) {
			refused++
		} else {
			t.Errorf("unexpected redemption failure: %v", err)
		}
	}
	if passed != 1 || refused != 1 {
		t.Fatalf("redemption was not single-use: %d succeeded, %d refused", passed, refused)
	}
}

func TestRegistrationRejectsClosedExpiredAndRevokedInvitations(t *testing.T) {
	accounts, _, _ := testRegistration(t)
	r := accounts.registration
	for _, test := range []struct {
		label  string
		expiry *time.Time
		revoke bool
	}{
		{"expired", invitation.ExpiresAt(time.Now(), -1), false},
		{"revoked", invitation.ExpiresAt(time.Now(), 1), true},
	} {
		code, err := r.invite(t.Context(), test.label, test.expiry)
		if err != nil {
			t.Fatal(err)
		}
		if test.revoke {
			entries, err := r.invites(t.Context(), time.Now(), invitation.Browse{})
			if err != nil || len(entries) == 0 {
				t.Fatalf("could not load recent invites: %v", err)
			}
			if err := r.revoke(t.Context(), entries[0].ID); err != nil {
				t.Fatal(err)
			}
		}
		if err := accounts.joinAccount(t.Context(), "guest", registrationPassword, code); !errors.Is(err, errInvite) {
			t.Fatalf("%s invitation was accepted: %v", test.label, err)
		}
	}
	if err := r.setMode(t.Context(), "invalid"); err == nil {
		t.Fatal("registration schema accepted an invalid policy")
	}
	if err := r.setMode(t.Context(), joinClosed); err != nil {
		t.Fatal(err)
	}
	if err := accounts.joinAccount(t.Context(), "guest", registrationPassword, ""); !errors.Is(err, errJoinClosed) {
		t.Fatalf("registration did not recheck policy at redemption: %v", err)
	}
}

func TestRegistrationRejectsAdversarialForms(t *testing.T) {
	accounts, owner, _ := testRegistration(t)
	accounts.registration.attempts = ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 1, Interval: time.Minute, Capacity: 2, RejectNew: true})
	handler := NewService(owner, Config{Accounts: accounts})
	page := registrationRequest(handler, "GET", "/join?code=%3Cscript%3E", "", nil)
	if strings.Contains(page.Body.String(), "<script>") {
		t.Fatal("join request reflected untrusted HTML")
	}
	cookie := page.Result().Cookies()[0]
	form := url.Values{"csrf": {cookie.Value}, "user": {"../owner"}, "password": {registrationPassword}}
	if w := registrationRequest(handler, "POST", "/join", "https://other.test", form, cookie); w.Code != 403 {
		t.Fatalf("foreign origin could submit a signup form: %d", w.Code)
	}
	if w := registrationRequest(handler, "POST", "/join", registrationOrigin, form, cookie); w.Code != 422 {
		t.Fatalf("invalid registration returned %d", w.Code)
	}
	if w := registrationRequest(handler, "POST", "/join", registrationOrigin, form, cookie); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("registration limit not enforced: %d", w.Code)
	}
}

func TestRegisteredAccountRecoveryPreservesDashboard(t *testing.T) {
	accounts, _, dir := testRegistration(t)
	if err := accounts.registration.setMode(t.Context(), joinOpen); err != nil {
		t.Fatal(err)
	}
	if err := accounts.joinAccount(t.Context(), "alex", registrationPassword, ""); err != nil {
		t.Fatal(err)
	}
	user, _ := accounts.findAccount("alex")
	if err := accounts.registration.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ChangeRegisteredAccount(dir, "alex", "sam", ""); err != nil {
		t.Fatal(err)
	}
	const newPassword = "a different test password"
	if err := ChangeRegisteredAccount(dir, "sam", "sam", newPassword); err != nil {
		t.Fatal(err)
	}
	localFile := filepath.Join(dir, "users-file")
	owner, err := openTestDashboard(t, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := OpenAccounts(localFile, owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.OpenRegistration(registrationOrigin, "", nil); err != nil {
		t.Fatal(err)
	}
	restored, ok := loaded.findAccount("sam")
	if !ok || restored.key != user.key || restored.store.key != user.store.key ||
		bcrypt.CompareHashAndPassword(restored.hash, []byte(newPassword)) != nil {
		t.Error("account rename or reset broke its password or dashboard binding")
	}
	if mode, err := loaded.registration.mode(t.Context()); err != nil || mode != joinOpen {
		t.Errorf("registration setting did not survive restart: %q %v", mode, err)
	}
	if err := owner.settings.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRegisteredAccount(dir, "sam"); err != nil {
		t.Fatal(err)
	}
	if names, err := RegisteredAccountNames(dir); err != nil || len(names) != 0 {
		t.Errorf("removed account is still enrolled: %v %v", names, err)
	}
	var preserved string
	if err := openTestSettings(t, dir).db.QueryRow("SELECT account_key FROM dashboard_documents WHERE account_key=?", user.key).Scan(&preserved); err != nil {
		t.Errorf("revoking access lost the dashboard: %v", err)
	}
}

func TestOlderInvitationsStayManageable(t *testing.T) {
	accounts, owner, _ := testRegistration(t)
	reg := accounts.registration
	handler := NewService(owner, Config{Accounts: accounts})
	admin := testSession(t, accounts, "marcus")
	const path = "/settings/invitations"
	get := func(query string) string {
		return registrationRequest(handler, "GET", path+query, "", nil, admin).Body.String()
	}
	raw, err := reg.invite(t.Context(), "Oldest", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<100)
 INSERT INTO invitations(token_hash,label,used) SELECT lower(hex(randomblob(32))),'Spent',1 FROM n`); err != nil {
		t.Fatal(err)
	}
	if body := get(""); strings.Contains(body, "Oldest") || !strings.Contains(body, path+"?start=1") {
		t.Fatal("missing next page or unbounded invitation list")
	}
	for _, q := range []string{"?start=1", "?open=1"} {
		if body := get(q); !strings.Contains(body, "Oldest") || strings.Contains(body, raw) || strings.Contains(body, "Spent") {
			t.Fatal("incorrect or unsafe invitation view", q)
		}
	}
	csrf := token.SessionCSRF(admin.Value, "overlook-invitations")
	w := registrationRequest(handler, "POST", path+"/revoke", registrationOrigin, url.Values{"id": {"1"}, "csrf": {csrf}}, admin)
	if w.Code != 303 || strings.Contains(get("?open=1"), "Oldest") {
		t.Fatal("revocation failed")
	}
	if err := accounts.joinAccount(t.Context(), "oldinvite", registrationPassword, raw); !errors.Is(err, errInvite) {
		t.Fatal("revoked invitation was accepted", err)
	}
}
