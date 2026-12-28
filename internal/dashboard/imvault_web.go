// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
)

var imvaultTemplate = template.Must(template.ParseFS(assets, "imvault.html"))

const imvaultCSRFPurpose = "overlook-imvault-connection"

// imvaultConnection finds the viewer's key. A failure comes back as a status
// and a message for the widget.
func (s *Service) imvaultConnection(ctx context.Context, v viewer) (imvaultConnection, int, string) {
	account := s.authenticatedAccountKey(v)
	if s.apps().imvault == nil || account == "" {
		return imvaultConnection{}, http.StatusNotFound, "Imvault is not set up for this Overlook."
	}
	conn, err := s.apps().imvault.connections.get(ctx, account)
	if errors.Is(err, errImvaultNotConnected) {
		return imvaultConnection{}, http.StatusNotFound, "Connect Imvault in Settings to show your photos."
	}
	if err != nil {
		slog.Error("imvault: load connection", "error", err)
		return imvaultConnection{}, http.StatusInternalServerError, "Could not load your Imvault connection."
	}
	return conn, http.StatusOK, ""
}

func imvaultFailure(err error) (int, string) {
	switch {
	case errors.Is(err, errImvaultRejected):
		return http.StatusServiceUnavailable, "Imvault no longer accepts your key. Connect a new read-only key in Settings."
	case errors.Is(err, errImvaultScope):
		return http.StatusServiceUnavailable, "Your Imvault key can no longer view your photos. Connect a new read-only key in Settings."
	case errors.Is(err, errImvaultMissing):
		return http.StatusNotFound, "Imvault has no album of yours at that address. Check the album in this widget."
	case errors.Is(err, errImvaultReply):
		return http.StatusBadGateway, "Imvault sent a reply Overlook could not use."
	default:
		return http.StatusBadGateway, "Could not reach Imvault. Try refreshing."
	}
}

func (s *Service) readImvault(ctx context.Context, v viewer, widget Widget) (imvaultCover, int, string) {
	conn, status, message := s.imvaultConnection(ctx, v)
	if message != "" {
		return imvaultCover{}, status, message
	}
	cover, err := s.apps().imvault.cover(ctx, conn, widget.Mode, widget.Album)
	if err != nil {
		status, message := imvaultFailure(err)
		return imvaultCover{}, status, message
	}
	return cover.forWidget(widget.ID), http.StatusOK, ""
}

// imvaultTile serves one thumbnail of the viewer's own widget. The widget is
// looked up in the viewer's dashboard and read with the viewer's key, so
// another account asking for the same address gets only its own photos.
func (s *Service) imvaultTile(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	raw := r.PathValue("n")
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n >= ui.CollageMaxTiles || strconv.Itoa(n) != raw {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "Photo not found."})
		return
	}
	widget, status, message := imvaultTileWidget(s.viewDashboard(v), r.PathValue("id"))
	if message != "" {
		sendJSON(w, status, map[string]string{"error": message})
		return
	}
	conn, status, message := s.imvaultConnection(r.Context(), v)
	if message != "" {
		sendJSON(w, status, map[string]string{"error": message})
		return
	}
	cover, err := s.apps().imvault.cover(r.Context(), conn, widget.Mode, widget.Album)
	if err == nil && n >= len(cover.thumbs) {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "Photo not found."})
		return
	}
	var tile imvaultTile
	if err == nil {
		tile, err = s.apps().imvault.tile(r.Context(), conn, cover.thumbs[n])
	}
	if err != nil {
		status, message := imvaultFailure(err)
		sendJSON(w, status, map[string]string{"error": message})
		return
	}
	writeImvaultTile(w, tile)
}

func writeImvaultTile(w http.ResponseWriter, tile imvaultTile) {
	w.Header().Set("Content-Type", tile.contentType)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Length", strconv.Itoa(len(tile.body)))
	_, _ = w.Write(tile.body)
}

// imvaultTileWidget finds a ready Imvault widget on one of the viewer's own
// pages. The shared page never reads one account's photos.
func imvaultTileWidget(d Dashboard, id string) (Widget, int, string) {
	page, widget, found := viewWidget(d, id, "imvault")
	switch {
	case !found:
		return Widget{}, http.StatusNotFound, "Photo not found."
	case page.shared:
		return Widget{}, http.StatusForbidden, "This widget stays on personal pages."
	case widget.NeedsSetup:
		return Widget{}, http.StatusUnprocessableEntity, "Open this widget in the dashboard to set it up."
	}
	return widget, http.StatusOK, ""
}

// settingsSession is the secret settings forms derive their CSRF proof from:
// the account session, or the owner password when there are no accounts.
func (s *Service) settingsSession(r *http.Request) (string, bool) {
	if s.accounts == nil {
		return string(s.password[:]), true
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return "", false
	}
	return cookie.Value, true
}

func (s *Service) imvaultSettings(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	account := s.authenticatedAccountKey(v)
	if s.apps().imvault == nil || account == "" {
		http.NotFound(w, r)
		return
	}
	session, ok := s.settingsSession(r)
	if !ok {
		http.Error(w, "Sign in to manage your Imvault connection.", http.StatusUnauthorized)
		return
	}
	csrf := token.SessionCSRF(session, imvaultCSRFPurpose)
	status, message := http.StatusOK, ""
	if r.Method == http.MethodPost {
		if !parseAccountForm(w, r) {
			return
		}
		if len(r.PostForm["csrf"]) != 1 || !token.Equal(csrf, r.PostForm.Get("csrf")) {
			http.Error(w, "Reopen Imvault settings and try again.", http.StatusForbidden)
			return
		}
		status, message = s.editImvaultConnection(r, account)
		if status == http.StatusOK {
			http.Redirect(w, r, "/settings/imvault", http.StatusSeeOther)
			return
		}
	}
	conn, err := s.apps().imvault.connections.get(r.Context(), account)
	if err != nil && !errors.Is(err, errImvaultNotConnected) {
		slog.Error("imvault: load connection", "error", err)
		http.Error(w, "Could not load your Imvault connection.", http.StatusInternalServerError)
		return
	}
	d := v.Store.current()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = imvaultTemplate.Execute(w, struct {
		Theme, CSRF, Message, Username, KeysURL string
		Palette                                 template.HTMLAttr
	}{d.Theme, csrf, message, conn.username, s.apps().imvault.base.JoinPath("settings", "api-keys").String(),
		ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage))})
}

func (s *Service) editImvaultConnection(r *http.Request, account string) (int, string) {
	switch r.PathValue("action") {
	case "disconnect":
		if err := s.apps().imvault.connections.remove(r.Context(), account); err != nil {
			slog.Error("imvault: disconnect", "error", err)
			return http.StatusInternalServerError, "Could not disconnect Imvault."
		}
		return http.StatusOK, ""
	case "connect":
	default:
		return http.StatusNotFound, "Imvault action not found."
	}
	if len(r.PostForm["key"]) != 1 {
		return http.StatusBadRequest, "Paste one Imvault API key."
	}
	key := strings.TrimSpace(r.PostForm.Get("key"))
	username, problem := s.apps().imvault.verify(r.Context(), key)
	if problem != "" {
		return http.StatusUnprocessableEntity, problem
	}
	if err := s.apps().imvault.connections.save(r.Context(), account, imvaultConnection{key: key, username: username}); err != nil {
		slog.Error("imvault: save connection", "error", err)
		return http.StatusInternalServerError, "Could not save the Imvault connection."
	}
	return http.StatusOK, ""
}

func validateImvaultWidget(w Widget) error {
	switch {
	case w.Mode == imvaultOnThisDay && w.Album == "":
		return nil
	case w.Mode == imvaultAlbum && validImvaultAlbum(w.Album):
		return nil
	case w.Mode == imvaultAlbum:
		return errors.New("enter the album's address name from Imvault, such as summer-2026")
	default:
		return errors.New("choose On this day or an album")
	}
}

// imvaultLines describes a cover for curl, SSH, and the command line: titles,
// counts, and dates, never images.
func imvaultLines(cover imvaultCover) string {
	var b strings.Builder
	if cover.Mode == imvaultAlbum {
		fmt.Fprintf(&b, "%s\n%s\n", terminalText(cover.Title, false), photoCount(cover.Count))
	} else {
		fmt.Fprintf(&b, "On this day, %s\n", cover.Date)
		switch {
		case cover.Off:
			b.WriteString("On this day is turned off in Imvault.\n")
		case cover.Count == 0:
			b.WriteString("No photos from this day in earlier years.\n")
		default:
			years := make([]string, len(cover.YearsAgo))
			for i, n := range cover.YearsAgo {
				years[i] = strconv.Itoa(n)
			}
			unit := "years"
			if len(years) == 1 && years[0] == "1" {
				unit = "year"
			}
			fmt.Fprintf(&b, "%s from %s %s ago\n", photoCount(cover.Count), strings.Join(years, ", "), unit)
		}
	}
	b.WriteString(terminalText(cover.URL, false))
	return b.String()
}

func photoCount(n int) string {
	if n == 1 {
		return "1 photo"
	}
	return strconv.Itoa(n) + " photos"
}
