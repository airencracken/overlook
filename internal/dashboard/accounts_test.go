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

	"github.com/airencracken/comfylib/clientip"
	"github.com/airencracken/comfylib/connect"
	"golang.org/x/crypto/bcrypt"
)

func TestNamedAccountsKeepDashboardsSeparate(t *testing.T) {
	directory := t.TempDir()
	owner, err := openTestDashboard(t, directory, nil)
	if err != nil {
		t.Fatal(err)
	}
	previous := owner.Snapshot()
	previous.Pages[0].Name = "Owner's dashboard before the upgrade"
	previous.Palette = "slate"
	previous.Providers.Weather = "off"
	previous.Pages[0].Widgets = append(previous.Pages[0].Widgets, Widget{ID: "owner-feed", Kind: "feed", Title: "Owner feed", FeedURL: "https://www.example.net/feed"})
	if _, err := owner.Save(previous); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(directory, "users.txt")
	const ownerPass, guestPass = "fixture-owner-password", "fixture-guest-password"
	var lines strings.Builder
	for name, secret := range map[string]string{"owner": ownerPass, "guest": guestPass} {
		hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
		if err != nil {
			t.Fatal(err)
		}
		lines.WriteString(name + ":" + string(hash) + "\n")
	}
	if err := os.WriteFile(filePath, []byte(lines.String()), 0600); err != nil {
		t.Fatal(err)
	}
	accounts, err := OpenAccounts(filePath, owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(owner, Config{Accounts: accounts})
	request := func(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost:8086"+path, strings.NewReader(body))
		if method == http.MethodPost {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if method == http.MethodPut {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-Dashboard-Request", "1")
		}
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	login := func(username, secret string, expected int) *http.Cookie {
		t.Helper()
		start := request(http.MethodGet, "/login", "")
		if start.Code != 200 || !strings.Contains(start.Body.String(), "Sign in") {
			t.Fatalf("unexpected sign in page %d %s", start.Code, start.Body)
		}
		cookies := start.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != loginCookie || !cookies[0].HttpOnly {
			t.Fatalf("unexpected login cookies %v", cookies)
		}
		csrf := cookies[0]
		form := url.Values{"csrf": {csrf.Value}, "user": {username}, "password": {secret}}
		result := request(http.MethodPost, "/login", form.Encode(), csrf)
		if result.Code != expected {
			t.Fatalf("unexpected login status %d, want %d", result.Code, expected)
		}
		for _, cookie := range result.Result().Cookies() {
			if cookie.Name == sessionCookie {
				if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
					t.Fatalf("unsafe session attributes %v", cookie)
				}
				return cookie
			}
		}
		return nil
	}
	if login("guest", ownerPass, 401) != nil {
		t.Fatal("incorrect password issued a session")
	}
	ownerCookie := login("owner", ownerPass, 303)
	guestCookie := login("guest", guestPass, 303)
	if ownerCookie == nil || guestCookie == nil || ownerCookie.Value == guestCookie.Value {
		t.Fatalf("unexpected session cookies owner=%t guest=%t", ownerCookie != nil, guestCookie != nil)
	}
	for _, tc := range []struct {
		path string
		code int
	}{
		{"/", 303}, {"/api/dashboard", 401}, {"/api/export", 401}, {"/api/places?q=Paris", 401},
		{"/api/weather/weather", 401}, {"/api/providers", 401}, {"/api/search-providers", 401}, {"/static/comfyware/palettes.css", 200},
	} {
		if response := request(http.MethodGet, tc.path, ""); response.Code != tc.code {
			t.Errorf("anonymous %s status %d, want %d", tc.path, response.Code, tc.code)
		}
	}
	if response := request(http.MethodPost, "/login", "user=owner&password="+ownerPass); response.Code != 403 {
		t.Fatal("login without a CSRF token was accepted")
	}
	if response := request(http.MethodGet, "/api/feeds/owner-feed", "", guestCookie); response.Code != 404 {
		t.Fatal("guest could access a widget that belongs to owner")
	}
	ownerBackup := request(http.MethodGet, "/api/export", "", ownerCookie)
	guestBackup := request(http.MethodGet, "/api/export?user=owner", "", guestCookie)
	if !strings.Contains(ownerBackup.Body.String(), "Owner's dashboard") || strings.Contains(guestBackup.Body.String(), "Owner's dashboard") {
		t.Fatal("existing data was lost or visible to the guest account")
	}
	var newGuest Dashboard
	if err := json.Unmarshal(guestBackup.Body.Bytes(), &newGuest); err != nil {
		t.Fatal(err)
	}
	if newGuest.Providers.Weather != "" {
		t.Fatal("guest inherited the owner’s provider preferences")
	}
	newGuest.Pages[0].Name = "Guest's private dashboard"
	body, err := json.Marshal(newGuest)
	if err != nil {
		t.Fatal(err)
	}
	if response := request(http.MethodPut, "/api/dashboard?user=owner", string(body), guestCookie); response.Code != 200 {
		t.Fatalf("guest could not edit their own dashboard: %s", response.Body)
	}
	if owner.Snapshot().Pages[0].Name != previous.Pages[0].Name {
		t.Fatal("guest was able to change the owner dashboard")
	}
	reopened, err := openTestSettings(t, directory).dashboard(t.Context(), "guest", nil)
	if err != nil || reopened.Snapshot().Pages[0].Name != newGuest.Pages[0].Name {
		t.Fatalf("guest's change was not stored separately: %v", err)
	}
	if response := request(http.MethodPost, "/logout", "csrf=wrong", guestCookie); response.Code != 403 {
		t.Fatal("logout without a valid CSRF token was accepted")
	}
	r := httptest.NewRequest(http.MethodGet, "http://localhost/", nil)
	r.AddCookie(guestCookie)
	guest, ok := accounts.lookup(r)
	if !ok {
		t.Fatal("guest session disappeared")
	}
	if response := request(http.MethodPost, "/logout", url.Values{"csrf": {guest.Logout}}.Encode(), guestCookie); response.Code != 303 {
		t.Fatal("guest could not sign out")
	}
	if response := request(http.MethodGet, "/api/dashboard", "", guestCookie); response.Code != 401 {
		t.Fatal("signed-out session remained usable")
	}
	if response := request(http.MethodGet, "/api/dashboard", "", ownerCookie); response.Code != 200 {
		t.Fatal("guest signing out affected the owner session")
	}
}

func TestRosterRejectsUnsafeEntries(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("fixture-username-password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", "../guest:" + string(hash), "owner:plaintext", "owner:" + string(hash) + "\nowner:" + string(hash)} {
		if _, err := userHashes(text); err == nil {
			t.Fatal("accepted an empty or unsafe user file")
		}
	}
	w := httptest.NewRecorder()
	(&Accounts{}).setAuthCookie(w, httptest.NewRequest(http.MethodGet, "http://overlook.example.net/login", nil), sessionCookie, "/", "value", 60)
	if cookies := w.Result().Cookies(); len(cookies) != 1 || !cookies[0].Secure {
		t.Fatal("remote sessions must use Secure cookies behind HTTPS proxies")
	}
}

func TestCookiesFollowTheHomeNetworkSetting(t *testing.T) {
	trusted, err := clientip.ParseTrusted("192.0.2.1", "OVERLOOK_TRUSTED_PROXIES") // httptest's visitor
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, host, proto string
		plain             connect.PlainHTTP
		secure            bool
	}{
		{"off", "192.168.1.20:8086", "", connect.ThisMachine, true},
		{"on", "192.168.1.20:8086", "", connect.HomeNetwork, false},
		{"on, through an HTTPS proxy at home", "192.168.1.20", "https", connect.HomeNetwork, true},
		{"on, at a public name", "overlook.example.net", "", connect.HomeNetwork, true},
		{"on, at a local name", "nas.local:8086", "", connect.HomeNetwork, true},
		{"this machine", "127.0.0.1:8086", "", connect.ThisMachine, false},
	} {
		accounts := &Accounts{proxies: clientip.Resolver{Trusted: trusted}}
		accounts.AllowPlainHTTP(test.plain)
		r := httptest.NewRequest(http.MethodGet, "/login", nil)
		r.Host = test.host
		if test.proto != "" {
			r.Header.Set("X-Forwarded-Proto", test.proto)
		}
		w := httptest.NewRecorder()
		accounts.setAuthCookie(w, r, sessionCookie, "/", "value", 60)
		if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].Secure != test.secure {
			t.Errorf("%s: %+v", test.name, cookies)
		}
	}
}

func TestHomeNetworkBaseAddress(t *testing.T) {
	for raw, want := range map[string][2]bool{"https://a.example": {true, true}, "http://localhost:8086": {true, true}, "http://192.168.1.20:8086": {false, true}, "http://nas.local": {false, false}, "http://8.8.8.8": {false, false}} {
		if got := [2]bool{validSharedBaseURL(raw, connect.ThisMachine), validSharedBaseURL(raw, connect.HomeNetwork)}; got != want {
			t.Errorf("%s: %v, want %v", raw, got, want)
		}
	}
}
