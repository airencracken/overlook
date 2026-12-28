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

var hubTemplate = template.Must(template.ParseFS(assets, "hub.html"))

const hubCSRFPurpose = "overlook-hub-connection-"

// hubConnection finds the viewer's key for app. A failure comes back as a
// status and a message for the widget.
func (s *Service) hubConnection(ctx context.Context, v viewer, app hubApp) (*hubClient, hubConnection, int, string) {
	account := s.authenticatedAccountKey(v)
	client := s.apps().hubs.client(app.id)
	if client == nil || account == "" {
		return nil, hubConnection{}, http.StatusNotFound, app.name + " is not set up for this Overlook."
	}
	conn, err := s.apps().hubs.connections.get(ctx, account, app.id)
	if errors.Is(err, errHubNotConnected) {
		return nil, hubConnection{}, http.StatusNotFound, "Connect " + app.name + " in Settings to show your " + app.shows + "."
	}
	if err != nil {
		slog.Error("hub: load connection", "app", app.id, "error", err)
		return nil, hubConnection{}, http.StatusInternalServerError, "Could not load your " + app.name + " connection."
	}
	return client, conn, http.StatusOK, ""
}

func (s *Service) readFolkweave(ctx context.Context, v viewer, widget Widget) (folkweaveTimeline, int, string) {
	client, conn, status, message := s.hubConnection(ctx, v, folkweaveHub)
	if message != "" {
		return folkweaveTimeline{}, status, message
	}
	timeline, err := client.timeline(upToDate(ctx, widget), conn.key, widget.Limit)
	if err != nil {
		status, message := hubFailure(folkweaveHub, err)
		return folkweaveTimeline{}, status, message
	}
	timeline = timeline.forWidget(widget.ID)
	for i := range timeline.Posts {
		timeline.Posts[i].Mine = conn.username != "" && strings.EqualFold(timeline.Posts[i].Username, conn.username)
	}
	return timeline, http.StatusOK, ""
}

func (s *Service) readSongstead(ctx context.Context, v viewer, widget Widget) (songsteadQueue, int, string) {
	client, conn, status, message := s.hubConnection(ctx, v, songsteadHub)
	if message != "" {
		return songsteadQueue{}, status, message
	}
	queue, err := client.queue(upToDate(ctx, widget), conn.key, widget.Limit)
	if err != nil {
		status, message := hubFailure(songsteadHub, err)
		return songsteadQueue{}, status, message
	}
	return queue, http.StatusOK, ""
}

func (s *Service) readWitmoot(ctx context.Context, v viewer, widget Widget) (witmootUnread, int, string) {
	client, conn, status, message := s.hubConnection(ctx, v, witmootHub)
	if message != "" {
		return witmootUnread{}, status, message
	}
	unread, err := client.unread(upToDate(ctx, widget), conn.key)
	if err != nil {
		status, message := hubFailure(witmootHub, err)
		return witmootUnread{}, status, message
	}
	return unread.limited(widget.Limit), http.StatusOK, ""
}

// folkweavePhoto serves the thumbnail of one post in the viewer's own widget.
// The widget is looked up in the viewer's dashboard and read with the
// viewer's key, so another account asking for the same address gets only its
// own group's photos.
func (s *Service) folkweavePhoto(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	raw := r.PathValue("n")
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n >= folkweaveMaxPosts || strconv.Itoa(n) != raw {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "Photo not found."})
		return
	}
	widget, status, message := personalWidget(s.viewDashboard(v), r.PathValue("id"), folkweaveHub.id)
	if message != "" {
		sendJSON(w, status, map[string]string{"error": message})
		return
	}
	client, conn, status, message := s.hubConnection(r.Context(), v, folkweaveHub)
	if message != "" {
		sendJSON(w, status, map[string]string{"error": message})
		return
	}
	timeline, err := client.timeline(r.Context(), conn.key, widget.Limit)
	if err == nil && (n >= len(timeline.Posts) || timeline.Posts[n].Photo == nil) {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "Photo not found."})
		return
	}
	var tile imvaultTile
	if err == nil {
		tile, err = client.photo(r.Context(), conn.key, timeline.Posts[n].Photo.id)
	}
	if err != nil {
		status, message := hubFailure(folkweaveHub, err)
		sendJSON(w, status, map[string]string{"error": message})
		return
	}
	w.Header().Set("Content-Type", tile.contentType)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Length", strconv.Itoa(len(tile.body)))
	_, _ = w.Write(tile.body)
}

// personalWidget finds a ready widget of kind on one of the viewer's own
// pages. The shared page never reads one account's data.
func personalWidget(d Dashboard, id, kind string) (Widget, int, string) {
	page, widget, found := viewWidget(d, id, kind)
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

// hubIDs lists, space-separated, the hub apps the viewer may connect: the
// configured ones, for a signed-in account.
func (s *Service) hubIDs(v viewer) string {
	if s.authenticatedAccountKey(v) == "" {
		return ""
	}
	return strings.Join(s.apps().hubs.ids(), " ")
}

// hubSettings connects and disconnects one hub app for the signed-in account.
func (s *Service) hubSettings(app hubApp) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v := currentViewer(r)
		account := s.authenticatedAccountKey(v)
		client := s.apps().hubs.client(app.id)
		if client == nil || account == "" {
			http.NotFound(w, r)
			return
		}
		session, ok := s.settingsSession(r)
		if !ok {
			http.Error(w, "Sign in to manage your "+app.name+" connection.", http.StatusUnauthorized)
			return
		}
		csrf := token.SessionCSRF(session, hubCSRFPurpose+app.id)
		status, message := http.StatusOK, ""
		if r.Method == http.MethodPost {
			if !parseAccountForm(w, r) {
				return
			}
			if len(r.PostForm["csrf"]) != 1 || !token.Equal(csrf, r.PostForm.Get("csrf")) {
				http.Error(w, "Reopen "+app.name+" settings and try again.", http.StatusForbidden)
				return
			}
			status, message = s.editHubConnection(r, client, account)
			if status == http.StatusOK {
				http.Redirect(w, r, "/settings/"+app.id, http.StatusSeeOther)
				return
			}
		}
		conn, err := s.apps().hubs.connections.get(r.Context(), account, app.id)
		connected := err == nil
		if err != nil && !errors.Is(err, errHubNotConnected) {
			slog.Error("hub: load connection", "app", app.id, "error", err)
			http.Error(w, "Could not load your "+app.name+" connection.", http.StatusInternalServerError)
			return
		}
		d := v.Store.current()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_ = hubTemplate.Execute(w, struct {
			Theme, CSRF, Message, Username, KeysURL, App, Name, Shows, Scheme string
			Connected                                                         bool
			Palette                                                           template.HTMLAttr
		}{d.Theme, csrf, message, conn.username, client.base.JoinPath(app.keysPath...).String(), app.id, app.name, app.shows,
			app.scheme, connected, ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage))})
	}
}

func (s *Service) editHubConnection(r *http.Request, client *hubClient, account string) (int, string) {
	app := client.app
	switch r.PathValue("action") {
	case "disconnect":
		if err := s.apps().hubs.connections.remove(r.Context(), account, app.id); err != nil {
			slog.Error("hub: disconnect", "app", app.id, "error", err)
			return http.StatusInternalServerError, "Could not disconnect " + app.name + "."
		}
		return http.StatusOK, ""
	case "connect":
	default:
		return http.StatusNotFound, app.name + " action not found."
	}
	if len(r.PostForm["key"]) != 1 {
		return http.StatusBadRequest, "Paste one " + app.name + " API key."
	}
	key := strings.TrimSpace(r.PostForm.Get("key"))
	username, problem := client.verify(r.Context(), key)
	if problem != "" {
		return http.StatusUnprocessableEntity, problem
	}
	if err := s.apps().hubs.connections.save(r.Context(), account, app.id, hubConnection{key: key, username: username}); err != nil {
		slog.Error("hub: save connection", "app", app.id, "error", err)
		return http.StatusInternalServerError, "Could not save the " + app.name + " connection."
	}
	return http.StatusOK, ""
}

func validateHubWidget(w Widget) error {
	switch w.Kind {
	case folkweaveHub.id:
		if w.Limit < 1 || w.Limit > folkweaveMaxPosts {
			return fmt.Errorf("show between 1 and %d posts", folkweaveMaxPosts)
		}
	case songsteadHub.id:
		if w.Limit < 1 || w.Limit > songsteadMaxItems {
			return fmt.Errorf("show between 1 and %d songs", songsteadMaxItems)
		}
	case witmootHub.id:
		if w.Limit < 1 || w.Limit > witmootPageSize {
			return fmt.Errorf("show between 1 and %d conversations", witmootPageSize)
		}
	}
	return nil
}
