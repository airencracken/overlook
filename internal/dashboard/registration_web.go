// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/airencracken/comfylib/invitation"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
)

const joinCookie = "overlook_join"

var joinTemplate = template.Must(template.ParseFS(assets, "join.html"))
var inviteTemplate = template.Must(template.ParseFS(assets, "invitations.html"))

func (a *Accounts) joinLabel(ctx context.Context) string {
	if a.registration != nil {
		mode, _ := a.registration.mode(ctx)
		switch mode {
		case joinInvite:
			return "Join with an invitation"
		case joinOpen:
			return "Create an account"
		}
	}
	return ""
}

func (a *Accounts) join(w http.ResponseWriter, r *http.Request) {
	// Keep invitation codes out of referers and retain the Origin on form posts.
	w.Header().Set("Referrer-Policy", "strict-origin")
	if _, ok := a.lookup(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	reg := a.registration
	mode, err := reg.mode(r.Context())
	if err != nil {
		http.Error(w, "Could not load registration.", http.StatusServiceUnavailable)
		return
	}
	if mode == joinClosed {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet {
		renderJoin(w, r, http.StatusOK, mode, r.URL.Query().Get("code"), "", "")
		return
	}
	if !parseAccountForm(w, r) {
		return
	}
	csrf, err := r.Cookie(joinCookie)
	if err != nil || !tokenShape(csrf.Value) || len(r.PostForm["csrf"]) != 1 || !token.Equal(csrf.Value, r.PostForm.Get("csrf")) {
		http.Error(w, "Reopen the registration form and try again.", http.StatusForbidden)
		return
	}
	code, user := strings.TrimSpace(r.PostForm.Get("code")), strings.TrimSpace(r.PostForm.Get("user"))
	if ok, retry := reg.attempts.Allow(accountClientHost(r)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry/time.Second)+1))
		renderJoin(w, r, http.StatusTooManyRequests, mode, code, user, "Too many registration attempts. Try again later.")
		return
	}
	if mode == joinInvite && code == "" {
		renderJoin(w, r, http.StatusUnprocessableEntity, mode, "", user, errInvite.Error())
		return
	}
	err = a.joinAccount(r.Context(), user, r.PostForm.Get("password"), code)
	switch err {
	case nil:
		setAuthCookie(w, r, joinCookie, "/join", "", -1)
		http.Redirect(w, r, "/login?joined=1", http.StatusSeeOther)
	case errJoinClosed:
		http.NotFound(w, r)
	case errInvite, errJoinName, errJoinSecret, errJoinLimit:
		renderJoin(w, r, http.StatusUnprocessableEntity, mode, code, user, err.Error())
	default:
		slog.Error("create Overlook account", "error", err)
		http.Error(w, "Could not create your account.", http.StatusInternalServerError)
	}
}

func renderJoin(w http.ResponseWriter, r *http.Request, status int, mode, code, name, message string) {
	csrf, _ := token.New()
	setAuthCookie(w, r, joinCookie, "/join", csrf, int(loginTTL/time.Second))
	if !tokenShape(code) {
		code = ""
	}
	if !ValidUsername(name) {
		name = ""
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = joinTemplate.Execute(w, struct {
		CSRF, Code, Name, Message string
		RequireInvite             bool
	}{csrf, code, name, message, mode == joinInvite})
}

func (s *Service) invitationSettings(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	reg := s.accounts.registration
	if reg.adminKey == "" || v.accountKey() != reg.adminKey {
		http.Error(w, "Only the Overlook owner can manage invitations.", http.StatusForbidden)
		return
	}
	w.Header().Set("Referrer-Policy", "strict-origin")
	cookie, _ := r.Cookie(sessionCookie)
	csrf := token.SessionCSRF(cookie.Value, "overlook-invitations")
	label, days := "", strconv.Itoa(invitation.DefaultLifetimeDays)
	var message, link string
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseAccountForm(w, r) {
			return
		}
		if len(r.PostForm["csrf"]) != 1 || !token.Equal(csrf, r.PostForm.Get("csrf")) {
			http.Error(w, "Reopen invitation settings and try again.", http.StatusForbidden)
			return
		}
		label, days = strings.TrimSpace(r.PostForm.Get("label")), strings.TrimSpace(r.PostForm.Get("expires_days"))
		link, message, status = reg.editInviteSettings(r, label, days)
		if status == http.StatusSeeOther {
			http.Redirect(w, r, "/settings/invitations", status)
			return
		}
		if status == http.StatusOK {
			label, days = "", strconv.Itoa(invitation.DefaultLifetimeDays)
		}
	}
	mode, err := reg.mode(r.Context())
	if err != nil {
		http.Error(w, "Could not load registration settings.", http.StatusServiceUnavailable)
		return
	}
	entries, err := reg.invites(r.Context(), time.Now())
	if err != nil {
		http.Error(w, "Could not load invitations.", http.StatusServiceUnavailable)
		return
	}
	d := v.Store.Snapshot()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = inviteTemplate.Execute(w, struct {
		Theme, CSRF, Mode, Label, Days, Link, Message string
		Palette                                       template.HTMLAttr
		Entries                                       []signupInvite
		MaxDays                                       int
	}{d.Theme, csrf, mode, label, days, link, message, ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage)), entries, invitation.MaxLifetimeDays})
}

func (reg *registration) editInviteSettings(r *http.Request, label, days string) (link, message string, status int) {
	switch r.PathValue("action") {
	case "mode":
		mode := r.PostForm.Get("mode")
		if mode != joinInvite && mode != joinOpen && mode != joinClosed {
			return "", "Choose a registration setting.", http.StatusUnprocessableEntity
		}
		if err := reg.setMode(r.Context(), mode); err != nil {
			return "", "Could not save registration settings.", http.StatusInternalServerError
		}
	case "create":
		if controlText(label, false) {
			return "", "Remove line breaks, tabs, and other control characters from the label.", http.StatusUnprocessableEntity
		}
		if !textOK(label, 64, true, false) {
			return "", "Enter a label up to 64 characters.", http.StatusUnprocessableEntity
		}
		if !r.PostForm.Has("expires_days") {
			days = strconv.Itoa(invitation.DefaultLifetimeDays)
		}
		lifetime, err := invitation.ParseLifetimeDays(days, 0, invitation.MaxLifetimeDays)
		if err != nil {
			return "", fmt.Sprintf("Enter an expiry from 0 to %d days.", invitation.MaxLifetimeDays), http.StatusUnprocessableEntity
		}
		code, err := reg.invite(r.Context(), label, invitation.ExpiresAt(time.Now(), lifetime))
		if errors.Is(err, errJoinClosed) {
			return "", errJoinClosed.Error(), http.StatusConflict
		}
		if err != nil {
			return "", "Could not create the invitation.", http.StatusInternalServerError
		}
		return reg.baseURL + "/join?code=" + code, "", http.StatusOK
	case "revoke":
		id, err := strconv.ParseInt(r.PostForm.Get("id"), 10, 64)
		if err != nil || id < 1 {
			return "", "Invalid invitation.", http.StatusBadRequest
		}
		err = reg.revoke(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "Invitation not found.", http.StatusNotFound
		}
		if err != nil {
			return "", "Could not revoke the invitation.", http.StatusInternalServerError
		}
	default:
		return "", "Unknown invitation action.", http.StatusNotFound
	}
	return "", "", http.StatusSeeOther
}
