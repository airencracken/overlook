// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/airencracken/comfylib/token"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sync/singleflight"
)

func terminalStore(t *testing.T, title string) *Store {
	t.Helper()
	store, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	data := store.Snapshot()
	data.Pages[0].Widgets[1].Text = title
	data.Pages = append(data.Pages, Page{ID: "work", Name: "Work", Columns: 1, Widgets: []Widget{
		{ID: "work-note", Kind: "notes", Title: "Work note", Text: title + " at work"},
	}})
	if _, err := store.Save(data); err != nil {
		t.Fatal(err)
	}
	return store
}

func terminalRequest(s *Service, method, path, agent, credential string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "https://overlook.example.org"+path, nil)
	req.Header.Set("User-Agent", agent)
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestTerminalRepresentationsAndAccountIsolation(t *testing.T) {
	owner := terminalStore(t, "owner-only notes")
	alice := terminalStore(t, "alice-only notes")
	first, firstHash := token.New()
	second, secondHash := token.New()
	accounts := &Accounts{users: map[string]account{"owner": {store: owner}, "alice": {store: alice}}, sessions: map[string]accountSession{}}
	file := filepath.Join(t.TempDir(), "access.json")
	raw := `{"users":[{"username":"owner","tokenHashes":["` + firstHash + `"]},{"username":"alice","tokenHashes":["` + secondHash + `"]}]}`
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	access, err := OpenTerminalAccess(t.Context(), t.TempDir(), file, accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = access.Close() })
	service := NewService(owner, Config{Accounts: accounts, Terminal: access})
	for _, test := range []struct {
		path, agent, credential, body, disallowed string
		status                                    int
	}{
		{"/", "curl/8.16", "", "Use a terminal access token", "owner-only", 401},
		{"/terminal", "", "invalid", "Use a terminal access token", "alice-only", 401},
		{"/terminal?token=" + first, "curl/8.16", "", "Use a terminal access token", "owner-only", 401},
		{"/terminal/widgets/notes?format=text", "curl/8.16", first, "owner-only notes", "\x1b", 200},
		{"/terminal/widgets/notes?format=ansi", "Browser", second, "\x1b[", "owner-only", 200},
		{"/", "curl/8.16", first, "\x1b[", "alice-only", 200},
		{"/?format=text", "curl/8.16", second, "alice-only notes", "\x1b", 200},
		{"/terminal/pages/work?format=json", "curl/8.16", second, "alice-only notes at work", "owner-only", 200},
		{"/terminal/widgets/unknown", "", first, "Widget not found", "owner-only", 404},
		{"/terminal/pages/unknown", "", first, "Page not found", "owner-only", 404},
		{"/terminal?format=html", "", first, "Choose text, ansi, or json", "owner-only", 400},
		{"/terminal?format=text&format=ansi", "", first, "Choose text, ansi, or json", "owner-only", 400},
		{"/terminal?width=20000", "", first, "between 20 and 240", "owner-only", 400},
		{"/api/export", "", first, "", "owner-only", 401},
		{"/", "Mozilla/5.0", first, "", "owner-only", 303},
	} {
		response := terminalRequest(service, http.MethodGet, test.path, test.agent, test.credential)
		body := response.Body.String()
		if response.Code != test.status || !strings.Contains(body, test.body) || strings.Contains(body, test.disallowed) ||
			strings.Contains(body, first) || strings.Contains(body, second) || response.Header().Get("Cache-Control") != "no-store" {
			path, _, _ := strings.Cut(test.path, "?")
			t.Errorf("%s returned status %d with unexpected output", path, response.Code)
		}
	}
	response := terminalRequest(service, http.MethodGet, "/terminal/widgets/notes?format=json", "", second)
	var result struct {
		ID   string   `json:"id"`
		Data noteData `json:"data"`
	}
	if response.Header().Get("Content-Type") != "application/json" ||
		json.Unmarshal(response.Body.Bytes(), &result) != nil || result.ID != "notes" || result.Data.Text != "alice-only notes" {
		t.Fatal("individual widget JSON is missing structured note data")
	}
	if response := terminalRequest(service, http.MethodPut, "/api/dashboard", "curl/8.16", first); response.Code != 401 {
		t.Fatalf("read-only token was accepted by the dashboard API: %d", response.Code)
	}
	request := httptest.NewRequest("GET", "http://overlook.example.org/terminal", nil)
	request.Header.Set("Authorization", "Bearer "+first)
	for _, peer := range []struct {
		address string
		status  int
	}{{"192.0.2.1:1234", 403}, {"127.0.0.1:1234", 200}} {
		request.RemoteAddr = peer.address
		response := httptest.NewRecorder()
		service.ServeHTTP(response, request)
		if response.Code != peer.status {
			t.Fatalf("unexpected token access from %s: %d", peer.address, response.Code)
		}
	}
	login := httptest.NewRecorder()
	if !accounts.issue(login, httptest.NewRequest("GET", "https://overlook.example.org/", nil), "alice") {
		t.Fatal("could not create web session")
	}
	cookie := login.Result().Cookies()[0]
	for _, test := range []struct{ path, expected string }{{"/", "<html"}, {"/terminal/widgets/notes", "alice-only notes"}} {
		req := httptest.NewRequest("GET", "https://overlook.example.org"+test.path, nil)
		req.AddCookie(cookie)
		result := httptest.NewRecorder()
		service.ServeHTTP(result, req)
		if result.Code != 200 || !strings.Contains(result.Body.String(), test.expected) {
			t.Fatalf("web session no longer works at %s", test.path)
		}
	}
}

func TestTerminalWeatherUsesTheSameProviderAndCoalescesRequests(t *testing.T) {
	store := terminalStore(t, "sample note")
	state := store.Snapshot()
	for _, id := range []string{"weather-east", "weather-west"} {
		state.Pages[0].Widgets = append(state.Pages[0].Widgets, Widget{
			ID: id, Kind: "weather", Title: "Forecast " + id, Place: &Place{"Example", 1, 2}, Units: "celsius",
		})
	}
	if _, err := store.Save(state); err != nil {
		t.Fatal(err)
	}
	connectors := newConnectorService()
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	connectors.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return forecastResponse(req, 200, exampleForecast), nil
	})
	service := newHandler(store, Config{}, connectors)
	request := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "http://localhost"+path, nil)
		out := httptest.NewRecorder()
		service.ServeHTTP(out, req)
		return out
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		out := request("/api/weather/weather-east")
		if out.Code != 200 || !strings.Contains(out.Body.String(), `"temperature":12.5`) || strings.Contains(out.Body.String(), `"data"`) {
			t.Error("browser forecast JSON contract changed")
		}
	})
	<-started
	workers.Go(func() {
		out := request("/terminal/widgets/weather-west?format=json")
		if out.Code != 200 || !strings.Contains(out.Body.String(), `"place":"Example"`) || !strings.Contains(out.Body.String(), `"temperature":12.5`) {
			t.Error("terminal weather did not get the same forecast")
		}
	})
	close(release)
	workers.Wait()
	if calls.Load() != 1 {
		t.Fatalf("shared cache sent %d provider requests", calls.Load())
	}
}

func TestTerminalTaskAuthorization(t *testing.T) {
	owner := terminalStore(t, "owner note")
	alice := terminalStore(t, "alice note")
	for _, store := range []*Store{owner, alice} {
		d := store.Snapshot()
		d.Pages[0].Widgets = append(d.Pages[0].Widgets, Widget{ID: "tasks-personal", Kind: "task-list", Title: "Tasks", Provider: "private"})
		if _, err := store.Save(d); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "todo.txt")
	if err := os.WriteFile(file, []byte("An owner-only task\n"), 0600); err != nil {
		t.Fatal(err)
	}
	values := &Accounts{users: map[string]account{"owner": {store: owner}, "alice": {store: alice}}}
	ownerToken, ownerHash := token.New()
	aliceToken, aliceHash := token.New()
	access, err := OpenTerminalAccess(t.Context(), t.TempDir(), "", values, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = access.Close() })
	for name, digest := range map[string]string{"owner": ownerHash, "alice": aliceHash} {
		if ok, err := access.enroll(t.Context(), name, "token", "test", digest); err != nil || !ok {
			t.Fatalf("could not enroll the test credential: %v", err)
		}
	}
	service := NewService(owner, Config{Accounts: values, Terminal: access,
		TaskSources: []TaskSource{{ID: "private", Format: "todo.txt", Path: file, Users: []string{"owner"}}}})
	if res := terminalRequest(service, "GET", "/terminal/widgets/tasks-personal?format=text", "", ownerToken); res.Code != 200 ||
		!strings.Contains(res.Body.String(), "owner-only task") {
		t.Fatal("owner could not read the task export")
	}
	for _, url := range []string{"/terminal/widgets/tasks-personal?format=json", "/terminal?format=json"} {
		if res := terminalRequest(service, "GET", url, "", aliceToken); strings.Contains(res.Body.String(), "owner-only task") {
			t.Fatal("private task export crossed account boundaries")
		}
	}
}

func TestTerminalTextAndResize(t *testing.T) {
	store := terminalStore(t, "sample note")
	model := terminalModel{ctx: t.Context(), service: NewService(store, Config{}), viewer: viewer{Store: store},
		dashboard: store.Snapshot(), width: 80, height: 20}
	if !strings.Contains(model.View().Content, "> Quick links") {
		t.Fatal("wide layout should list widgets and show the active selection")
	}
	for _, format := range []bool{false, true} {
		style := terminalStyle{width: 24, color: format, palette: "slate"}
		out := style.widget(widgetData{Title: "\x1b]52;c;unsafe\aHeading", Data: noteData{"visible\x1b[2Jtext\u202e\nend"}})
		if strings.Contains(out, "unsafe") || strings.Contains(out, "\x1b[2J") || strings.ContainsRune(out, '\u202e') ||
			!strings.Contains(ansi.Strip(out), "visibletext\nend") || strings.ContainsRune(out, '\x1b') != format {
			t.Errorf("unsafe terminal output %q", out)
		}
	}
	next, _ := model.Update(tea.WindowSizeMsg{Width: 24, Height: 7})
	model = next.(terminalModel)
	for _, line := range strings.Split(model.View().Content, "\n") {
		if ansi.StringWidth(line) > 24 {
			t.Fatalf("resize overflow: %q", line)
		}
	}
	next, cmd := model.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	model = next.(terminalModel)
	next, _ = model.Update(cmd())
	if next.(terminalModel).page != 1 || !strings.Contains(next.View().Content, "Work note") {
		t.Fatal("keyboard navigation did not load the selected page")
	}
}

func TestTerminalJSONEscapesControlsWithoutChangingData(t *testing.T) {
	note := noteData{Text: "Unicode \u009b\u202e\U000e0001 text\x1b]52;c;test\a"}
	var output bytes.Buffer
	if err := encodeTerminalJSON(&output, note); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(output.String(), "\u009b\u202e\U000e0001\x1b\a") {
		t.Fatal("JSON returned raw terminal control codes")
	}
	var read noteData
	if err := json.Unmarshal(output.Bytes(), &read); err != nil || read != note {
		t.Fatal("JSON escaping changed the underlying data")
	}
}

func FuzzTerminalTextRemovesControls(f *testing.F) {
	f.Add("A headline\x1b[2J with a title\u009b\u202e")
	f.Add("\x1b]52;c;clipboard\aLine\nTwo")
	f.Fuzz(func(t *testing.T, input string) {
		for _, r := range terminalText(input, true) {
			if unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && r != '\n' {
				t.Fatalf("unsafe character passed through: %U", r)
			}
		}
	})
}

type waitingReader struct {
	context.Context
	ready chan struct{}
	once  sync.Once
}

func (r *waitingReader) Done() <-chan struct{} {
	r.once.Do(func() { close(r.ready) })
	return r.Context.Done()
}

func TestSharedFetchKeepsWorkingForAnotherReader(t *testing.T) {
	var group singleflight.Group
	var requests atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	fetch := func(ctx context.Context) (int, error) {
		if requests.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return 42, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	first, cancel := context.WithCancel(t.Context())
	defer cancel()
	firstError := make(chan error, 1)
	go func() {
		_, err := joinFetch(first, &group, "same provider request", fetch)
		firstError <- err
	}()
	<-started
	other := &waitingReader{Context: t.Context(), ready: make(chan struct{})}
	secondValue := make(chan int, 1)
	go func() {
		value, _ := joinFetch(other, &group, "same provider request", fetch)
		secondValue <- value
	}()
	<-other.ready
	cancel()
	if err := <-firstError; err != context.Canceled {
		t.Errorf("first reader returned %v", err)
	}
	close(release)
	if value := <-secondValue; value != 42 || requests.Load() != 1 {
		t.Fatalf("second reader got %d from %d requests", value, requests.Load())
	}
}

func TestSSHAuthenticatesExistingAccountsAndServesPlainSnapshots(t *testing.T) {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	owner := terminalStore(t, "owner clipboard")
	alice := terminalStore(t, "alice clipboard")
	accounts := &Accounts{users: map[string]account{"owner": {store: owner}, "alice": {store: alice}}}
	file := filepath.Join(t.TempDir(), "access.json")
	public := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	raw, _ := json.Marshal(map[string]any{"users": []map[string]any{{"username": "alice", "sshKeys": []string{public}}}})
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	access, err := OpenTerminalAccess(t.Context(), t.TempDir(), file, accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = access.Close() })
	service := NewService(owner, Config{Accounts: accounts, Terminal: access})
	server, err := service.NewSSHServer(filepath.Join(t.TempDir(), "host-key"))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		<-closed
	})
	dial := func(name string) (*ssh.Client, error) {
		return ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{User: name,
			Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.FixedHostKey(server.HostSigners[0].PublicKey()),
			Timeout: 3 * time.Second})
	}
	if wrong, err := dial("owner"); err == nil {
		wrong.Close()
		t.Fatal("Alice's key authenticated as owner")
	}
	client, err := dial("alice")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	out, err := session.Output("echo unexpected")
	if err == nil || len(out) != 0 {
		t.Fatal("SSH command requests must not be used to run a shell")
	}
	var exit *ssh.ExitError
	if !errors.As(err, &exit) {
		t.Fatal(err)
	}
	session, err = client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	var snapshot strings.Builder
	session.Stdout = &snapshot
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
	if err := session.Wait(); err != nil || !strings.Contains(snapshot.String(), "alice clipboard") ||
		strings.Contains(snapshot.String(), "owner clipboard") || strings.ContainsRune(snapshot.String(), '\x1b') {
		t.Fatalf("unexpected SSH snapshot, err=%v", err)
	}
	checkSSHPTY(t, client)
	live, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if err := live.RequestPty("xterm-256color", 20, 90, ssh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	stdout, err := live.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := live.Shell(); err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, stdout, "Quick links")
	_, id := access.lookup(t.Context(), "key", ssh.FingerprintSHA256(signer.PublicKey()))
	if found, err := access.revoke(t.Context(), "alice", id); err != nil || !found {
		t.Fatalf("could not revoke live SSH key: %v", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- live.Wait() }()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("revoking a key left its live session running")
	}
	if newClient, err := dial("alice"); err == nil {
		newClient.Close()
		t.Fatal("revoked key could reconnect")
	}
}

func checkSSHPTY(t *testing.T, client *ssh.Client) {
	t.Helper()
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.RequestPty("xterm-256color", 20, 90, ssh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	input, err := session.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := session.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, output, "Quick links")
	if err := session.WindowChange(8, 36); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(input, "\t"); err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, output, "Work note")
	if _, err := io.WriteString(input, "q"); err != nil {
		t.Fatal(err)
	}
	if err := session.Wait(); err != nil {
		t.Fatal(err)
	}
}

func waitForTerminal(t *testing.T, output io.Reader, target string) {
	t.Helper()
	done := make(chan bool, 1)
	go func() {
		var previous string
		buffer := make([]byte, 4096)
		for {
			n, err := output.Read(buffer)
			text := previous + string(buffer[:n])
			if strings.Contains(text, target) {
				done <- true
				return
			}
			if err != nil {
				done <- false
				return
			}
			previous = text[max(0, len(text)-len(target)):]
		}
	}()
	select {
	case success := <-done:
		if !success {
			t.Fatalf("SSH output closed before %q appeared", target)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("SSH output did not show %q", target)
	}
}

func TestTerminalEnrollmentRejectsInvalidOrAmbiguousCredentials(t *testing.T) {
	file := filepath.Join(t.TempDir(), "access.json")
	_, digest := token.New()
	accounts := &Accounts{users: map[string]account{"owner": {}, "alice": {}}}
	for _, raw := range []string{
		`{}`,
		`{"users":[]}`,
		`{"users":[{"username":"absent","tokenHashes":["` + digest + `"]}]}`,
		`{"users":[{"username":"owner","tokenHashes":["not-a-hash"]}]}`,
		`{"users":[{"username":"owner","tokenHashes":["` + digest + `"]},{"username":"alice","tokenHashes":["` + digest + `"]}]}`,
		`{"users":[{"username":"owner","sshKeys":["bad"]}]}`,
		`{"users":[{"username":"owner","tokenHashes":["` + digest + `"],"password":"guess"}]}`,
		`{"users":[{"username":"owner","tokenHashes":["` + digest + `"]}]}{}`,
	} {
		if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if access, err := OpenTerminalAccess(t.Context(), t.TempDir(), file, accounts, false); err == nil || access != nil {
			t.Fatal("accepted invalid or ambiguous enrollment")
		}
	}
	good := `{"users":[{"username":"owner","tokenHashes":["` + digest + `"]}]}`
	if err := os.WriteFile(file, []byte(good), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readLegacyTerminalAccess(file, accounts, false); err == nil {
		t.Fatal("loaded credentials from a public file")
	}
}
