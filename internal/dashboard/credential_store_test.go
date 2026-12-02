// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/ssh"
)

func TestCredentialSettingsEnrollAndRevokeWithoutRestart(t *testing.T) {
	owner, alice := terminalStore(t, "owner-only"), terminalStore(t, "alice-only")
	accounts := &Accounts{users: map[string]account{"owner": {store: owner}, "alice": {store: alice}}, sessions: map[string]accountSession{}}
	access, err := OpenTerminalAccess(t.Context(), t.TempDir(), "", accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	defer access.Close()
	service := NewService(owner, Config{Accounts: accounts, Terminal: access})
	browser := func(name string) *http.Cookie {
		rec := httptest.NewRecorder()
		if !accounts.issue(rec, httptest.NewRequest("GET", "https://overlook.example.org/", nil), name) {
			t.Fatal("could not issue test session")
		}
		return rec.Result().Cookies()[0]
	}
	aliceCookie, ownerCookie := browser("alice"), browser("owner")
	request := func(cookie *http.Cookie, action string, fields url.Values) *httptest.ResponseRecorder {
		method, path := "GET", "/settings/terminal"
		if action != "" {
			method, path = "POST", path+"/"+action
		}
		req := httptest.NewRequest(method, "https://overlook.example.org"+path, strings.NewReader(fields.Encode()))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		out := httptest.NewRecorder()
		service.ServeHTTP(out, req)
		return out
	}
	csrf := func(cookie *http.Cookie) string {
		return token.SessionCSRF(cookie.Value, "overlook-terminal-credentials")
	}
	if result := request(aliceCookie, "token", url.Values{"csrf": {csrf(ownerCookie)}, "label": {"script"}}); result.Code != 403 {
		t.Fatalf("cross-user CSRF accepted: %d", result.Code)
	}
	result := request(aliceCookie, "token", url.Values{"csrf": {csrf(aliceCookie)}, "label": {"script"}})
	match := regexp.MustCompile(`aria-label="New terminal token">([0-9a-f]{64})<`).FindStringSubmatch(result.Body.String())
	if result.Code != 200 || len(match) != 2 || result.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("could not create private token through Settings")
	}
	secret := match[1]
	if view := terminalRequest(service, "GET", "/terminal/widgets/notes", "curl/8.0", secret); view.Code != 200 ||
		!strings.Contains(view.Body.String(), "alice-only") || strings.Contains(view.Body.String(), "owner-only") {
		t.Fatal("a new token did not take effect for its own account")
	}
	if result := request(aliceCookie, "", nil); strings.Contains(result.Body.String(), secret) || strings.Contains(result.Body.String(), token.Hash(secret)) {
		t.Fatal("credential list displayed a token or digest")
	}
	client := httptest.NewRequest("POST", "https://overlook.example.org/settings/terminal/token", strings.NewReader("label=script"))
	client.Header.Set("Authorization", "Bearer "+secret)
	blocked := httptest.NewRecorder()
	service.ServeHTTP(blocked, client)
	if blocked.Code != http.StatusSeeOther {
		t.Fatal("read-only token can access enrollment")
	}
	entries, err := access.list(t.Context(), "alice")
	if err != nil || len(entries) != 1 {
		t.Fatalf("missing enrolled token: %v", err)
	}
	var saved string
	if err := access.db.QueryRow("SELECT value FROM terminal_credentials WHERE id=?", entries[0].ID).Scan(&saved); err != nil || saved != token.Hash(secret) {
		t.Fatal("SQLite did not store the token digest")
	}
	id := strconv.FormatInt(entries[0].ID, 10)
	if result := request(ownerCookie, "revoke", url.Values{"csrf": {csrf(ownerCookie)}, "id": {id}}); result.Code != 404 {
		t.Fatal("another account could revoke the token")
	}
	if result := request(aliceCookie, "revoke", url.Values{"csrf": {csrf(aliceCookie)}, "id": {id}}); result.Code != 303 {
		t.Fatal("token revocation failed")
	}
	if view := terminalRequest(service, "GET", "/terminal", "curl/8.0", secret); view.Code != 401 {
		t.Fatal("revoked token still works")
	}
	_, privateKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	public := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	for _, test := range []struct {
		cookie *http.Cookie
		status int
	}{{aliceCookie, 303}, {ownerCookie, 409}} {
		res := request(test.cookie, "key", url.Values{"csrf": {csrf(test.cookie)}, "label": {"laptop"}, "key": {public}})
		if res.Code != test.status {
			t.Fatalf("key enrollment returned %d, want %d", res.Code, test.status)
		}
	}
	fingerprint := ssh.FingerprintSHA256(signer.PublicKey())
	if name, id := access.lookup(t.Context(), "key", fingerprint); name != "alice" || id == 0 {
		t.Fatal("enrolled key has the wrong account")
	}
}

func TestLegacyCredentialsImportOnlyOnce(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "old.json")
	_, digest := token.New()
	raw := `{"users":[{"username":"owner","tokenHashes":["` + digest + `"]}]}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	access, err := OpenTerminalAccess(t.Context(), directory, path, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	name, id := access.lookup(t.Context(), "token", digest)
	if name != "owner" || id == 0 {
		t.Fatal("legacy credential did not migrate")
	}
	if ok, err := access.revoke(t.Context(), name, id); err != nil || !ok {
		t.Fatalf("could not revoke imported token: %v", err)
	}
	if err := access.Close(); err != nil {
		t.Fatal(err)
	}
	access, err = OpenTerminalAccess(t.Context(), directory, path, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer access.Close()
	if _, id := access.lookup(t.Context(), "token", digest); id != 0 {
		t.Fatal("legacy file restored a revoked credential")
	}
}
