// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"time"
)

const sharedBackupKind = "overlook-shared-page"

// sharedPageState is the browser's view of the shared page. Widget versions
// travel with every edit so the server can detect a change made meanwhile.
type sharedPageState struct {
	Enabled  bool                         `json:"enabled"`
	Name     string                       `json:"name"`
	Admin    bool                         `json:"admin"`
	Revision uint64                       `json:"revision"`
	Layout   uint64                       `json:"layout"`
	Page     *Page                        `json:"page,omitempty"`
	Widgets  map[string]sharedWidgetState `json:"widgets,omitempty"`
}

type sharedWidgetState struct {
	Version   uint64    `json:"version"`
	ChangedBy string    `json:"changedBy"`
	ChangedAt time.Time `json:"changedAt"`
}

type sharedBackup struct {
	Kind   string `json:"kind"`
	Schema int    `json:"schema"`
	Page   Page   `json:"page"`
}

func (s *Service) registerSharedPage(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/shared-page", s.sharedState)
	mux.HandleFunc("POST /api/shared-page/widgets", s.sharedAddWidget)
	mux.HandleFunc("PUT /api/shared-page/widgets/{id}", s.sharedUpdateWidget)
	mux.HandleFunc("DELETE /api/shared-page/widgets/{id}", s.sharedRemoveWidget)
	mux.HandleFunc("PUT /api/shared-page/layout", s.sharedUpdateLayout)
	mux.HandleFunc("PUT /api/shared-page/settings", s.sharedSettings)
	mux.HandleFunc("GET /api/shared-page/export", s.sharedExport)
	mux.HandleFunc("PUT /api/shared-page/restore", s.sharedRestore)
	mux.HandleFunc("GET /api/shared-page/template", s.sharedTemplate)
}

// sharedMember reports whether the request comes from a named account. The
// shared page exists only when Overlook has named accounts.
func (s *Service) sharedMember(v viewer) bool {
	return s.shared != nil && s.accounts != nil && v.accountKey() != ""
}

func (s *Service) sharedAdmin(v viewer) bool {
	return s.sharedMember(v) && s.accounts.adminKey() != "" && v.accountKey() == s.accounts.adminKey()
}

// changedBy names the account that made a change. A removed account keeps
// its edits but no longer has a name to show.
func (s *Service) changedBy(key string) string {
	if key != "" && s.accounts != nil {
		if name := s.accounts.nameForKey(key); name != "" {
			return name
		}
	}
	return "a former member"
}

// sharedPageFor returns the shared page prepared for reading by a viewer,
// with each widget's last change attached for display.
func (s *Service) sharedPageFor(v viewer) (Page, bool) {
	if !s.sharedMember(v) {
		return Page{}, false
	}
	d := s.shared.current()
	if !d.Enabled {
		return Page{}, false
	}
	page := d.Page
	page.shared = true
	// The widgets belong to the shared view, so mark changes on a copy.
	page.Widgets = slices.Clone(page.Widgets)
	for i := range page.Widgets {
		change := d.Changes[page.Widgets[i].ID]
		page.Widgets[i].changed = &widgetChange{By: s.changedBy(change.By), At: change.At}
	}
	return page, true
}

// viewDashboard is the viewer's own dashboard with the shared page added
// last for reading. It is never saved: personal saves use the stored copy.
func (s *Service) viewDashboard(v viewer) Dashboard {
	d := v.Store.current()
	if page, ok := s.sharedPageFor(v); ok {
		// Clip so the append copies instead of writing into the shared view.
		d.Pages = append(slices.Clip(d.Pages), page)
	}
	return d
}

func (s *Service) sharedStateFor(v viewer, d sharedDocument) sharedPageState {
	state := sharedPageState{Enabled: d.Enabled, Name: d.Page.Name, Admin: s.sharedAdmin(v), Revision: d.Revision, Layout: d.Layout}
	if !d.Enabled {
		return state
	}
	page := d.Page
	state.Page = &page
	state.Widgets = make(map[string]sharedWidgetState, len(d.Changes))
	for id, change := range d.Changes {
		state.Widgets[id] = sharedWidgetState{Version: change.Version, ChangedBy: s.changedBy(change.By), ChangedAt: change.At}
	}
	return state
}

func (s *Service) sharedState(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	if !s.sharedMember(v) {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "The shared page is not available."})
		return
	}
	sendJSON(w, http.StatusOK, s.sharedStateFor(v, s.shared.Snapshot()))
}

// readSharedRequest applies the same intent and origin checks as dashboard
// saves, then decodes one JSON value with unknown fields rejected.
func (s *Service) readSharedRequest(w http.ResponseWriter, r *http.Request, target any) bool {
	if !s.sharedMember(currentViewer(r)) {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "The shared page is not available."})
		return false
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		sendJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Send shared page JSON"})
		return false
	}
	if r.Header.Get("X-Dashboard-Request") != "1" || !sameOrigin(r) {
		sendJSON(w, http.StatusForbidden, map[string]string{"error": "Cross-site update blocked"})
		return false
	}
	content, err := io.ReadAll(io.LimitReader(r.Body, maxStateBytes+1))
	if len(content) > maxStateBytes {
		sendJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": errTooLarge.Error()})
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err != nil || decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid shared page JSON"})
		return false
	}
	return true
}

func (s *Service) sharedResult(w http.ResponseWriter, r *http.Request, d sharedDocument, err error) {
	switch {
	case err == nil:
		sendJSON(w, http.StatusOK, s.sharedStateFor(currentViewer(r), d))
	case errors.Is(err, errSharedWidget), errors.Is(err, errSharedLayout), errors.Is(err, errSharedMissing), errors.Is(err, errSharedRepeat):
		sendJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, errSharedOff):
		sendJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, errTooLarge):
		sendJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
	case errors.Is(err, errSharedFull):
		sendJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
	default:
		var invalid sharedInvalid
		if errors.As(err, &invalid) {
			sendJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		slog.Error("write shared page", "error", err)
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "The shared page could not be saved"})
	}
}

// sharedInvalid marks a rejected value so it reaches the person as a 400.
type sharedInvalid struct{ error }

func checkSharedWidget(widget Widget) error {
	if controlText(widget.Title, false) {
		return sharedInvalid{errors.New(controlMessage("the widget title", false))}
	}
	if !idPattern.MatchString(widget.ID) || !textOK(widget.Title, 60, false, false) {
		return sharedInvalid{errors.New("invalid or repeated widget")}
	}
	if err := validateSharedWidget(widget); err != nil {
		return sharedInvalid{err}
	}
	return nil
}

func (s *Service) sharedAddWidget(w http.ResponseWriter, r *http.Request) {
	var widget Widget
	if !s.readSharedRequest(w, r, &widget) {
		return
	}
	if err := checkSharedWidget(widget); err != nil {
		s.sharedResult(w, r, sharedDocument{}, err)
		return
	}
	d, err := s.shared.AddWidget(r.Context(), currentViewer(r).accountKey(), widget)
	s.sharedResult(w, r, d, err)
}

func (s *Service) sharedUpdateWidget(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version uint64 `json:"version"`
		Widget  Widget `json:"widget"`
	}
	if !s.readSharedRequest(w, r, &body) {
		return
	}
	body.Widget.ID = r.PathValue("id")
	if err := checkSharedWidget(body.Widget); err != nil {
		s.sharedResult(w, r, sharedDocument{}, err)
		return
	}
	d, err := s.shared.UpdateWidget(r.Context(), currentViewer(r).accountKey(), body.Widget.ID, body.Version, body.Widget)
	s.sharedResult(w, r, d, err)
}

func (s *Service) sharedRemoveWidget(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version uint64 `json:"version"`
	}
	if !s.readSharedRequest(w, r, &body) {
		return
	}
	d, err := s.shared.RemoveWidget(r.Context(), r.PathValue("id"), body.Version)
	s.sharedResult(w, r, d, err)
}

func (s *Service) sharedUpdateLayout(w http.ResponseWriter, r *http.Request) {
	var layout sharedLayout
	if !s.readSharedRequest(w, r, &layout) {
		return
	}
	if layout.Columns < 1 || layout.Columns > 4 || (layout.Place != nil && !layout.Place.valid()) ||
		(layout.TimeZone != "" && !validPageTimeZone(layout.TimeZone)) {
		s.sharedResult(w, r, sharedDocument{}, sharedInvalid{errors.New("choose one to four columns and a valid location and time zone")})
		return
	}
	d, err := s.shared.UpdateLayout(r.Context(), layout)
	s.sharedResult(w, r, d, err)
}

func (s *Service) sharedSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool   `json:"enabled"`
		Name    string `json:"name"`
	}
	if !s.readSharedRequest(w, r, &body) {
		return
	}
	if !s.sharedAdmin(currentViewer(r)) {
		sendJSON(w, http.StatusForbidden, map[string]string{"error": "Only the Overlook admin can change the shared page settings."})
		return
	}
	if err := checkText(body.Name, 48, false, false, "the shared page name", "name the shared page with up to 48 characters"); err != nil {
		s.sharedResult(w, r, sharedDocument{}, sharedInvalid{err})
		return
	}
	d, err := s.shared.Configure(r.Context(), body.Enabled, body.Name)
	s.sharedResult(w, r, d, err)
}

func (s *Service) sharedExport(w http.ResponseWriter, r *http.Request) {
	if !s.sharedAdmin(currentViewer(r)) {
		sendJSON(w, http.StatusForbidden, map[string]string{"error": "Only the Overlook admin can back up the shared page."})
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="overlook-shared-page.json"`)
	sendJSON(w, http.StatusOK, sharedBackup{Kind: sharedBackupKind, Schema: sharedSchema, Page: s.shared.Snapshot().Page})
}

func (s *Service) sharedRestore(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Revision uint64       `json:"revision"`
		Backup   sharedBackup `json:"backup"`
	}
	if !s.readSharedRequest(w, r, &body) {
		return
	}
	v := currentViewer(r)
	if !s.sharedAdmin(v) {
		sendJSON(w, http.StatusForbidden, map[string]string{"error": "Only the Overlook admin can restore the shared page."})
		return
	}
	if body.Backup.Kind != sharedBackupKind || body.Backup.Schema != sharedSchema {
		s.sharedResult(w, r, sharedDocument{}, sharedInvalid{errors.New("choose an Overlook shared page backup")})
		return
	}
	page := body.Backup.Page
	page.ID = sharedPageID
	if err := validatePage(page, map[string]bool{}, validateSharedWidget); err != nil {
		s.sharedResult(w, r, sharedDocument{}, sharedInvalid{err})
		return
	}
	d, err := s.shared.Restore(r.Context(), v.accountKey(), body.Revision, page)
	s.sharedResult(w, r, d, err)
}

func (s *Service) sharedTemplate(w http.ResponseWriter, r *http.Request) {
	page, ok := s.sharedPageFor(currentViewer(r))
	if !ok {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "Dashboard page not found."})
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="overlook-page.json"`)
	sendJSON(w, http.StatusOK, sharePageTemplate(page))
}
