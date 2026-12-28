// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/suite"
)

func tidingsTestConnection(t *testing.T, address string) (*TidingsConnection, string, string) {
	t.Helper()
	one, two := "tds_"+strings.Repeat("a", 64), "tds_"+strings.Repeat("b", 64)
	path := filepath.Join(t.TempDir(), "tidings.json")
	if err := os.WriteFile(path, []byte(`[{"user":"owner","token":"`+one+`"},{"user":"guest","token":"`+two+`"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	tokens, err := ReadTidingsTokens(path)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := NewTidings([]suite.App{{ID: "tidings", URL: address}}, tokens, nil, connect.ThisMachine)
	if err != nil {
		t.Fatal(err)
	}
	return connection, one, two
}

func TestTidingsShelfSharesCacheButKeepsAccountsSeparate(t *testing.T) {
	connection, ownerToken, guestToken := tidingsTestConnection(t, "https://read.example/reader")
	accounts := &Accounts{users: map[string]account{}, sessions: make(map[string]accountSession)}
	for _, name := range []string{"renamed-owner", "guest", "unlinked"} {
		store := terminalStore(t, name)
		data := store.Snapshot()
		data.Pages[0].Widgets = append(data.Pages[0].Widgets, Widget{ID: "stories", Kind: "tidings", Shelf: "saved", Limit: 1, Title: "Saved stories"})
		if _, err := store.Save(data); err != nil {
			t.Fatal(err)
		}
		key := name
		if name == "renamed-owner" {
			key = "owner"
		}
		accounts.users[name] = account{key: key, store: store}
	}
	service := NewService(accounts.users["renamed-owner"].store, Config{Accounts: accounts, Tidings: connection})
	var ownerCalls, guestCalls atomic.Int32
	connection.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Host != "read.example" || r.URL.Path != "/reader/api/v1/reading-shelf" ||
			r.URL.Query().Get("shelf") != "saved" || r.URL.Query().Get("limit") != "12" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" {
			t.Error("upstream request carried the wrong scope or browser credentials")
		}
		var owner string
		switch r.Header.Get("Authorization") {
		case "Bearer " + ownerToken:
			ownerCalls.Add(1)
			owner = "owner"
		case "Bearer " + guestToken:
			guestCalls.Add(1)
			owner = "guest"
		default:
			t.Error("upstream request missing the scoped authorization")
		}
		content := `{"shelf":"saved","url":"https://external.example/","stories":[{"id":21,"title":"` + owner +
			` story","source":"Radio club","published":1760000000,"read":true,"url":"https://external.example/story"},{"id":22,"title":"Older entry","source":""}],"more":false}`
		return &http.Response{StatusCode: http.StatusOK, Request: r, Body: io.NopCloser(strings.NewReader(content))}, nil
	})
	const local = "https://overlook.example"
	login := func(name string) *http.Cookie {
		t.Helper()
		response := httptest.NewRecorder()
		if !accounts.issue(response, httptest.NewRequest(http.MethodGet, local+"/", nil), name) {
			t.Fatal("could not issue account session")
		}
		return response.Result().Cookies()[0]
	}
	owner, guest, unlinked := login("renamed-owner"), login("guest"), login("unlinked")
	get := func(path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, local+path, nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		service.ServeHTTP(w, r)
		return w
	}
	var group sync.WaitGroup
	for range 6 {
		group.Go(func() {
			w := get("/api/tidings/stories", owner)
			if w.Code != 200 || !strings.Contains(w.Body.String(), "owner story") {
				t.Errorf("concurrent widget request returned %d", w.Code)
			}
		})
	}
	group.Wait()
	for _, sample := range []struct {
		path, present, absent string
		cookie                *http.Cookie
		status                int
	}{
		{"/", "data-tidings", ownerToken, owner, 200},
		{"/", `data-account-key="owner"`, ownerToken, owner, 200},
		{"/", "data-tidings", ownerToken, unlinked, 200},
		{"/api/tidings/stories", "guest story", "owner story", guest, 200},
		{"/api/tidings/stories", "", "owner story", nil, 401},
		{"/api/tidings/stories", "Connect Tidings in Settings", "owner story", unlinked, 404},
		{"/api/tidings/notes", "Tidings widget not found", "owner story", owner, 404},
		{"/terminal/widgets/stories?format=text", "owner story", "guest story", owner, 200},
		{"/terminal/widgets/stories?format=json", "guest story", "owner story", guest, 200},
		{"/api/export", `"shelf":"saved"`, "owner story", owner, 200},
	} {
		w := get(sample.path, sample.cookie)
		body := w.Body.String()
		if w.Code != sample.status || w.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(body, sample.present) || strings.Contains(body, sample.absent) ||
			strings.Contains(body, ownerToken) || strings.Contains(body, guestToken) ||
			strings.Contains(body, "https://external.example/") {
			t.Errorf("%s returned an unexpected %d or body", sample.path, w.Code)
		}
	}
	var got tidingsShelf
	w := get("/api/tidings/stories", owner)
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Stories) != 1 || !got.More ||
		got.URL != "https://read.example/reader/?view=saved" || !got.Stories[0].Read {
		t.Fatalf("widget returned an invalid shelf: %v", err)
	}
	link, err := url.Parse(got.Stories[0].URL)
	if err != nil || link.Path != "/reader/story/21" || link.Query().Get("return_to") != "/?resume=21&view=saved#reading-position" {
		t.Fatalf("story link did not preserve its private shelf: %v %v", link, err)
	}
	if ownerCalls.Load() != 1 || guestCalls.Load() != 1 {
		t.Fatalf("expected separate shared caches for the readers: %d, %d", ownerCalls.Load(), guestCalls.Load())
	}
}

func TestTidingsConnectionValidatesSecretsAndBlocksRedirects(t *testing.T) {
	const sampleToken = "tds_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, raw := range []string{
		`null`, `[] []`, `[{"user":"owner","token":"short"}]`,
		`[{"user":"owner","token":"` + sampleToken + `","url":"https://elsewhere.example"}]`,
		`[{"user":"owner","token":"` + sampleToken + `"},{"user":"guest","token":"` + sampleToken + `"}]`,
	} {
		if _, err := decodeTidingsTokens([]byte(raw)); err == nil || strings.Contains(err.Error(), sampleToken) {
			t.Fatal("invalid token settings were accepted or exposed")
		}
	}
	if _, err := NewTidings([]suite.App{{ID: "tidings", URL: "http://read.example"}}, nil, nil, connect.ThisMachine); err == nil ||
		!strings.Contains(err.Error(), "HTTPS") {
		t.Fatal("nonloopback cleartext credential transport was accepted")
	}
	path := filepath.Join(t.TempDir(), "public.json")
	if err := os.WriteFile(path, []byte("[]"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTidingsTokens(path); err == nil {
		t.Fatal("public credential file was accepted")
	}

	var reached atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer receiver.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, receiver.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	connection, _, _ := tidingsTestConnection(t, redirect.URL)
	if _, err := connection.read(t.Context(), tidingsShelfKey{"owner", "saved"}); err == nil || reached.Load() != 0 {
		t.Fatal("Tidings credentials followed an upstream redirect")
	}
	for _, raw := range []string{
		`{"shelf":"unread","stories":[]}`, `{"shelf":"saved","stories":null}`,
		`{"shelf":"saved","stories":[{"id":-1,"title":"Bad link"}]}`,
		`{"shelf":"saved","stories":[{"id":1,"title":"Injected \u001b[2J"}]}`,
		strings.Repeat("x", (64<<10)+1),
	} {
		if _, err := connection.decodeShelf(strings.NewReader(raw), "saved"); err == nil {
			t.Fatal("invalid publisher response was accepted")
		}
	}
}

// TestTidingsExplainsEachRefusal tells a revoked token, a token without the
// shelf scope, and a token Tidings refused for arriving without HTTPS apart.
func TestTidingsExplainsEachRefusal(t *testing.T) {
	for _, test := range []struct {
		name, challenge, says string
		status                int
		want                  error
	}{
		{"revoked", `Bearer realm="tidings", error="invalid_token"`, "Tidings rejected the reading token", http.StatusUnauthorized, errTidingsRejected},
		{"without the scope", `Bearer realm="tidings", error="insufficient_scope", scope="read"`, "can no longer read your shelf", http.StatusForbidden, errTidingsScope},
		{"without HTTPS", "", "only over HTTPS or from its own machine", http.StatusForbidden, errTidingsInsecure},
	} {
		t.Run(test.name, func(t *testing.T) {
			connection, _, _ := tidingsTestConnection(t, "https://read.example")
			connection.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				header := http.Header{"Content-Type": {"text/plain; charset=utf-8"}}
				if test.challenge != "" {
					header.Set("WWW-Authenticate", test.challenge)
				}
				return &http.Response{StatusCode: test.status, Header: header, Request: r, Body: io.NopCloser(strings.NewReader("refused\n"))}, nil
			})
			if _, err := connection.read(t.Context(), tidingsShelfKey{"owner", "saved"}); err != test.want {
				t.Fatalf("read: %v, want %v", err, test.want)
			}
			service := NewService(terminalStore(t, "owner"), Config{Tidings: connection})
			_, status, message := service.readTidings(t.Context(), viewer{key: "owner"}, Widget{Shelf: "saved", Limit: 3})
			if status != http.StatusServiceUnavailable || !strings.Contains(message, test.says) {
				t.Fatalf("%d %q", status, message)
			}
		})
	}
}
