// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/quick"

	"github.com/airencracken/comfylib/token"
)

// textFields puts a value in each member-written text field of a dashboard.
var textFields = map[string]func(*Dashboard, string){
	"note":              func(d *Dashboard, v string) { d.Pages[0].Widgets[1].Text = v },
	"checklist item":    func(d *Dashboard, v string) { d.Pages[0].Widgets[3].Tasks = []Task{{v, false}} },
	"link name":         func(d *Dashboard, v string) { d.Pages[0].Widgets[0].Links = []Link{{v, "https://example.org/"}} },
	"page name":         func(d *Dashboard, v string) { d.Pages[0].Name = v },
	"widget title":      func(d *Dashboard, v string) { d.Pages[0].Widgets[1].Title = v },
	"date name":         func(d *Dashboard, v string) { d.Pages[0].Widgets = append(d.Pages[0].Widgets, agendaWith(v)) },
	"photo description": func(d *Dashboard, v string) { d.Pages[0].Widgets = append(d.Pages[0].Widgets, photoWith(v)) },
	"feed name":         func(d *Dashboard, v string) { d.Pages[0].Widgets = append(d.Pages[0].Widgets, headlinesWith(v)) },
}

func agendaWith(label string) Widget {
	return Widget{ID: "dates", Kind: "agenda", Title: "Dates", TimeZone: "UTC", Events: []AgendaEvent{{Label: label, Date: "2026-12-24"}}}
}

func photoWith(description string) Widget {
	return Widget{ID: "photo", Kind: "photo", Title: "Photo", Photo: &Photo{ImageURL: "https://example.org/a.jpg", Description: description}}
}

func headlinesWith(label string) Widget {
	return Widget{ID: "news", Kind: "headlines", Title: "News", Limit: 3, Links: []Link{{label, "https://example.org/feed.xml"}}}
}

func TestControlCharactersAreNotReportedAsLength(t *testing.T) {
	for name, set := range textFields {
		t.Run(name, func(t *testing.T) {
			d := initial(nil)
			set(&d, "fine")
			if err := validate(d); err != nil {
				t.Fatalf("plain text was refused: %v", err)
			}
			for _, bad := range []string{"bell\x07", "nul\x00", "escape\x1b[31m", "\u0085next line", "\x7f"} {
				d := initial(nil)
				set(&d, bad)
				err := validate(d)
				if err == nil || !strings.Contains(err.Error(), "control characters") || strings.Contains(err.Error(), "up to") ||
					strings.Contains(err.Error(), "between") {
					t.Fatalf("%q got %v", bad, err)
				}
			}
			d = initial(nil)
			set(&d, strings.Repeat("z", 5001))
			if err := validate(d); err == nil || strings.Contains(err.Error(), "control") {
				t.Fatalf("long text got %v", err)
			}
		})
	}
	d := initial(nil)
	d.Pages[0].Widgets[1].Text = "line one\nline two\r\n\tindented"
	if err := validate(d); err != nil {
		t.Fatalf("a note lost its line breaks and tabs: %v", err)
	}
	d.Pages[0].Widgets[1].Text = "tab\x0bvertical"
	if err := validate(d); err == nil || !strings.Contains(err.Error(), "line breaks and tabs are fine") {
		t.Fatalf("a note with a vertical tab got %v", err)
	}
	d.Pages[0].Widgets[1].Text = strings.Repeat("z", 5001)
	if err := validate(d); err == nil || !strings.Contains(err.Error(), "5,000") {
		t.Fatalf("a long note got %v", err)
	}
	d.Pages[0].Widgets[1].Text = "\xff"
	if err := validate(d); err == nil || !strings.Contains(err.Error(), "control characters") {
		t.Fatalf("a note with invalid UTF-8 got %v", err)
	}
}

func TestCheckTextAgreesWithTextOK(t *testing.T) {
	property := func(value string, max uint8, allowEmpty, multiline bool) bool {
		err := checkText(value, int(max), allowEmpty, multiline, "the field", "too long")
		if (err == nil) != textOK(value, int(max), allowEmpty, multiline) {
			return false
		}
		return err == nil || (err.Error() == "too long") != controlText(value, multiline)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 2000}); err != nil {
		t.Fatal(err)
	}
}

func TestNoteControlCharacterMessageReachesTheEditor(t *testing.T) {
	store, err := openTestDashboard(t, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(store, Config{})
	d := store.Snapshot()
	d.Pages[0].Widgets[1].Text = "shopping\x07list"
	body, _ := json.Marshal(d)
	req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1/api/dashboard", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Dashboard-Request", "1")
	rec := httptest.NewRecorder()
	service.ServeHTTP(rec, req)
	var reply map[string]string
	if rec.Code != http.StatusBadRequest || json.Unmarshal(rec.Body.Bytes(), &reply) != nil ||
		reply["error"] != "Notes: remove control characters from the note; line breaks and tabs are fine" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	if store.Snapshot().Pages[0].Widgets[1].Text != "" {
		t.Fatal("a refused note was saved")
	}
}

func TestSettingsLabelsExplainControlCharacters(t *testing.T) {
	owner := terminalStore(t, "owner-only")
	accounts := &Accounts{users: map[string]account{"owner": {store: owner}}, sessions: map[string]accountSession{}}
	access, err := OpenTerminalAccess(t.Context(), t.TempDir(), "", accounts, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = access.Close() }()
	service := NewService(owner, Config{Accounts: accounts, Terminal: access})
	login := httptest.NewRecorder()
	if !accounts.issue(login, httptest.NewRequest("GET", "https://overlook.example.org/", nil), "owner") {
		t.Fatal("could not issue test session")
	}
	cookie := login.Result().Cookies()[0]
	for label, want := range map[string]string{
		"laptop\tkey":           "Remove line breaks, tabs, and other control characters from the name.",
		strings.Repeat("z", 65): "Enter a name up to 64 characters.",
	} {
		fields := url.Values{"csrf": {token.SessionCSRF(cookie.Value, "overlook-terminal-credentials")}, "label": {label}}
		req := httptest.NewRequest("POST", "https://overlook.example.org/settings/terminal/token", strings.NewReader(fields.Encode()))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		service.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("label %q got %d", label, rec.Code)
		}
	}
	for label, want := range map[string]error{"Family\x1b": errCalendarControl, strings.Repeat("z", 65): errCalendarLabel} {
		connections := &CalendarConnections{db: openTestSettings(t, t.TempDir()).db}
		if err := connections.update(t.Context(), "owner", "save", "", label, "https://example.org/a.ics"); err != want {
			t.Errorf("calendar label %q got %v", label, err)
		}
	}
}
