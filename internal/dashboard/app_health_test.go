// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airencracken/comfylib/suite"
)

type healthFixture struct {
	checker *healthChecker
	mu      sync.Mutex
	dialed  []string
}

func (f *healthFixture) dials() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.dialed)
}

// newHealthFixture uses a short timeout and records every address dialed.
func newHealthFixture(t *testing.T, apps ...suite.App) *healthFixture {
	t.Helper()
	f := &healthFixture{checker: newHealthChecker(apps)}
	f.checker.timeout = 300 * time.Millisecond
	transport := f.checker.client.Transport.(*http.Transport)
	transport.ResponseHeaderTimeout = f.checker.timeout
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		f.mu.Lock()
		f.dialed = append(f.dialed, address)
		f.mu.Unlock()
		return dial(ctx, network, address)
	}
	t.Cleanup(transport.CloseIdleConnections)
	return f
}

func healthyServer(t *testing.T, hits *atomic.Int64, version string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/healthz" || r.Method != http.MethodGet || r.URL.RawQuery != "" {
			http.Error(w, "unexpected request", http.StatusTeapot)
			return
		}
		if version != "" {
			w.Header().Set(healthVersionHeader, version)
		}
		_, _ = w.Write([]byte("ok\n"))
	}))
	t.Cleanup(server.Close)
	return server
}

func hostOf(raw string) string { return strings.TrimPrefix(raw, "http://") }

func TestAppHealthReportsPlainReasonsAndStaysOnConfiguredOrigins(t *testing.T) {
	var internalHits atomic.Int64
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		internalHits.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer internal.Close()
	release := make(chan struct{})
	defer close(release)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for _, scenario := range []struct {
		name    string
		handler http.HandlerFunc
		url     string
		up      bool
		version string
		reason  string
	}{
		{name: "healthy with a version", up: true, version: "0.9.0", handler: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(healthVersionHeader, "0.9.0")
			_, _ = w.Write([]byte("ok\n"))
		}},
		{name: "healthy without a version", up: true, handler: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }},
		{name: "unsafe version header", up: true, handler: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(healthVersionHeader, "1.0 <script>"+strings.Repeat("x", 40))
			_, _ = w.Write([]byte("ok"))
		}},
		{name: "configured with a path", up: true, handler: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/healthz" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte("ok"))
		}, url: "/reader/library"},
		{name: "same-origin redirect", up: true, handler: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/healthz" {
				http.Redirect(w, r, "/healthz/ready", http.StatusFound)
				return
			}
			_, _ = w.Write([]byte("ok"))
		}},
		{name: "redirect to an internal address", reason: "The health check was redirected to another address, so Overlook stopped.",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, internal.URL+"/healthz", http.StatusFound)
			}},
		{name: "redirect to a metadata address", reason: "The health check was redirected to another address, so Overlook stopped.",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusTemporaryRedirect)
			}},
		{name: "redirect loop", reason: "The health check was redirected too many times.",
			handler: func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/healthz", http.StatusFound) }},
		{name: "unhealthy", reason: "The app answered with HTTP 503.", handler: func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		}},
		{name: "sign-in page instead of health", reason: "The health endpoint gave an unexpected answer.",
			handler: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>Sign in</html>")) }},
		{name: "huge response", reason: "The health response was larger than expected.", handler: func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("ok "), 1<<20))
		}},
		{name: "huge headers", reason: "Could not connect to the app.", handler: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Padding", strings.Repeat("a", 64<<10))
			_, _ = w.Write([]byte("ok"))
		}},
		{name: "hanging endpoint", reason: "No answer within 300 milliseconds.", handler: func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}},
		{name: "slow body", reason: "No answer within 300 milliseconds.", handler: func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("o"))
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}},
		{name: "connection refused", reason: "Could not connect to the app.", url: closed.URL},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			address := scenario.url
			if scenario.handler != nil {
				server := httptest.NewServer(scenario.handler)
				defer server.Close()
				address = server.URL + scenario.url
			}
			f := newHealthFixture(t, suite.App{ID: "imvault", URL: address})
			started := time.Now()
			data, err := f.checker.read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(started); elapsed > 2*time.Second {
				t.Fatalf("the check took %s", elapsed)
			}
			got := data.Apps[0]
			if got.Up != scenario.up || got.Version != scenario.version || got.Reason != scenario.reason ||
				got.ID != "imvault" || got.Name != "Imvault" || got.URL != address {
				t.Fatalf("unexpected result %#v", got)
			}
			if got.Up != (got.ResponseMS > 0) {
				t.Fatalf("response time %d for up=%v", got.ResponseMS, got.Up)
			}
			want := hostOf(address)
			if scenario.url != "" && scenario.handler != nil {
				want = hostOf(strings.TrimSuffix(address, scenario.url))
			}
			for _, dialed := range f.dials() {
				if dialed != want {
					t.Fatalf("contacted %s, configured %s", dialed, want)
				}
			}
		})
	}
	if internalHits.Load() != 0 {
		t.Fatal("a redirect reached an address that is not configured")
	}
}

// Property: whatever the timing of reads, a result is never older than the
// cache lifetime, and the apps are checked only when the result expired.
func TestAppHealthCacheNeverServesStaleResults(t *testing.T) {
	for seed := range uint64(5) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			var hits atomic.Int64
			server := healthyServer(t, &hits, "")
			f := newHealthFixture(t, suite.App{ID: "tidings", URL: server.URL})
			random := rand.New(rand.NewPCG(seed, 7))
			now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
			f.checker.now = func() time.Time { return now }
			var checkedAt time.Time
			for step := range 120 {
				now = now.Add(time.Duration(random.IntN(int(healthTTL/time.Millisecond)*3/2)) * time.Millisecond)
				if random.IntN(5) == 0 {
					now = checkedAt.Add(healthTTL) // exactly at expiry
				}
				expired := checkedAt.IsZero() || !now.Before(checkedAt.Add(healthTTL))
				before := hits.Load()
				data, err := f.checker.read(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if checked := hits.Load() - before; checked != map[bool]int64{true: 1, false: 0}[expired] {
					t.Fatalf("step %d: %d checks with expired=%v", step, checked, expired)
				}
				if age := now.Sub(data.CheckedAt); age < 0 || age >= healthTTL {
					t.Fatalf("step %d served a result %s old", step, age)
				}
				checkedAt = data.CheckedAt
			}
		})
	}
}

func TestAppHealthConcurrentReadersShareOneCheck(t *testing.T) {
	var hits atomic.Int64
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-gate
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	// A failure before the gate opens must not leave Close waiting on held
	// requests until the test binary times out.
	defer release()
	f := newHealthFixture(t, suite.App{ID: "folkweave", URL: server.URL})
	f.checker.timeout = 5 * time.Second
	f.checker.client.Transport.(*http.Transport).ResponseHeaderTimeout = 5 * time.Second
	// A reader that gives up does not cancel the check for everyone else.
	impatient, cancel := context.WithCancel(t.Context())
	results := make(chan appHealthData, 16)
	var wg sync.WaitGroup
	wg.Go(func() {
		data, err := f.checker.read(impatient)
		if err != nil {
			t.Errorf("the first reader runs the check and should not fail: %v", err)
		}
		results <- data
	})
	for hits.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	waiting, stop := context.WithCancel(t.Context())
	stop()
	if _, err := f.checker.read(waiting); err == nil {
		t.Fatal("a cancelled reader waited for the check")
	}
	for range 15 {
		wg.Go(func() {
			data, err := f.checker.read(t.Context())
			if err != nil {
				t.Error(err)
			}
			results <- data
		})
	}
	cancel()
	time.Sleep(20 * time.Millisecond)
	release()
	wg.Wait()
	close(results)
	var first *appHealthData
	for data := range results {
		if !data.Apps[0].Up {
			t.Fatalf("a reader got a failed check: %#v", data.Apps[0])
		}
		if first == nil {
			first = &data
		} else if !first.CheckedAt.Equal(data.CheckedAt) {
			t.Fatal("readers got different checks")
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("concurrent readers made %d checks", hits.Load())
	}
	// Results are copies, so one reader cannot change another's view.
	data, _ := f.checker.read(t.Context())
	data.Apps[0].Reason = "changed"
	if again, _ := f.checker.read(t.Context()); again.Apps[0].Reason != "" {
		t.Fatal("cached results share memory with readers")
	}
}

func TestAppHealthLogsChangesWithoutResponseData(t *testing.T) {
	var buffer bytes.Buffer
	var mu sync.Mutex
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&buffer, &mu}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)
	var healthy atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if healthy.Load() {
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.Error(w, "private-detail from the response body", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	f := newHealthFixture(t, suite.App{ID: "witmoot", URL: server.URL})
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	f.checker.now = func() time.Time { return now }
	check := func(up bool) {
		t.Helper()
		healthy.Store(up)
		now = now.Add(healthTTL)
		if _, err := f.checker.read(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	check(false)
	check(false)
	check(true)
	check(true)
	mu.Lock()
	log := buffer.String()
	mu.Unlock()
	if strings.Count(log, "level=WARN") != 1 || strings.Count(log, "level=INFO") != 1 || strings.Count(log, "level=DEBUG") != 1 {
		t.Fatalf("unexpected health log:\n%s", log)
	}
	if !strings.Contains(log, "app=witmoot") || strings.Contains(log, "private-detail") || strings.Contains(log, hostOf(server.URL)) {
		t.Fatalf("the health log carries response data or addresses:\n%s", log)
	}
}

type lockedWriter struct {
	buffer *bytes.Buffer
	mu     *sync.Mutex
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buffer.Write(p)
}

func TestAppHealthWidgetRoutesContractAndTerminal(t *testing.T) {
	var hits atomic.Int64
	healthy := healthyServer(t, &hits, "0.26.0")
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer down.Close()
	apps := []suite.App{{ID: "imvault", URL: healthy.URL}, {ID: "tidings", URL: down.URL + "/reader"}}
	f := newSharedFixture(t)
	f.enable()
	f.service.health = newHealthFixture(t, apps...).checker
	// One widget on marcus's own page and one on the shared page.
	d := f.owner.Snapshot()
	d.Pages[0].Widgets = append(d.Pages[0].Widgets, Widget{ID: "status", Kind: "app-health", Title: "App health"})
	if _, err := f.owner.Save(d); err != nil {
		t.Fatal(err)
	}
	if w := f.do("sam", "POST", "/api/shared-page/widgets", `{"id":"house-status","kind":"app-health","title":"Our apps","wide":true}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	for _, request := range []struct{ user, path string }{
		{"marcus", "/api/app-health/status"}, {"marcus", "/api/app-health/house-status"}, {"sam", "/api/app-health/house-status"},
	} {
		w := f.do(request.user, "GET", request.path, "")
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s %s: %d %s", request.user, request.path, w.Code, w.Body.String())
		}
		var contract struct {
			CheckedAt time.Time        `json:"checkedAt"`
			Apps      []map[string]any `json:"apps"`
		}
		decoder := json.NewDecoder(w.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&contract); err != nil || contract.CheckedAt.IsZero() || len(contract.Apps) != 2 {
			t.Fatalf("unexpected app health JSON: %v", err)
		}
		up, failed := contract.Apps[0], contract.Apps[1]
		if !reflect.DeepEqual(slices.Sorted(mapKeys(up)), []string{"id", "name", "responseMs", "up", "url", "version"}) ||
			up["up"] != true || up["version"] != "0.26.0" || up["name"] != "Imvault" {
			t.Fatalf("unexpected healthy app %v", up)
		}
		if !reflect.DeepEqual(slices.Sorted(mapKeys(failed)), []string{"id", "name", "reason", "up", "url"}) ||
			failed["up"] != false || failed["reason"] != "The app answered with HTTP 502." || failed["url"] != down.URL+"/reader" {
			t.Fatalf("unexpected failed app %v", failed)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("accounts did not share one cached check: %d checks", hits.Load())
	}
	text := f.do("sam", "GET", "/terminal/widgets/house-status?format=text", "").Body.String()
	for _, pattern := range []string{"Imvault  Up    ", " ms  0.26.0", "Tidings  Down  The app answered with HTTP 502.", "Checked 20", "Changed by sam"} {
		if !strings.Contains(text, pattern) {
			t.Fatalf("terminal text is missing %q:\n%s", pattern, text)
		}
	}
	ansi := f.do("marcus", "GET", "/terminal/pages/home?format=ansi&width=120", "").Body.String()
	if !strings.Contains(ansi, "Imvault") || !strings.Contains(ansi, "Down") {
		t.Fatalf("ANSI page is missing app health:\n%s", ansi)
	}
	for _, route := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/app-health/missing", 404},
		{"GET", "/api/app-health/house-notes", 404},
		{"POST", "/api/app-health/status", 405},
	} {
		if w := f.do("marcus", route.method, route.path, ""); w.Code != route.status {
			t.Fatalf("%s %s got %d", route.method, route.path, w.Code)
		}
	}
	if w := f.do("", "GET", "/api/app-health/status", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous app health request got %d", w.Code)
	}
	if template := f.do("marcus", "GET", "/api/pages/home/template", "").Body.String(); !strings.Contains(template, `{"kind":"app-health"}`) {
		t.Fatalf("page templates drop the app health widget: %s", template)
	}
}

func mapKeys(m map[string]any) func(func(string) bool) {
	return func(yield func(string) bool) {
		for key := range m {
			if !yield(key) {
				return
			}
		}
	}
}

func TestAppHealthWithoutAppsAndInSingleOwnerMode(t *testing.T) {
	store, err := openTestDashboard(t, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := store.Snapshot()
	d.Pages[0].Widgets = append(d.Pages[0].Widgets, Widget{ID: "status", Kind: "app-health", Title: "App health"})
	if _, err := store.Save(d); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, Config{Password: "a single owner password"})
	request := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
		r.SetBasicAuth("owner", "a single owner password")
		w := httptest.NewRecorder()
		service.ServeHTTP(w, r)
		return w
	}
	if w := request("/api/app-health/status"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"apps":[]`) {
		t.Fatalf("app health without apps: %d %s", w.Code, w.Body.String())
	}
	if text := request("/terminal/widgets/status?format=text").Body.String(); !strings.Contains(text, "Configure app addresses with OVERLOOK_APPS.") {
		t.Fatalf("unexpected terminal text %q", text)
	}
	// The widget has no address of its own: only OVERLOOK_APPS is checked.
	raw := strings.Replace(mustJSON(t, d), `"kind":"app-health"`, `"kind":"app-health","url":"http://127.0.0.1:1/"`, 1)
	if _, err := decode(strings.NewReader(raw)); err == nil {
		t.Fatal("an app health widget accepted an address to check")
	}
	if err := validateWidget(Widget{ID: "x", Kind: "app-health", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if widgetCanAwaitSetup("app-health") {
		t.Fatal("app health needs no setup")
	}
}

func TestAppHealthTerminalLinesAlignAndStayPlain(t *testing.T) {
	data := appHealthData{CheckedAt: time.Date(2026, 12, 9, 14, 3, 0, 0, time.UTC), Apps: []appHealth{
		{Name: "Imvault", Up: true, ResponseMS: 18, Version: "0.26.0"},
		{Name: "Songstead", Reason: "No answer within 3 seconds."},
	}}
	want := "Imvault    Up    18 ms  0.26.0\nSongstead  Down  No answer within 3 seconds.\nChecked 2026-12-09 14:03 UTC"
	if got := appHealthLines(data); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if got := plainSeconds(3 * time.Second); got != "3 seconds" {
		t.Fatal(got)
	}
}
