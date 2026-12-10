// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
)

var credentialTemplate = template.Must(template.ParseFS(assets, "credentials.html"))

func (s *Service) credentialSettings(w http.ResponseWriter, r *http.Request) {
	if s.terminal == nil {
		http.NotFound(w, r)
		return
	}
	v := currentViewer(r)
	name, session := v.accountKey(), ""
	if s.accounts != nil {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || name == "" {
			http.Error(w, "Sign in to manage terminal access.", http.StatusUnauthorized)
			return
		}
		session = cookie.Value
	} else if s.protected {
		name, session = "owner", string(s.password[:])
	}
	if name == "" {
		http.NotFound(w, r)
		return
	}
	csrf := token.SessionCSRF(session, "overlook-terminal-credentials")
	var secret, message string
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseAccountForm(w, r) {
			return
		}
		if !token.Equal(csrf, r.PostForm.Get("csrf")) {
			http.Error(w, "Reopen terminal settings and try again.", http.StatusForbidden)
			return
		}
		secret, message, status = s.editCredential(r, name)
		if status == http.StatusOK && secret == "" {
			http.Redirect(w, r, "/settings/terminal", http.StatusSeeOther)
			return
		}
	}
	entries, err := s.terminal.list(r.Context(), name)
	if err != nil {
		http.Error(w, "Could not load terminal credentials.", http.StatusInternalServerError)
		return
	}
	d := v.Store.Snapshot()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = credentialTemplate.Execute(w, struct {
		Theme, CSRF, Secret, Message string
		Palette                      template.HTMLAttr
		Entries                      []credential
	}{d.Theme, csrf, secret, message, ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage)), entries})
}

func (s *Service) editCredential(r *http.Request, name string) (secret, message string, status int) {
	action := r.PathValue("action")
	if action == "revoke" {
		id, err := strconv.ParseInt(r.PostForm.Get("id"), 10, 64)
		if err != nil || id < 1 {
			return "", "Invalid credential.", http.StatusBadRequest
		}
		found, err := s.terminal.revoke(r.Context(), name, id)
		if err != nil {
			return "", "Could not revoke the credential.", http.StatusInternalServerError
		}
		if !found {
			return "", "Credential not found.", http.StatusNotFound
		}
		return "", "", http.StatusOK
	}
	label := strings.TrimSpace(r.PostForm.Get("label"))
	if controlText(label, false) {
		return "", "Remove line breaks, tabs, and other control characters from the name.", http.StatusBadRequest
	}
	if !textOK(label, 64, false, false) {
		return "", "Enter a name up to 64 characters.", http.StatusBadRequest
	}
	var value string
	switch action {
	case "token":
		secret, value = token.New()
	case "key":
		fingerprint, err := parsePublicKey(strings.TrimSpace(r.PostForm.Get("key")))
		if err != nil {
			return "", err.Error(), http.StatusBadRequest
		}
		value = fingerprint
	default:
		return "", "Unknown credential type.", http.StatusNotFound
	}
	added, err := s.terminal.enroll(r.Context(), name, action, label, value)
	if err != nil {
		return "", "Could not add the credential.", http.StatusInternalServerError
	}
	if !added {
		return "", "This key is already enrolled or your credential limit is reached.", http.StatusConflict
	}
	return secret, "", http.StatusOK
}
