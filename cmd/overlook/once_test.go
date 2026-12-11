// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/overlook/internal/dashboard"
)

func TestOnceCommandOutputAndAuthentication(t *testing.T) {
	secret, _ := token.New()
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(secret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OVERLOOK_TOKEN_FILE", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch r.URL.Path {
		case "/terminal/index":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("Home (home)\n"))
		case "/terminal":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			if r.URL.Query().Get("format") != "text" {
				t.Error("redirected output should default to text")
			}
			_, _ = w.Write([]byte("Home\n"))
		case "/terminal/widgets/notes":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"data\":{\"text\":\"local note\"}}\n"))
		case "/terminal/pages/redirect":
			http.Redirect(w, r, "/terminal", http.StatusSeeOther)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var unauthenticated, message bytes.Buffer
	if err := renderOnce([]string{"--url", server.URL, "--list"}, &unauthenticated, &message); err == nil || !strings.Contains(err.Error(), "--token-file") || unauthenticated.Len() != 0 {
		t.Fatal("missing guidance for a protected dashboard")
	}
	for _, test := range []struct {
		flags []string
		want  string
	}{
		{nil, "Home\n"},
		{[]string{"--list"}, "Home (home)\n"},
		{[]string{"--list", "--widget", "notes"}, ""},
		{[]string{"--list", "--page", "home"}, ""},
		{[]string{"--widget", "notes", "--format", "json"}, "{\"data\":{\"text\":\"local note\"}}\n"},
		{[]string{"--page", "redirect"}, ""},
		{[]string{"--page", "missing"}, ""},
		{[]string{"--page", "../../api"}, ""},
		{[]string{"--widget", "notes", "--page", "home"}, ""},
	} {
		var out, diagnostics bytes.Buffer
		args := append([]string{"--url", server.URL, "--token-file", file}, test.flags...)
		err := renderOnce(args, &out, &diagnostics)
		if len(test.flags) == 2 && test.flags[1] == "missing" && (err == nil || !strings.Contains(err.Error(), "--list")) {
			t.Fatal("missing discovery hint")
		}
		if (err == nil) != (test.want != "") || out.String() != test.want || strings.Contains(diagnostics.String(), secret) {
			t.Errorf("flags %v: unexpected stdout or exit status: %v", test.flags, err)
		}
	}
}

func TestOnceRejectsUnsafeTargets(t *testing.T) {
	for _, raw := range []string{
		"http://example.org", "https://root:secret@example.org", "https://example.org/?token=123",
		"https://example.org/#key", "file:///tmp/sock", "https://",
		"http://127.0.0.1.example.org", "http://192.168.0.1:8086",
	} {
		if _, err := onceURL(raw, "", "notes", "text", 80); err == nil {
			t.Errorf("accepted unsafe target %q", raw)
		}
	}
}

func TestOnceCalendarUsesTheServerHighlight(t *testing.T) {
	t.Setenv("OVERLOOK_TOKEN_FILE", "")
	settings, err := dashboard.OpenSettings(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = settings.Close() })
	store, err := settings.Owner(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := store.Snapshot()
	d.Palette, d.Theme = "slate", "light"
	d.Pages[0].Widgets = []dashboard.Widget{{ID: "calendar", Kind: "calendar", Title: "Calendar"}}
	if _, err := store.Save(d); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(dashboard.NewService(store, dashboard.Config{}))
	t.Cleanup(server.Close)
	var out, diagnostics bytes.Buffer
	if err := renderOnce([]string{"--url", server.URL, "--list", "--format", "json"}, &out, &diagnostics); err != nil || !strings.Contains(out.String(), `"kind":"calendar"`) || strings.Contains(out.String(), `"data"`) {
		t.Fatal(err, out.String())
	}
	out.Reset()
	if err := renderOnce([]string{"--url", server.URL, "--widget", "calendar", "--format", "ansi"}, &out, &diagnostics); err != nil {
		t.Fatal(err)
	}
	highlight := regexp.MustCompile(`\x1b\[[0-9;]*48;2;36;94;182m[ 0-9][0-9]\x1b\[m`)
	if !highlight.Match(out.Bytes()) || diagnostics.Len() != 0 {
		t.Fatalf("CLI calendar lost the highlight: %q, %q", out.String(), diagnostics.String())
	}
}
