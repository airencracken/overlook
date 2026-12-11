// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/suite"
)

func TestAppSearchTargets(t *testing.T) {
	apps := []suite.App{
		{ID: "folkweave", URL: "https://folk.example/"},
		{ID: "imvault", URL: "https://photo.example/private%20photos/"},
		{ID: "tidings", URL: "https://read.example:8443/reading%2Fshelf"},
	}
	want := []appSearch{
		{ID: "imvault", Name: "Imvault", SearchURL: "https://photo.example/private%20photos/gallery", ExploreURL: "https://photo.example/private%20photos/moments", Shortcut: "Imvault albums", ShortcutURL: "https://photo.example/private%20photos/albums"},
		{ID: "tidings", Name: "Tidings", SearchURL: "https://read.example:8443/reading%2Fshelf/?view=search", ExploreURL: "https://read.example:8443/reading%2Fshelf/radar", Shortcut: "Saved stories", ShortcutURL: "https://read.example:8443/reading%2Fshelf/?view=saved"},
	}
	if got := appSearches(apps); !reflect.DeepEqual(got, want) {
		t.Fatalf("search destinations = %#v, want %#v", got, want)
	}
	for _, address := range []string{
		"javascript:alert(1)", "//read.example/", "https://reader:pass@read.example/", "https://bad%2f.example/",
		"https://read.example/?view=all", "https://read.example/#saved", "https://:8443/",
	} {
		if got := appSearches([]suite.App{{ID: "tidings", URL: address}, {ID: "imvault", URL: address}}); len(got) != 0 {
			t.Errorf("invalid destination %q produced %v", address, got)
		}
	}
}

func TestDashboardRendersAppSearchForConfiguredApps(t *testing.T) {
	store, err := openTestDashboard(t, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, configured := range []bool{false, true} {
		var apps []suite.App
		if configured {
			apps = []suite.App{{ID: "tidings", URL: "https://read.example/desk"}, {ID: "imvault", URL: "https://photo.example/"}}
		}
		handler := NewHandler(store, Config{Apps: apps})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/", nil))
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(w.Body.String(), `action="https://duckduckgo.com/"`) {
			t.Fatalf("dashboard returned %d without web search", w.Code)
		}
		for _, part := range []string{
			`id="search-target"`,
			`value="tidings" data-url="https://read.example/desk/?view=search"`,
			`href="https://read.example/desk/?view=saved"`,
			`value="imvault" data-url="https://photo.example/gallery"`,
			`href="https://photo.example/albums"`,
			`href="https://photo.example/moments"`, `href="https://read.example/desk/radar"`,
		} {
			if strings.Contains(w.Body.String(), part) != configured {
				t.Errorf("configured = %t, unexpected dashboard markup for %s", configured, part)
			}
		}
	}
}

func FuzzTidingsSearchPreservesScope(f *testing.F) {
	f.Add("")
	f.Add("shelf/&q=script#part")
	f.Add("read%2F日本語/")
	f.Fuzz(func(t *testing.T, prefix string) {
		base := url.URL{Scheme: "https", Host: "read.example:8443", Path: "/" + prefix}
		result := appSearches([]suite.App{{ID: "tidings", URL: base.String()}})
		if len(result) != 1 {
			t.Fatalf("no target for valid address %q", base.String())
		}
		for _, entry := range []struct{ raw, view string }{{result[0].SearchURL, "search"}, {result[0].ShortcutURL, "saved"}} {
			target, err := url.Parse(entry.raw)
			if err != nil || target.Scheme != base.Scheme || target.Host != base.Host || target.Fragment != "" ||
				target.Path != strings.TrimRight(base.Path, "/")+"/" || target.RawQuery != "view="+entry.view {
				t.Fatalf("wrong %s destination %q for %q: %v", entry.view, entry.raw, base.String(), err)
			}
		}
	})
}
