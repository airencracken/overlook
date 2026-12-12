//go:build !no_ssh

// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/crypto/ssh"
)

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
	accounts := &Accounts{users: map[string]account{"owner": {store: owner}, "alice": {store: alice, key: "alice-previous"}}}
	file := filepath.Join(t.TempDir(), "access.json")
	public := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	raw, _ := json.Marshal(map[string]any{"users": []map[string]any{{"username": "alice-previous", "sshKeys": []string{public}}}})
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	access, err := OpenTerminalAccess(t.Context(), t.TempDir(), file, accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = access.Close() })
	calendars := openTestSettings(t, t.TempDir()).CalendarConnections()
	const calendarURL = "https://calendar.example/private-ssh-fixture.ics"
	if err := calendars.update(t.Context(), "alice-previous", "save", "", "Personal", calendarURL); err != nil {
		t.Fatal(err)
	}
	choices, err := calendars.choices(t.Context(), "alice-previous")
	if err != nil || len(choices) != 1 {
		t.Fatalf("calendar fixture: %v, %v", choices, err)
	}
	d := alice.Snapshot()
	d.Pages[0].Widgets = append(d.Pages[0].Widgets, Widget{ID: "dates", Kind: "agenda", Title: "Dates",
		Calendars: []string{choices[0].ID}})
	if _, err := alice.Save(d); err != nil {
		t.Fatal(err)
	}
	service := NewService(owner, Config{Accounts: accounts, Terminal: access, Calendars: calendars})
	service.calendars.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != calendarURL {
			t.Error("SSH fetched the wrong calendar")
		}
		date := time.Now().UTC().AddDate(0, 0, 1).Format("20060102")
		body := calendarFixture("BEGIN:VEVENT\nUID:date\nDTSTART;VALUE=DATE:" + date + "\nSUMMARY:SSH calendar appointment\nEND:VEVENT")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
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
	if previous, err := dial("alice-previous"); err == nil {
		previous.Close()
		t.Fatal("an SSH key authenticated with the previous login name")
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
		!strings.Contains(snapshot.String(), "SSH calendar appointment") || strings.Contains(snapshot.String(), calendarURL) ||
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
	if found, err := access.revoke(t.Context(), "alice-previous", id); err != nil || !found {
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

func TestTerminalPageSwitchUsesSelectedTimeZone(t *testing.T) {
	store := terminalStore(t, "sample")
	data := store.Snapshot()
	data.Pages[1].TimeZone = "Asia/Tokyo"
	data.Pages[1].Widgets = []Widget{{ID: "destination-clock", Kind: "clock", Title: "Destination clock"}}
	model := terminalModel{ctx: t.Context(), service: NewService(store, Config{}), viewer: viewer{Store: store},
		dashboard: data, width: 80, height: 20}
	next, load := model.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	next, _ = next.Update(load())
	if !strings.Contains(next.View().Content, "Asia/Tokyo") {
		t.Fatal("the SSH dashboard used the previous page's time zone")
	}
}

func TestSSHSharedPageNavigation(t *testing.T) {
	f := sharedTerminalFixture(t)
	// The SSH dashboard moves to the shared page with Tab.
	v := viewer{Store: f.owner, Name: "marcus", key: "owner"}
	model := terminalModel{ctx: t.Context(), service: f.service, viewer: v, dashboard: f.service.viewDashboard(v), width: 100, height: 30}
	var next tea.Model = model
	for range len(model.dashboard.Pages) - 1 {
		var load tea.Cmd
		next, load = next.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		next, _ = next.Update(load())
	}
	if view := next.View().Content; !strings.Contains(view, "Fridge door") || !strings.Contains(view, "Changed by sam") {
		t.Fatalf("SSH did not show the shared page:\n%s", view)
	}
}
