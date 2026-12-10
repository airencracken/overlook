// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"

	"github.com/airencracken/comfylib/token"
)

func bearerService(t *testing.T) (*Service, string) {
	t.Helper()
	owner := terminalStore(t, "owner-only notes")
	secret, hash := token.New()
	accounts := &Accounts{users: map[string]account{"owner": {store: owner}}, sessions: map[string]accountSession{}}
	file := filepath.Join(t.TempDir(), "access.json")
	if err := os.WriteFile(file, []byte(`{"users":[{"username":"owner","tokenHashes":["`+hash+`"]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	access, err := OpenTerminalAccess(t.Context(), t.TempDir(), file, accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = access.Close() })
	return NewService(owner, Config{Accounts: accounts, Terminal: access}), secret
}

func TestTerminalTokenRequiresBearerScheme(t *testing.T) {
	service, secret := bearerService(t)
	for _, test := range []struct {
		header string
		ok     bool
	}{
		{"Bearer " + secret, true},
		{"bearer " + secret, true},
		{"BEARER " + secret, true},
		{"bEaReR " + secret, true},
		{"Basic " + secret, false},
		{"Token " + secret, false},
		{"Bearerx " + secret, false},
		{"Bear " + secret, false},
		{" " + secret, false},
		{secret, false},
		{"Bearer  " + secret, false},
		{"Bearer " + secret + " " + secret, false},
		{"Bearer " + secret + " ", false},
		{"Bearer\t" + secret, false},
		{"Bearer " + secret + "\textra", false},
		{"Bearer ", false},
	} {
		req := httptest.NewRequest(http.MethodGet, "https://overlook.example.org/terminal", nil)
		req.Header.Set("Authorization", test.header)
		if _, ok := service.tokenViewer(req); ok != test.ok {
			t.Errorf("tokenViewer(%q) = %v, want %v", strings.ReplaceAll(test.header, secret, "TOKEN"), ok, test.ok)
		}
		rec := httptest.NewRecorder()
		service.ServeHTTP(rec, req)
		want := http.StatusUnauthorized
		if test.ok {
			want = http.StatusOK
		}
		if rec.Code != want || strings.Contains(rec.Body.String(), secret) {
			t.Errorf("router with %q returned %d, want %d", strings.ReplaceAll(test.header, secret, "TOKEN"), rec.Code, want)
		}
	}
}

func TestBearerTokenOnlyAcceptsTheBearerScheme(t *testing.T) {
	valid := strings.Repeat("ab", token.Size)
	property := func(scheme string) bool {
		_, ok := bearerToken(scheme + " " + valid)
		return ok == strings.EqualFold(scheme, "Bearer")
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
	extra := func(a, b string) bool {
		got, ok := bearerToken("Bearer " + a + " " + b)
		return !ok && got == ""
	}
	if err := quick.Check(extra, nil); err != nil {
		t.Fatal(err)
	}
	if got, ok := bearerToken("Bearer " + valid); !ok || got != valid {
		t.Fatal("a plain Bearer header lost its token")
	}
}
