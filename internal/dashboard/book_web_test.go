// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/overlook/internal/familybook"
)

const bookSongs = `{"format":"songstead-account","user":{"id":1,"username":"USER"},"recommendations":[{"SenderID":1,"Title":"Moon River <b>","CreatedAt":1789853000}]}`

func bookHarness(t *testing.T) (*imvaultHarness, *familybook.Draft) {
	t.Helper()
	h := newImvaultHarness(t)
	book, err := OpenFamilyBook(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.service = NewService(h.accounts.users["alice"].store, Config{Accounts: h.accounts, Imvault: h.imvault, Book: book, PlainHTTP: connect.ThisMachine})
	return h, book
}

var bookCSRFField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (h *imvaultHarness) bookProof(user string) string {
	h.t.Helper()
	found := bookCSRFField.FindStringSubmatch(h.get("/book", user).Body.String())
	if found == nil {
		h.t.Fatal("the page has no form")
	}
	return found[1]
}

func (h *imvaultHarness) bookPost(action, user string, form url.Values) *httptest.ResponseRecorder {
	h.t.Helper()
	form.Set("csrf", h.bookProof(user))
	return h.post("/book/"+action, user, form)
}

func bookUpload(t *testing.T, fields ...string) (io.Reader, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for n := 0; n < len(fields); n += 2 {
		w, err := form.CreateFormFile(fields[n], "x")
		if err == nil {
			_, err = io.WriteString(w, fields[n+1])
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, form.FormDataContentType()
}

func (h *imvaultHarness) bookAdd(user string, header map[string]string, fields ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	body, kind := bookUpload(h.t, fields...)
	r := httptest.NewRequest(http.MethodPost, imvaultSite+"/book/add", body)
	r.Header.Set("Content-Type", kind)
	for name, value := range header {
		r.Header.Set(name, value)
	}
	return h.do(r, user)
}

func TestTheFamilyBookFromStartToDownload(t *testing.T) {
	h, _ := bookHarness(t)
	if w := h.get("/", "guest"); !strings.Contains(w.Body.String(), `href="/book"`) {
		t.Error("the dashboard does not link to the book")
	}
	if w := h.get("/book/pages/", "alice"); w.Code != http.StatusConflict {
		t.Errorf("a book nobody started: %d", w.Code)
	}
	if w := h.bookPost("start", "alice", url.Values{"title": {"Home <i>"}, "year": {"2026"}, "timezone": {"Mars"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("a bad zone: %d", w.Code)
	}
	if w := h.bookPost("start", "alice", url.Values{"title": {"Home <i>"}, "year": {"2026"}, "timezone": {"UTC"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	if w := h.bookPost("start", "guest", url.Values{"title": {"Mine"}, "year": {"2026"}, "timezone": {"UTC"}}); w.Code != http.StatusConflict {
		t.Errorf("a second book: %d", w.Code)
	}
	if w := h.bookAdd("guest", nil, "csrf", h.bookProof("guest"), "export", strings.Replace(bookSongs, "USER", "sam", 1)); w.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	page := h.get("/book", "alice").Body.String()
	for _, want := range []string{"Home &lt;i&gt;, 2026", "sam, Songstead", "Added by guest", "1 note or song"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	read := h.get("/book/pages/", "alice")
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), "Moon River &lt;b&gt;") || strings.Contains(read.Body.String(), "<form") {
		t.Errorf("read: %d", read.Code)
	}
	ref := regexp.MustCompile(`name="ref" value="([^"]+)"`).FindStringSubmatch(h.get("/book/pages/?edit=1", "guest").Body.String())
	if ref == nil {
		t.Fatal("no way to leave the song out")
	}
	if w := h.bookPost("leave-out", "guest", url.Values{"ref": {ref[1]}, "page": {"3"}}); w.Header().Get("Location") != "/book/pages/?edit=1#p3" {
		t.Errorf("leave out: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := h.get("/book", "guest"); !strings.Contains(w.Body.String(), "Song: Moon River") {
		t.Error("what was left out cannot be put back")
	}
	if w := h.get("/book/pages/", "guest"); w.Code != http.StatusConflict {
		t.Errorf("an empty book: %d", w.Code)
	}
	if w := h.bookPost("put-back", "guest", url.Values{"ref": {ref[1]}}); w.Code != http.StatusSeeOther {
		t.Errorf("put back: %d", w.Code)
	}
	down := h.get("/book/download", "alice")
	if down.Header().Get("Content-Type") != "application/zip" || !strings.HasPrefix(down.Body.String(), "PK") || down.Header().Get("Content-Disposition") != `attachment; filename="family-book-2026.zip"` {
		t.Errorf("download: %d %v", down.Code, down.Header())
	}
	if w := h.bookPost("discard", "guest", url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("a guest deleted the book: %d", w.Code)
	}
	if w := h.bookPost("discard", "alice", url.Values{}); w.Code != http.StatusSeeOther {
		t.Errorf("discard: %d", w.Code)
	}
}

func TestTheFamilyBookNeedsSignInAndProof(t *testing.T) {
	h, book := bookHarness(t)
	if err := book.Start("alice", "Home", 2026, "UTC"); err != nil {
		t.Fatal(err)
	}
	songs := strings.Replace(bookSongs, "USER", "sam", 1)
	for _, path := range []string{"/book", "/book/pages/", "/book/pages/book.css", "/book/pages/photos/x-0.jpg", "/book/download"} {
		if w := h.get(path, ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s signed out: %d", path, w.Code)
		}
	}
	proof := h.bookProof("alice")
	for name, w := range map[string]*httptest.ResponseRecorder{
		"signed out":         h.bookAdd("", nil, "csrf", proof, "export", songs),
		"another's proof":    h.bookAdd("guest", nil, "csrf", proof, "export", songs),
		"no proof":           h.bookAdd("alice", nil, "export", songs),
		"proof after":        h.bookAdd("alice", nil, "export", songs, "csrf", proof),
		"another site":       h.bookAdd("alice", map[string]string{"Origin": "https://evil.example"}, "csrf", proof, "export", songs),
		"cross-site":         h.bookAdd("alice", map[string]string{"Sec-Fetch-Site": "cross-site"}, "csrf", proof, "export", songs),
		"no file":            h.bookAdd("alice", nil, "csrf", proof),
		"not an export":      h.bookAdd("alice", nil, "csrf", proof, "export", "hello"),
		"discard, no proof":  h.post("/book/discard", "alice", url.Values{}),
		"unknown action":     h.post("/book/publish", "alice", url.Values{"csrf": {proof}}),
		"photo without .jpg": h.get("/book/pages/photos/x-0", "alice"),
		"photo outside":      h.get("/book/pages/photos/..%2f..%2fbook.json", "alice"),
	} {
		if w.Code == http.StatusOK || w.Code == http.StatusSeeOther && w.Header().Get("Location") != "/login" {
			t.Errorf("%s: %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}
	if s, err := book.State(); err != nil || len(s.Parts) != 0 {
		t.Errorf("something was added: %v %+v", err, s)
	}
}

func TestADeletedAccountLeavesTheBook(t *testing.T) {
	h, book := bookHarness(t)
	if err := book.Start("alice", "Home", 2026, "UTC"); err != nil {
		t.Fatal(err)
	}
	if _, err := book.Add(t.Context(), "gone", strings.NewReader(strings.Replace(bookSongs, "USER", "gone", 1))); err != nil {
		t.Fatal(err)
	}
	if page := h.get("/book", "alice").Body.String(); strings.Contains(page, "gone, Songstead") {
		t.Error("a deleted account's things are still in the book")
	}
}

func TestTheFamilyBookIsOffWithoutSignIn(t *testing.T) {
	book, err := OpenFamilyBook(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := terminalStore(t, "notes")
	for name, service := range map[string]*Service{"no sign-in": NewService(store, Config{Book: book}), "no book": NewService(store, Config{})} {
		w := httptest.NewRecorder()
		service.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/book", nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

// A slow connection may take longer than the server's usual limits as long as
// it keeps moving.
func TestASlowUploadIsNotCutOff(t *testing.T) {
	h, book := bookHarness(t)
	if err := book.Start("alice", "Home", 2026, "UTC"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(h.service)
	server.Config.ReadTimeout, server.Config.WriteTimeout = 300*time.Millisecond, 300*time.Millisecond
	server.Start()
	defer server.Close()
	body, kind := bookUpload(t, "csrf", h.bookProof("alice"), "export", strings.Replace(bookSongs, "USER", "sam", 1)+strings.Repeat(" ", 64<<10))
	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	in, out := io.Pipe()
	go func() {
		for chunk := range slices.Chunk(raw, len(raw)/5+1) {
			_, _ = out.Write(chunk)
			time.Sleep(150 * time.Millisecond)
		}
		_ = out.Close()
	}()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/book/add", in)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", kind)
	r.AddCookie(h.cookies["alice"])
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	answer, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusSeeOther {
		t.Errorf("status %d", answer.StatusCode)
	}
}

func TestADamagedBookIsReported(t *testing.T) {
	data := t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "family-book"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "family-book", "book.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFamilyBook(data); err == nil {
		t.Error("a damaged book opened")
	}
}
