// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/bcrypt"
)

const originalPassword = "original account password"

func fixtureUser(t *testing.T, dir string) (string, string) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(originalPassword), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "users.txt")
	if err := os.WriteFile(path, []byte("# test accounts\nowner:"+string(hash)+"\nguest:"+string(hash)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path, string(hash)
}

func TestRenameAccountKeepsDashboardTerminalCredentialsAndIdentity(t *testing.T) {
	dir := t.TempDir()
	path, _ := fixtureUser(t, dir)
	t.Setenv("OVERLOOK_SHARED_ISSUER", "https://issuer.example.test")
	t.Setenv("OVERLOOK_SHARED_CLIENT_ID", "overlook")
	t.Setenv("OVERLOOK_SHARED_CLIENT_SECRET", "fixture-secret")
	const base = "https://overlook.example.test"
	store, err := openTestDashboard(t, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	view := store.Snapshot()
	view.Pages[0].Name = "Original dashboard"
	if _, err := store.Save(view); err != nil {
		t.Fatal(err)
	}
	accounts, err := OpenAccounts(path, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := OpenTerminalAccess(t.Context(), dir, "", accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	value, digest := token.New()
	if ok, err := terminal.enroll(t.Context(), "owner", "token", "shell", digest); err != nil || !ok {
		t.Fatalf("token enrollment failed: %v", err)
	}
	terminal.Close()
	db, err := OpenSharedSignIn(dir, base, accounts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO comfy_identities SELECT ?,?,id FROM users WHERE username='owner'", "https://issuer.example.test", "fixture"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if err := ChangeAccount(path, "owner", "personal", ""); err != nil {
		t.Fatal(err)
	}
	if names, err := AccountNames(path); err != nil || !slices.Equal(names, []string{"guest", "personal"}) {
		t.Fatalf("unexpected names: %v, %v", names, err)
	}
	accounts, err = OpenAccounts(path, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err = OpenTerminalAccess(t.Context(), dir, "", accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	db, err = OpenSharedSignIn(dir, base, accounts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var key string
	if err := db.QueryRow("SELECT u.username FROM comfy_identities c JOIN users u ON u.id=c.user_id WHERE c.subject='fixture'").Scan(&key); err != nil || key != "owner" {
		t.Fatalf("linked identity did not survive rename: %q, %v", key, err)
	}
	service := NewService(store, Config{
		Accounts: accounts, Terminal: terminal, TaskSources: []TaskSource{{ID: "private", Users: []string{"owner"}}},
	})
	request := httptest.NewRequest(http.MethodGet, base+"/terminal?format=text", nil)
	request.Header.Set("Authorization", "Bearer "+value)
	result := httptest.NewRecorder()
	service.ServeHTTP(result, request)
	if result.Code != http.StatusOK || !strings.Contains(result.Body.String(), "Original dashboard") {
		t.Fatalf("existing bearer token lost its dashboard: %d", result.Code)
	}
	v, ok := service.accountViewer("personal")
	if !ok || len(service.allowedTaskSources(v)) != 1 {
		t.Fatal("the renamed account lost its task source")
	}
	if _, ok := service.accountViewer("owner"); ok {
		t.Fatal("old username remained available for SSH login")
	}

	for _, tc := range []struct {
		name string
		want int
	}{{"owner", 401}, {"personal", 303}} {
		w := httptest.NewRecorder()
		service.ServeHTTP(w, httptest.NewRequest("GET", base+"/login", nil))
		csrf := w.Result().Cookies()[0]
		form := url.Values{"user": {tc.name}, "csrf": {csrf.Value}, "password": {originalPassword}}
		req := httptest.NewRequest("POST", base+"/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(csrf)
		w = httptest.NewRecorder()
		service.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("login as %s returned %d, want %d", tc.name, w.Code, tc.want)
		}
	}
}

func TestAccountChangesValidateAndPreserveFile(t *testing.T) {
	path, hash := fixtureUser(t, t.TempDir())
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, next := range []string{"../other", "guest", "guest\nowner", "OWNER", strings.Repeat("x", 33)} {
		if err := ChangeAccount(path, "owner", next, ""); err == nil {
			t.Fatalf("accepted malformed or existing username %q", next)
		}
	}
	if err := ChangeAccount(path, "unknown", "valid", ""); err == nil {
		t.Fatal("renamed an unknown account")
	}
	if data, _ := os.ReadFile(path); string(data) != string(old) {
		t.Fatal("failed changes modified the file")
	}
	if _, err := userHashes("renamed:" + hash + ":owner\nowner:" + hash + "\n"); err == nil {
		t.Fatal("two logins can access the same dashboard")
	}
	if err := ChangeAccount(path, "owner", "personal", ""); err != nil {
		t.Fatal(err)
	}
	const updatedPassword = "updated password for an existing renamed account"
	if err := ChangeAccount(path, "personal", "personal", updatedPassword); err != nil {
		t.Fatal(err)
	}
	raw, info, err := readAccountFile(path, maxUsersFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	users, err := userHashes(string(raw))
	if err != nil || users["personal"].key != "owner" || string(users["guest"].hash) != hash ||
		bcrypt.CompareHashAndPassword(users["personal"].hash, []byte(updatedPassword)) != nil ||
		bcrypt.CompareHashAndPassword(users["personal"].hash, []byte(originalPassword)) == nil {
		t.Fatal("reset lost the binding, changed another user, or retained the wrong password")
	}
	if info.Mode().Perm() != 0600 || !strings.HasPrefix(string(raw), "# test accounts\n") {
		t.Fatal("password reset changed permissions or dropped a comment")
	}
	link := path + "-symlink"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := ChangeAccount(link, "personal", "another", ""); err == nil {
		t.Fatal("followed a credential file symlink")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := AccountNames(path); err == nil {
		t.Fatal("accepted a public credential file")
	}
}

func TestCredentialAtomicUpdateRejectsAConcurrentReplacement(t *testing.T) {
	path, _ := fixtureUser(t, t.TempDir())
	raw, info, err := readAccountFile(path, maxUsersFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("concurrent edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := replaceAccountFile(path, info, raw, []byte("a stale update\n"), maxUsersFileBytes); err == nil {
		t.Fatal("a stale update replaced the file")
	}
	if data, _ := os.ReadFile(path); string(data) != "concurrent edit\n" {
		t.Fatal("concurrent change was lost")
	}
}
