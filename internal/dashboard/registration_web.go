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
	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/password"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
)

const joinCookie = "overlook_join"

var joinTemplate = template.Must(template.ParseFS(assets, "join.html"))
var inviteTemplate = template.Must(template.ParseFS(assets, "invitations.html"))

// joinLink returns the sign-in page's link to registration, if any.
func (a *Accounts) joinLink(ctx context.Context) (label, path string) {
	if a.registration != nil {
		mode, _ := a.registration.mode(ctx)
		switch mode {
		case joinInvite:
			return "Join with an invitation", "/join"
		case joinOpen:
			return "Create an account", "/join"
		case joinRequests:
			return "Ask to join", askPrefix
		}
	}
	return "", ""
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
		code := r.URL.Query().Get("code")
		// Without an invitation, people ask to join instead.
		if mode == joinRequests && code == "" {
			http.Redirect(w, r, askPrefix, http.StatusSeeOther)
			return
		}
		a.renderJoin(w, r, http.StatusOK, mode, code, "", "")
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
	if ok, retry := reg.attempts.Allow(a.clientKey(r)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry/time.Second)+1))
		a.renderJoin(w, r, http.StatusTooManyRequests, mode, code, user, "Too many registration attempts. Try again later.")
		return
	}
	if (mode == joinInvite || mode == joinRequests) && code == "" {
		a.renderJoin(w, r, http.StatusUnprocessableEntity, mode, "", user, errInvite.Error())
		return
	}
	err = a.joinAccount(r.Context(), user, r.PostForm.Get("password"), code)
	var rule password.RuleError
	switch {
	case err == nil:
		a.setAuthCookie(w, r, joinCookie, "/join", "", -1)
		http.Redirect(w, r, "/login?joined=1", http.StatusSeeOther)
	case errors.Is(err, errJoinClosed):
		http.NotFound(w, r)
	case errors.Is(err, errInvite), errors.Is(err, errJoinName), errors.Is(err, errJoinLimit), errors.As(err, &rule):
		a.renderJoin(w, r, http.StatusUnprocessableEntity, mode, code, user, err.Error())
	default:
		slog.Error("create Overlook account", "error", err)
		http.Error(w, "Could not create your account.", http.StatusInternalServerError)
	}
}

func (a *Accounts) renderJoin(w http.ResponseWriter, r *http.Request, status int, mode, code, name, message string) {
	csrf, _ := token.New()
	a.setAuthCookie(w, r, joinCookie, "/join", csrf, int(loginTTL/time.Second))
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
	}{csrf, code, name, message, mode == joinInvite || mode == joinRequests})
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
	var b invitation.Browse
	if r.Method == http.MethodGet {
		b, err = invitation.ParseBrowse(r.URL.RawQuery)
		if err != nil {
			http.Error(w, "Invalid invitation page.", http.StatusBadRequest)
			return
		}
	}
	entries, err := reg.invites(r.Context(), time.Now(), b)
	if err != nil {
		http.Error(w, "Could not load invitations.", http.StatusServiceUnavailable)
		return
	}
	older := ""
	if len(entries) > invitation.PageSize {
		older = b.Older(entries[invitation.PageSize].ID)
		entries = entries[:invitation.PageSize]
	}
	queue, err := reg.joinQueue(r.Context(), mode, csrf)
	if err != nil {
		slog.Error("load requests to join", "error", err)
		http.Error(w, "Could not load requests to join.", http.StatusServiceUnavailable)
		return
	}
	d := v.Store.current()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = inviteTemplate.Execute(w, struct {
		Theme, CSRF, Mode, Label, Days, Link, Message string
		Palette                                       template.HTMLAttr
		Entries                                       []signupInvite
		InviteBrowse                                  invitation.Browse
		OlderInvites                                  string
		MaxDays                                       int
		Join                                          joinAdmin
	}{d.Theme, csrf, mode, label, days, link, message, ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage)), entries, b, older, invitation.MaxLifetimeDays, queue})
}

// joinAdmin is the requests to join part of the admin's page.
type joinAdmin struct {
	// Show is true while requests are on or some still wait.
	Show                 bool
	Badge, Queue, Limits template.HTML
	Records              []joinRecord
}

// joinRecord is one member's entry in the list of members who joined by
// request.
type joinRecord struct {
	Username string
	Record   template.HTML
}

// joinQueue builds the admin's queue, limits form and the record of members
// who joined by request. It deletes expired requests first, as Overlook has
// no periodic maintenance.
func (reg *registration) joinQueue(ctx context.Context, mode, csrf string) (joinAdmin, error) {
	if _, err := reg.requests.Expire(ctx); err != nil {
		return joinAdmin{}, err
	}
	list, err := reg.requests.List(ctx)
	if err != nil {
		return joinAdmin{}, err
	}
	limits, err := reg.requests.Limits(ctx)
	if err != nil {
		return joinAdmin{}, err
	}
	paused, err := reg.requests.Paused(ctx)
	if err != nil {
		return joinAdmin{}, err
	}
	records, err := joinStore{a: reg.accounts}.joinedByRequest(ctx)
	if err != nil {
		return joinAdmin{}, err
	}
	admin := joinAdmin{Show: mode == joinRequests || len(list) > 0, Badge: join.Badge(len(list))}
	admin.Queue = join.Queue{Requests: list, Action: "/settings/invitations/requests", CSRFField: "csrf", CSRF: csrf,
		Now: time.Now(), Paused: paused && mode == joinRequests}.HTML()
	if mode == joinRequests {
		admin.Limits = join.LimitsForm{Action: "/settings/invitations/limits", CSRFField: "csrf", CSRF: csrf, Limits: limits}.HTML()
	}
	for _, record := range records {
		admin.Records = append(admin.Records, joinRecord{Username: record.Request.Username, Record: record.HTML()})
	}
	return admin, nil
}

func (reg *registration) editInviteSettings(r *http.Request, label, days string) (link, message string, status int) {
	switch r.PathValue("action") {
	case "mode":
		mode := r.PostForm.Get("mode")
		if mode != joinInvite && mode != joinOpen && mode != joinRequests && mode != joinClosed {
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
	case "requests":
		return reg.decideJoin(r)
	case "limits":
		limits, err := join.ParseLimitsForm(r.PostForm)
		if err != nil {
			return "", join.ErrLimits.Error(), http.StatusUnprocessableEntity
		}
		if err := reg.setJoinLimits(r.Context(), limits); err != nil {
			return "", "Could not save the limits.", http.StatusInternalServerError
		}
	default:
		return "", "Unknown invitation action.", http.StatusNotFound
	}
	return "", "", http.StatusSeeOther
}

// decideJoin approves or declines a request to join from the admin's queue.
// The caller has checked the admin and CSRF.
func (reg *registration) decideJoin(r *http.Request) (link, message string, status int) {
	decision, err := join.ParseDecision(r.PostForm)
	if err != nil {
		return "", "Choose Approve or Decline for a request.", http.StatusBadRequest
	}
	err = reg.requests.Decide(r.Context(), decision, operatorApprover)
	switch {
	case err == nil:
		return "", "", http.StatusSeeOther
	case errors.Is(err, join.ErrNotFound):
		return "", "That request is no longer waiting.", http.StatusConflict
	case errors.Is(err, errJoinLimit), errors.Is(err, errJoinConflict):
		return "", err.Error(), http.StatusConflict
	}
	slog.Error("decide a request to join", "error", err)
	return "", "Could not answer the request.", http.StatusInternalServerError
}
