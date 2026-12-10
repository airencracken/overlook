// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/airencracken/comfylib/health"
	"github.com/airencracken/comfylib/suite"
)

// documentedRedirects is how many redirects the README says app health
// follows.
const documentedRedirects = 3

// redirectChain answers /healthz after n same-origin redirects.
func redirectChain(t *testing.T, n int, hits *atomic.Int64) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		step, _ := strconv.Atoi(r.URL.Query().Get("step"))
		if step < n {
			http.Redirect(w, r, fmt.Sprintf("/healthz?step=%d", step+1), http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	}))
	t.Cleanup(server.Close)
	return server
}

// TestAppHealthFollowsExactlyThreeRedirects checks the boundary the README
// promises: three same-origin redirects are followed, and a fourth is not.
func TestAppHealthFollowsExactlyThreeRedirects(t *testing.T) {
	for redirects := 0; redirects <= documentedRedirects+2; redirects++ {
		var hits atomic.Int64
		server := redirectChain(t, redirects, &hits)
		fixture := newHealthFixture(t, suite.App{ID: "folkweave", URL: server.URL})
		result := fixture.checker.check(t.Context(), fixture.checker.apps[0])
		wantUp := redirects <= documentedRedirects
		if result.Up != wantUp {
			t.Fatalf("%d redirects: up=%v, want %v (%s)", redirects, result.Up, wantUp, result.Reason)
		}
		if !wantUp && result.Reason != "The health check was redirected too many times." {
			t.Fatalf("%d redirects gave %q", redirects, result.Reason)
		}
		// Overlook never asks for more than the first request and three redirects.
		if want := int64(min(redirects, documentedRedirects) + 1); hits.Load() != want {
			t.Fatalf("%d redirects made %d requests, want %d", redirects, hits.Load(), want)
		}
	}
	if health.MaxRedirects != documentedRedirects {
		t.Fatal("comfylib's health client no longer follows the three redirects the README promises")
	}
}

func TestReadmeStatesTheHealthRedirectLimit(t *testing.T) {
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "up to three times") {
		t.Fatal("the README no longer states how many redirects app health follows")
	}
}
