// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
	"github.com/airencracken/overlook/internal/familybook"
)

const (
	bookCSRFPurpose = "overlook-family-book"
	// bookStall is how long an upload or download may stand still.
	bookStall = time.Minute
)

var bookTemplate = template.Must(template.ParseFS(assets, "book.html"))

// OpenFamilyBook opens the household's book under the data directory.
func OpenFamilyBook(data string) (*familybook.Draft, error) {
	return familybook.OpenDraft(filepath.Join(data, "family-book"))
}

func (s *Service) registerBook(mux *http.ServeMux) {
	mux.HandleFunc("GET /book", s.bookPage)
	mux.HandleFunc("POST /book/{action}", s.bookAction)
	mux.HandleFunc("POST /book/add", s.bookAdd)
	mux.HandleFunc("GET /book/download", s.bookDownload)
	mux.HandleFunc("GET /book/pages/{$}", s.bookPages)
	mux.HandleFunc("GET /book/pages/book.css", s.bookStyle)
	mux.HandleFunc("GET /book/pages/photos/{name}", s.bookPhoto)
}

// bookMember names the signed-in account, or answers and returns "".
func (s *Service) bookMember(w http.ResponseWriter, r *http.Request) string {
	account := s.authenticatedAccountKey(currentViewer(r))
	if account == "" {
		http.NotFound(w, r)
		return ""
	}
	if s.accounts != nil {
		if err := s.book.Keep(func(by string) bool { return s.accounts.nameForKey(by) != "" }); err != nil {
			slog.Error("family book: remove a deleted account's part", "error", err)
			http.Error(w, "Could not open the family book.", http.StatusInternalServerError)
			return ""
		}
	}
	return account
}

func (s *Service) bookCSRF(r *http.Request) string {
	session, ok := s.settingsSession(r)
	if !ok {
		return ""
	}
	return token.SessionCSRF(session, bookCSRFPurpose)
}

// bookExport says where a member finds their export in an app.
type bookExport struct{ Name, URL, Adds string }

func (s *Service) bookExports() []bookExport {
	var out []bookExport
	for _, app := range []struct{ id, name, path, adds string }{
		{"imvault", "Imvault", "/settings/account", "Photos and album names"},
		{"folkweave", "Folkweave", "/account", "Posts, photos and events"},
		{"witmoot", "Witmoot", "/account", "What you wrote in conversations"},
		{"songstead", "Songstead", "/account", "Songs you shared with everyone"},
	} {
		if base := s.apps().address(app.id); base != "" {
			out = append(out, bookExport{app.name, strings.TrimRight(base, "/") + app.path, app.adds})
		} else {
			out = append(out, bookExport{Name: app.name, Adds: app.adds})
		}
	}
	return out
}

type bookPart struct {
	familybook.Part
	Added string // who added it
	Mine  bool
}

type bookLeft struct{ Ref, What string }

func (s *Service) bookPage(w http.ResponseWriter, r *http.Request) {
	if account := s.bookMember(w, r); account != "" {
		s.showBook(w, r, account, http.StatusOK, "")
	}
}

func (s *Service) showBook(w http.ResponseWriter, r *http.Request, account string, status int, problem string) {
	d := currentViewer(r).Store.current()
	page := struct {
		Theme, CSRF, Problem string
		Palette              template.HTMLAttr
		Exports              []bookExport
		Started, Starter     bool
		StartedBy            string
		Book                 familybook.State
		Parts                []bookPart
		Left                 []bookLeft
		Year                 int
	}{Theme: d.Theme, CSRF: s.bookCSRF(r), Problem: problem, Palette: ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage)),
		Exports: s.bookExports(), Year: time.Now().Year()}
	state, err := s.book.State()
	if err == nil {
		page.Started, page.Starter, page.Book = true, state.Starter == account, state
		page.StartedBy = s.bookName(state.Starter)
		for _, p := range state.Parts {
			page.Parts = append(page.Parts, bookPart{p, s.bookName(p.By), state.May(account, p)})
		}
		for _, ref := range state.Without {
			if part, ok := state.Part(ref); ok && state.May(account, part) {
				page.Left = append(page.Left, bookLeft{ref, s.book.Describe(ref)})
			}
		}
	} else if !errors.Is(err, familybook.ErrNoBook) {
		slog.Error("family book: load", "error", err)
		http.Error(w, "Could not open the family book.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := bookTemplate.Execute(w, page); err != nil {
		slog.Warn("could not render the family book page", "error", err)
	}
}

func (s *Service) bookName(account string) string {
	if s.accounts == nil {
		return "you"
	}
	if name := s.accounts.nameForKey(account); name != "" {
		return name
	}
	return "somebody who has left"
}

// bookProblem turns an error into words for the member.
func bookProblem(err error) (int, string) {
	switch {
	case errors.Is(err, familybook.ErrNoBook), errors.Is(err, familybook.ErrStarted):
		return http.StatusConflict, "Someone changed the book meanwhile. This is how it looks now."
	case errors.Is(err, familybook.ErrNotYours):
		return http.StatusForbidden, "Only the person who added this, or who started the book, can do that."
	case errors.Is(err, familybook.ErrTaken):
		return http.StatusConflict, "Somebody else already added that export. They, or whoever started the book, can remove it."
	case errors.Is(err, familybook.ErrBusy):
		return http.StatusConflict, "Your other upload is still under way. Wait for it to finish."
	case errors.Is(err, familybook.ErrTooLarge):
		return http.StatusRequestEntityTooLarge, "That file is larger than 20 GiB."
	case errors.Is(err, familybook.ErrNothing):
		return http.StatusUnprocessableEntity, "Nothing you shared in that export is from the book’s year."
	case errors.Is(err, fs.ErrNotExist):
		return http.StatusNotFound, "That is no longer in the book."
	}
	return 0, ""
}

func (s *Service) bookAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if !slices.Contains([]string{"start", "remove", "leave-out", "put-back", "discard"}, action) {
		http.NotFound(w, r)
		return
	}
	account := s.bookMember(w, r)
	if account == "" || !parseAccountForm(w, r) {
		return
	}
	if len(r.PostForm["csrf"]) != 1 || !token.Equal(s.bookCSRF(r), r.PostForm.Get("csrf")) {
		http.Error(w, "Reopen the family book and try again.", http.StatusForbidden)
		return
	}
	ref, next := r.PostForm.Get("ref"), "/book"
	var err error
	switch action {
	case "start":
		var year int
		if year, err = strconv.Atoi(r.PostForm.Get("year")); err == nil {
			err = s.book.Start(account, r.PostForm.Get("title"), year, r.PostForm.Get("timezone"))
		}
	case "remove":
		err = s.book.Remove(account, ref)
	case "leave-out":
		err, next = s.book.LeaveOut(account, ref, true), "/book/pages/?edit=1"
		if page, convErr := strconv.Atoi(r.PostForm.Get("page")); convErr == nil && page > 0 {
			next += "#p" + strconv.Itoa(page)
		}
	case "put-back":
		err = s.book.LeaveOut(account, ref, false)
	case "discard":
		err = s.book.Discard(account)
	}
	if err != nil {
		status, message := bookProblem(err)
		if status == 0 && action == "start" {
			status, message = http.StatusUnprocessableEntity, "Give the book a title of up to 80 characters, a year, and a time zone such as America/Los_Angeles."
		}
		if status == 0 {
			slog.Error("family book: "+action, "error", err)
			status, message = http.StatusInternalServerError, "Could not save the family book. Try again."
		}
		s.showBook(w, r, account, status, message)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// moving pushes the server's deadlines ahead while bytes keep flowing, so a
// big export has time and a stalled connection does not.
type moving struct {
	io.Reader
	io.Writer
	control *http.ResponseController
}

func (m moving) Read(p []byte) (int, error) {
	_ = m.control.SetReadDeadline(time.Now().Add(bookStall))
	return m.Reader.Read(p)
}

func (m moving) Write(p []byte) (int, error) {
	_ = m.control.SetWriteDeadline(time.Now().Add(bookStall))
	return m.Writer.Write(p)
}

func (s *Service) bookAdd(w http.ResponseWriter, r *http.Request) {
	account := s.bookMember(w, r)
	if account == "" {
		return
	}
	if !sameOrigin(r) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "Cross-site request blocked", http.StatusForbidden)
		return
	}
	control := http.NewResponseController(w)
	parts, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}
	// The proof comes before the file, so nothing is stored without it.
	proof, err := parts.NextPart()
	if err != nil || proof.FormName() != "csrf" {
		http.Error(w, "Reopen the family book and try again.", http.StatusForbidden)
		return
	}
	given, err := io.ReadAll(io.LimitReader(proof, 256))
	if err != nil || !token.Equal(s.bookCSRF(r), string(given)) {
		http.Error(w, "Reopen the family book and try again.", http.StatusForbidden)
		return
	}
	file, err := parts.NextPart()
	if err != nil || file.FormName() != "export" {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}
	_, err = s.book.Add(r.Context(), account, moving{Reader: file, control: control})
	// Reading and saving a big export can outlast the server's usual limit.
	_ = control.SetWriteDeadline(time.Now().Add(bookStall))
	if err == nil {
		http.Redirect(w, r, "/book", http.StatusSeeOther)
		return
	}
	status, message := bookProblem(err)
	if status == 0 {
		// Most often this is another kind of file. The log has the details.
		slog.Warn("family book: add an export", "error", err)
		status, message = http.StatusUnprocessableEntity, "Overlook could not read that file. Choose the export exactly as you downloaded it from Imvault, Folkweave, Witmoot or Songstead."
	}
	s.showBook(w, r, account, status, message)
}

func (s *Service) bookPages(w http.ResponseWriter, r *http.Request) {
	account := s.bookMember(w, r)
	if account == "" {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.book.Page(w, account, familybook.Editing{On: r.URL.Query().Get("edit") == "1", CSRF: s.bookCSRF(r)}); err != nil {
		s.showBook(w, r, account, http.StatusConflict, "There is nothing to show yet. Add an export first, or put something back.")
	}
}

func (s *Service) bookStyle(w http.ResponseWriter, r *http.Request) {
	if s.bookMember(w, r) == "" {
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, _ = w.Write(familybook.Style())
}

func (s *Service) bookPhoto(w http.ResponseWriter, r *http.Request) {
	if s.bookMember(w, r) == "" {
		return
	}
	ref, ok := strings.CutSuffix(r.PathValue("name"), ".jpg")
	if !ok {
		http.NotFound(w, r)
		return
	}
	// Photos wait their turn to be drawn, so each may take a while.
	control := http.NewResponseController(w)
	_ = control.SetWriteDeadline(time.Now().Add(5 * bookStall))
	data, err := s.book.Photo(r.Context(), ref)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, context.Canceled) {
			slog.Warn("family book: draw a photo", "error", err)
		}
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (s *Service) bookDownload(w http.ResponseWriter, r *http.Request) {
	account := s.bookMember(w, r)
	if account == "" {
		return
	}
	state, err := s.book.State()
	if err != nil || len(state.Parts) == 0 {
		s.showBook(w, r, account, http.StatusConflict, "There is nothing to download yet. Add an export first.")
		return
	}
	control := http.NewResponseController(w)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="family-book-`+strconv.Itoa(state.Year)+`.zip"`)
	if err := s.book.Download(r.Context(), moving{Writer: w, control: control}); err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("family book: download", "error", err)
		}
		// End without a proper finish, so the browser reports it as failed.
		panic(http.ErrAbortHandler)
	}
}
