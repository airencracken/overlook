// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/json"
	"image/png"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/ui"
)

func TestSharedPalettesAndLookoutAssets(t *testing.T) {
	store, err := openTestDashboard(t, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, Config{})
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		if w.Code != 200 {
			t.Fatalf("%s status %d", path, w.Code)
		}
		return w
	}
	for _, filename := range []string{"components.css", "palettes.css", "suite.js"} {
		want, err := fs.ReadFile(ui.Assets(), filename)
		if err != nil || !bytes.Equal(get("/static/comfyware/"+filename).Body.Bytes(), want) {
			t.Fatalf("%s does not match Comfylib: %v", filename, err)
		}
	}
	icon := get("/static/favicon-32.png")
	image, err := png.Decode(icon.Body)
	if err != nil || image.Bounds().Dx() != 32 || image.Bounds().Dy() != 32 {
		t.Fatalf("invalid favicon: %v", err)
	}
	if _, _, _, opacity := image.At(0, 0).RGBA(); opacity != 0 {
		t.Fatal("mascot favicon should have a transparent background")
	}
	mascot := get("/static/lookout.webp")
	if mascot.Header().Get("Content-Type") != "image/webp" || mascot.Body.Len() > 25000 {
		t.Fatal("mascot is missing its WebP media type or exceeds the download budget")
	}
}

func TestRoutesAndContract(t *testing.T) {
	store, err := openTestDashboard(t, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, Config{Apps: []suite.App{{ID: "tidings", URL: "https://tidings.example.net"}}})
	for _, route := range []struct {
		method, path, content string
		status                int
	}{
		{"GET", "/", "https://tidings.example.net", 200},
		{"GET", "/static/style.css", "grid-template-columns", 200},
		{"GET", "/static/app.js", "const grid", 200},
		{"GET", "/static/widgets.js", "function widgetBody", 200},
		{"GET", "/static/widget-gallery.js", "function widgetGallery", 200},
		{"GET", "/static/app-health.js", "function appHealthWidget", 200},
		{"GET", "/api/app-health/notes", "App health widget not found", 404},
		{"GET", "/static/dom.js", "function element", 200},
		{"GET", "/api/dashboard", `"schema":1`, 200},
		{"GET", "/api/search-providers", `"id":"bing"`, 200},
		{"POST", "/api/search-providers", "Method Not Allowed", 405},
		{"GET", "/api/export", `"revision":1`, 200},
		{"GET", "/api/feeds/notes", "Feed widget not found", 404},
		{"GET", "/healthz", "ok\n", 200},
		{"GET", "/missing", "404", 404},
		{"POST", "/api/dashboard", "Method Not Allowed", 405},
	} {
		t.Run(route.method+route.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(route.method, "http://localhost"+route.path, nil))
			if w.Code != route.status || !strings.Contains(w.Body.String(), route.content) {
				t.Fatalf("got %d and response %q", w.Code, w.Body.String())
			}
			if strings.HasPrefix(route.path, "/static/") {
				if w.Header().Get("Cache-Control") != "public, no-cache" || w.Header().Get("ETag") == "" {
					t.Fatal("embedded asset cannot be revalidated")
				}
			} else if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("dashboard response can be cached")
			}
			if route.path == "/api/export" && w.Header().Get("Content-Disposition") != `attachment; filename="overlook.json"` {
				t.Fatal("export should be a downloadable JSON file")
			}
		})
	}
	d := store.Snapshot()
	d.Pages[0].Name = "Around the house"
	d.Pages[0].Widgets[1].Text = "<script>alert(9)</script>"
	body, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, attempt := range []struct {
		name, contentType, intent, origin, site string
		status                                  int
	}{
		{"wrong media type", "text/plain", "1", "", "", 415},
		{"missing intent", "application/json", "", "", "", 403},
		{"foreign origin", "application/json", "1", "https://example.net", "", 403},
		{"cross-site fetch", "application/json", "1", "", "cross-site", 403},
		{"same origin", "application/json; charset=utf-8", "1", "http://localhost", "same-origin", 200},
		{"stale revision", "application/json", "1", "", "", 409},
	} {
		t.Run(attempt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, "http://localhost/api/dashboard", bytes.NewReader(body))
			r.Header.Set("Content-Type", attempt.contentType)
			r.Header.Set("X-Dashboard-Request", attempt.intent)
			r.Header.Set("Origin", attempt.origin)
			r.Header.Set("Sec-Fetch-Site", attempt.site)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != attempt.status {
				t.Fatalf("got %d, want %d: %s", w.Code, attempt.status, w.Body.String())
			}
			if attempt.status == 200 {
				payload, err := decode(w.Body)
				if err != nil || payload.Revision != 2 || payload.Pages[0].Name != d.Pages[0].Name {
					t.Fatalf("invalid save response: %v (%#v)", err, payload)
				}
			}
		})
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPut, "http://localhost/api/dashboard", strings.NewReader(`{"schema":2}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Dashboard-Request", "1")
	handler.ServeHTTP(w, r)
	if w.Code != 400 || store.Snapshot().Revision != 2 {
		t.Fatalf("invalid document was not rejected: %d", w.Code)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPut, "http://localhost/api/dashboard", strings.NewReader(strings.Repeat(" ", maxStateBytes+1)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Dashboard-Request", "1")
	handler.ServeHTTP(w, r)
	if w.Code != 413 || store.Snapshot().Revision != 2 {
		t.Fatalf("oversize document was not rejected: %d", w.Code)
	}
}

func TestPrivateAccess(t *testing.T) {
	store, err := openTestDashboard(t, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	password := "test-password-example"
	for _, test := range []struct {
		name, host, configured, user, password string
		status                                 int
	}{
		{"unsafe host", "public.example.net", "", "", "", 403},
		{"loopback IPv4", "127.0.0.1:8086", "", "", "", 200},
		{"loopback IPv6", "[::1]:8086", "", "", "", 200},
		{"remote without credentials", "public.example.net", password, "", "", 401},
		{"remote with wrong user", "public.example.net", password, "guest", password, 401},
		{"remote with wrong password", "public.example.net", password, "owner", "", 401},
		{"remote with credentials", "public.example.net", password, "owner", password, 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://"+test.host+"/api/dashboard", nil)
			if test.user != "" {
				r.SetBasicAuth(test.user, test.password)
			}
			w := httptest.NewRecorder()
			NewHandler(store, Config{Password: test.configured}).ServeHTTP(w, r)
			if w.Code != test.status {
				t.Fatalf("got %d, want %d", w.Code, test.status)
			}
		})
	}
}
