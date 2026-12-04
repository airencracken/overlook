// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/token"
)

func TestSharedSignInIsOptional(t *testing.T) {
	for _, key := range []string{"ISSUER", "CLIENT_ID", "CLIENT_SECRET"} {
		t.Setenv("OVERLOOK_SHARED_"+key, "")
	}
	dir := t.TempDir()
	db, err := OpenSharedSignIn(dir, "", nil)
	if err != nil || db != nil {
		t.Fatal("local-only mode opened identity storage", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "shared-identities.db")); !os.IsNotExist(err) {
		t.Fatal("local-only mode created identity storage", err)
	}
	store, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, Config{Accounts: &Accounts{}})
	for path, want := range map[string]int{"/login": 200, "/auth/shared/start": 303, "/api/dashboard": 401} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		if w.Code != want || strings.Contains(w.Body.String(), "/auth/shared/start") {
			t.Fatalf("local-only %s returned %d", path, w.Code)
		}
	}
	t.Setenv("OVERLOOK_SHARED_ISSUER", "https://id.example.test")
	if _, err := OpenSharedSignIn(dir, "", nil); err == nil || !strings.Contains(err.Error(), "OVERLOOK_SHARED_CLIENT_ID") {
		t.Fatal("partial shared sign-in configuration was accepted", err)
	}
	t.Setenv("OVERLOOK_SHARED_CLIENT_ID", "overlook")
	t.Setenv("OVERLOOK_SHARED_CLIENT_SECRET", "test-only-secret")
	if _, err := OpenSharedSignIn(dir, "https://overlook.example.test", nil); err == nil || !strings.Contains(err.Error(), "OVERLOOK_USERS_FILE") {
		t.Fatal("shared sign-in without named accounts was accepted", err)
	}
	for _, base := range []string{
		"http://overlook.example.test", "https://overlook.example.test/page", "https://overlook.example.test/?a=1",
		"https://user:password@overlook.example.test", "https://overlook.example.test:65536", "https://overlook.example.test/#",
	} {
		if _, err := OpenSharedSignIn(dir, base, &Accounts{}); err == nil || !strings.Contains(err.Error(), "OVERLOOK_BASE_URL") {
			t.Fatalf("expected to reject base URL %q, got %v", base, err)
		}
	}
}

func TestSharedSignInRoutesAndIdentityRoster(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			t.Errorf("unexpected issuer request to %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		issuer := "http://" + r.Host
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
			"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys",
		})
	}))
	t.Cleanup(provider.Close)
	issuer := provider.URL
	t.Setenv("OVERLOOK_SHARED_ISSUER", issuer)
	t.Setenv("OVERLOOK_SHARED_CLIENT_ID", "fixture")
	t.Setenv("OVERLOOK_SHARED_CLIENT_SECRET", "test-only-secret")
	dir := t.TempDir()
	store, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	accounts := &Accounts{users: map[string]account{"owner": {store: store}, "guest": {store: store}}, sessions: map[string]accountSession{}}
	db, err := OpenSharedSignIn(dir, "http://localhost:8086", accounts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	handler := NewHandler(store, Config{Accounts: accounts})
	request := func(method, path, form string, cookies []*http.Cookie, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost:8086"+path, strings.NewReader(form))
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
	local := httptest.NewRecorder()
	accounts.issue(local, httptest.NewRequest(http.MethodGet, "http://localhost:8086/", nil), "owner")
	cookies := local.Result().Cookies()
	page := request("GET", "/auth/shared/manage", "", cookies, "")
	if page.Code != 200 || !strings.Contains(page.Body.String(), "<strong>Overlook</strong>") ||
		!strings.Contains(page.Body.String(), "Return to your dashboard") ||
		!strings.Contains(page.Header().Get("Content-Security-Policy"), "form-action 'self' "+issuer+";") {
		t.Fatalf("unexpected account-link page %d", page.Code)
	}
	form := url.Values{"csrf": {token.SessionCSRF(cookies[0].Value, "overlook-shared-sign-in")}}.Encode()
	for _, tc := range []struct {
		path, form, origin string
		want               int
	}{
		{"/auth/shared/link", form, "https://other.example.test", 403},
		{"/auth/shared/link", "csrf=bad", "http://localhost:8086", 403},
		{"/auth/shared/unlink", form + "&csrf=bad", "http://localhost:8086", 403},
	} {
		if w := request("POST", tc.path, tc.form, cookies, tc.origin); w.Code != tc.want {
			t.Errorf("%s returned %d", tc.path, w.Code)
		}
	}
	link := request("POST", "/auth/shared/link", form, cookies, "http://localhost:8086")
	destination, err := url.Parse(link.Header().Get("Location"))
	if err != nil || link.Code != 303 || destination.Query().Get("code_challenge_method") != "S256" ||
		destination.Query().Get("redirect_uri") != "http://localhost:8086/auth/shared/callback" ||
		destination.Query().Get("client_secret") != "" {
		t.Fatalf("unexpected authorization request: %d, %v", link.Code, err)
	}
	if w := request("GET", "/auth/shared/callback?state=wrong&code=bad", "", cookies, ""); w.Code != 400 {
		t.Fatal("callback without its state cookie succeeded")
	}

	var id int64
	if err := db.QueryRow("SELECT id FROM users WHERE username='guest'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO comfy_identities VALUES(?,?,?)", issuer, "fixture-subject", id); err != nil {
		t.Fatal(err)
	}
	stable, err := syncIdentityUsers(db, accounts.users)
	if err != nil || stable["guest"] != id {
		t.Fatal("restart changed a linked account id", err)
	}
	if _, err := syncIdentityUsers(db, map[string]account{"owner": {}}); err != nil {
		t.Fatal(err)
	}
	readded, err := syncIdentityUsers(db, accounts.users)
	var remaining int
	queryErr := db.QueryRow("SELECT COUNT(*) FROM comfy_identities").Scan(&remaining)
	if err != nil || queryErr != nil || readded["guest"] == id || remaining != 0 {
		t.Fatal("removed account inherited its previous identity on re-add", err, queryErr)
	}
	registration, err := accounts.OpenRegistration(dir, "http://localhost:8086", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { registration.Close() })
	if err := accounts.joinAccount(t.Context(), "new-member", registrationPassword, ""); err != errInvite {
		t.Fatalf("the configured issuer changed the invitation requirement: %v", err)
	}
	code, err := accounts.registration.invite(t.Context(), "New member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.joinAccount(t.Context(), "new-member", registrationPassword, code); err != nil {
		t.Fatal(err)
	}
	newMember := testSession(t, accounts, "new-member")
	if w := request("GET", "/auth/shared/manage", "", []*http.Cookie{newMember}, ""); w.Code != 200 {
		t.Fatalf("newly invited member could not link an identity before restart: %d", w.Code)
	}
	newAccount, _ := accounts.findAccount("new-member")
	if err := db.QueryRow("SELECT id FROM users WHERE username=?", newAccount.key).Scan(&id); err != nil {
		t.Fatalf("identity roster did not add the stable account key: %v", err)
	}
}
