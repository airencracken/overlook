// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"errors"
	"html/template"
	"net/http"
	"strings"

	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
)

var calendarTemplate = template.Must(template.ParseFS(assets, "calendars.html"))

func (s *Service) calendarSourceChoices(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	account := s.authenticatedAccountKey(v)
	if s.calendarConnections == nil || account == "" {
		sendJSON(w, http.StatusOK, []calendarChoice{})
		return
	}
	choices, err := s.calendarConnections.choices(r.Context(), account)
	if err != nil {
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "Could not load calendar connections."})
		return
	}
	sendJSON(w, http.StatusOK, choices)
}

func (s *Service) calendarSettings(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	account := s.authenticatedAccountKey(v)
	if s.calendarConnections == nil || account == "" {
		http.NotFound(w, r)
		return
	}
	session := string(s.password[:])
	if s.accounts != nil {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			http.Error(w, "Sign in to manage calendar connections.", http.StatusUnauthorized)
			return
		}
		session = cookie.Value
	}
	csrf := token.SessionCSRF(session, "overlook-calendar-connections")
	status, message := http.StatusOK, ""
	if r.Method == http.MethodPost {
		if !parseAccountForm(w, r) {
			return
		}
		if len(r.PostForm["csrf"]) != 1 || !token.Equal(csrf, r.PostForm.Get("csrf")) {
			http.Error(w, "Reopen calendar settings and try again.", http.StatusForbidden)
			return
		}
		status, message = s.editCalendarConnection(account, r)
		if status == http.StatusOK {
			http.Redirect(w, r, "/settings/calendars", http.StatusSeeOther)
			return
		}
	}
	sources, err := s.calendarConnections.choices(r.Context(), account)
	if err != nil {
		http.Error(w, "Could not load calendar connections.", http.StatusInternalServerError)
		return
	}
	d := v.Store.Snapshot()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = calendarTemplate.Execute(w, struct {
		Theme, CSRF, Message string
		Palette              template.HTMLAttr
		Sources              []calendarChoice
		CanAdd               bool
	}{d.Theme, csrf, message, ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage)), sources, len(sources) < maxCalendarSources})
}

func (s *Service) editCalendarConnection(account string, r *http.Request) (int, string) {
	action := r.PathValue("action")
	id := r.PostForm.Get("id")
	if action != "save" && action != "remove" {
		return http.StatusNotFound, "Calendar action not found."
	}
	if len(r.PostForm["id"]) > 1 || len(r.PostForm["label"]) > 1 || len(r.PostForm["address"]) > 1 ||
		(id != "" && !ValidDashboardID(id)) || (action == "remove" && id == "") {
		return http.StatusBadRequest, "Invalid calendar connection."
	}
	err := s.calendarConnections.update(r.Context(), account, action, id,
		strings.TrimSpace(r.PostForm.Get("label")), strings.TrimSpace(r.PostForm.Get("address")))
	switch {
	case err == nil:
		return http.StatusOK, ""
	case errors.Is(err, errCalendarLabel), errors.Is(err, errCalendarControl), errors.Is(err, errCalendarAddress):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, errCalendarMissing):
		return http.StatusNotFound, err.Error()
	case errors.Is(err, errCalendarLimit):
		return http.StatusConflict, err.Error()
	default:
		return http.StatusInternalServerError, "Could not save calendar connections."
	}
}
