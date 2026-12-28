// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
)

var appsTemplate = template.Must(template.ParseFS(assets, "apps.html"))

const (
	appsCSRFPurpose = "overlook-apps"
	flowPurpose     = "overlook-connect-flow"
)

// appReads says what Today and the widgets show from each app.
var appReads = map[string]string{
	"tidings": "Unread stories, and stories people send you", "imvault": "Photos from this day in earlier years",
	"witmoot": "Replies and mentions waiting for you", "folkweave": "New posts from your group, and replies to you",
	"songstead": "Songs in your queue, songs sent to you, and comments to you",
}

// appState is one app as the connections page and Today show it.
type appState struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Reads string `json:"reads"`
	// State is "missing" without an address, "ready" to connect,
	// "connected", or "unsafe" when keys could not travel there privately.
	State    string `json:"state"`
	Address  string `json:"-"`
	Username string `json:"-"`
	// Fixed apps come from the server's settings, and FileToken connections
	// from its token file, so neither can be changed here.
	Fixed     bool `json:"-"`
	FileToken bool `json:"-"`
	// Again offers to approve a connection made before the app could be
	// searched or, in some, show what people send its member; Sent marks
	// those. Today and Search link here with the apps that need it.
	Again bool `json:"-"`
	Sent  bool `json:"-"`
	// OwnKey is where a key can be pasted instead.
	OwnKey string `json:"-"`
}

func (s *Service) states(ctx context.Context, account string) ([]appState, error) {
	set := s.apps()
	states := make([]appState, 0, len(connectable))
	for _, id := range connectable {
		state := appState{ID: id, Name: appName(id), Reads: appReads[id], State: "missing", Address: set.address(id),
			Fixed: s.addresses == nil || s.addresses.isFixed(id)}
		if state.Address == "" {
			state.Fixed = false
			states = append(states, state)
			continue
		}
		conn, err := set.connection(ctx, account, id)
		switch {
		case errors.Is(err, errHubNotConnected):
			state.State = "ready"
			if !set.reachable(id) {
				state.State = "unsafe"
			}
		case err != nil:
			return nil, err
		default:
			state.State, state.Username = "connected", conn.username
			state.FileToken = id == "tidings" && set.tidings.tokens[account] == conn.key
		}
		if id != "tidings" && state.State != "unsafe" {
			state.OwnKey = "/settings/" + id
		}
		states = append(states, state)
	}
	return states, nil
}

// reachable reports whether Overlook has a client for the app.
func (a *appSet) reachable(id string) bool {
	switch id {
	case "tidings":
		return a.tidings != nil && a.tidings.connections != nil
	case "imvault":
		return a.imvault != nil
	}
	return a.hubs.client(id) != nil
}

// appAdmin reports whether v may say where the apps live.
func (s *Service) appAdmin(v viewer) bool {
	account := s.authenticatedAccountKey(v)
	if s.addresses == nil || account == "" {
		return false
	}
	return s.accounts == nil || s.accounts.adminKey() != "" && account == s.accounts.adminKey()
}

func (s *Service) appStates(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	account := s.authenticatedAccountKey(v)
	reply := struct {
		SignedIn bool       `json:"signedIn"`
		Admin    bool       `json:"admin"`
		Apps     []appState `json:"apps"`
	}{SignedIn: account != "", Admin: s.appAdmin(v), Apps: []appState{}}
	if account != "" {
		var err error
		if reply.Apps, err = s.states(r.Context(), account); err != nil {
			slog.Error("apps: load connections", "error", err)
			sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "Could not load your app connections."})
			return
		}
	}
	sendJSON(w, http.StatusOK, reply)
}

// appSettings lists the apps and connects, disconnects, adds or removes one.
func (s *Service) appSettings(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	account := s.authenticatedAccountKey(v)
	if account == "" {
		// Without sign-in, anybody who can open Overlook would see private
		// things, so the page only explains how to turn sign-in on.
		s.writeApps(w, r, http.StatusOK, "", "")
		return
	}
	if r.Method != http.MethodPost {
		s.writeApps(w, r, http.StatusOK, "", "")
		return
	}
	session, ok := s.settingsSession(r)
	if !ok {
		http.Error(w, "Sign in to manage your apps.", http.StatusUnauthorized)
		return
	}
	if !parseAccountForm(w, r) {
		return
	}
	if len(r.PostForm["csrf"]) != 1 || !token.Equal(token.SessionCSRF(session, appsCSRFPurpose), r.PostForm.Get("csrf")) {
		s.writeApps(w, r, http.StatusForbidden, "", "This page has expired. Try again.")
		return
	}
	app := r.PostForm.Get("app")
	switch action := r.PathValue("action"); {
	case action == "add":
		s.addApp(w, r, v)
	case !slices.Contains(connectable, app):
		s.writeApps(w, r, http.StatusBadRequest, "", "Choose an app.")
	case action == "connect":
		s.beginConnect(w, r, session, account, app)
	case action == "disconnect":
		s.disconnect(w, r, account, app)
	case action == "remove":
		s.removeApp(w, r, v, app)
	default:
		http.NotFound(w, r)
	}
}

// addApp stores an app's address after asking that address which app it is.
func (s *Service) addApp(w http.ResponseWriter, r *http.Request, v viewer) {
	if !s.appAdmin(v) {
		s.writeApps(w, r, http.StatusForbidden, "", "Only the Overlook admin can add apps.")
		return
	}
	address := strings.TrimRight(strings.TrimSpace(r.PostForm.Get("address")), "/")
	if address != "" && !strings.Contains(address, "://") {
		address = "https://" + address
	}
	app, err := s.connect.About(r.Context(), address)
	problem := ""
	switch {
	case errors.Is(err, connect.ErrRequest):
		problem = "Enter an address that starts with https://, such as https://news.example.org. " + s.plainHelp(address)
	case errors.Is(err, connect.ErrUnavailable):
		problem = "Nothing answered at " + address + ". Check the address, and that this server can reach it."
	case err != nil:
		problem = "That address answered, but not as a Comfyware app that can connect. Check the address, and update the app if it is an older release."
	case !slices.Contains(connectable, app):
		problem = appName(app) + " has nothing for Overlook to show."
	case s.addresses.isFixed(app):
		problem = appName(app) + " is already set in the server’s OVERLOOK_APPS."
	}
	if problem != "" {
		s.writeApps(w, r, http.StatusUnprocessableEntity, "", problem)
		return
	}
	if s.changeAddress(w, r, app, address) {
		http.Redirect(w, r, "/settings/apps", http.StatusSeeOther)
	}
}

func (s *Service) removeApp(w http.ResponseWriter, r *http.Request, v viewer, app string) {
	if !s.appAdmin(v) || s.addresses.isFixed(app) {
		s.writeApps(w, r, http.StatusForbidden, "", "Only the Overlook admin can remove apps added here.")
		return
	}
	if s.changeAddress(w, r, app, "") {
		http.Redirect(w, r, "/settings/apps", http.StatusSeeOther)
	}
}

func (s *Service) changeAddress(w http.ResponseWriter, r *http.Request, app, address string) bool {
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	err := s.addresses.set(r.Context(), app, address)
	if err == nil {
		err = s.reloadApps(r.Context())
	}
	if err != nil {
		slog.Error("apps: change an address", "app", app, "error", err)
		s.writeApps(w, r, http.StatusInternalServerError, "", "Could not save the address.")
		return false
	}
	return true
}

func (s *Service) beginConnect(w http.ResponseWriter, r *http.Request, session, account, app string) {
	set := s.apps()
	if set.address(app) == "" || !set.reachable(app) {
		s.writeApps(w, r, http.StatusConflict, "", appName(app)+" needs an HTTPS address before it can connect.")
		return
	}
	// The browser says which address it opened Overlook at, HTTPS included,
	// which a proxy may hide from this server. parseAccountForm has checked
	// that its host is this one.
	from, err := s.plain.Origin(r.Header.Get("Origin"))
	if err != nil {
		problem := "Open Overlook over HTTPS, or on the machine it runs on, to connect apps."
		if advice := connect.HomeAdvice("overlook", r.Host); advice != "" {
			problem += " To allow plain HTTP on your home network, whoever runs Overlook can set " + advice + "."
		}
		s.writeApps(w, r, http.StatusConflict, "", problem)
		return
	}
	// On another device, this machine's own address leads nowhere.
	if from, err := url.Parse(from); err == nil && from.Scheme == "http" && !Loopback(from.Host) && loopbackAddress(set.address(app)) {
		s.writeApps(w, r, http.StatusConflict, "", appName(app)+" was added at "+set.address(app)+", which only works on the machine it runs on. Its address needs to be one your other devices can open, such as http://192.168.1.20:8085.")
		return
	}
	target, err := s.flows.Begin(flowOwner(session, account), "overlook", app, set.address(app), from)
	if err != nil {
		slog.Error("apps: begin a connection", "app", app, "error", err)
		s.writeApps(w, r, http.StatusServiceUnavailable, "", "Could not start the connection. Try again in a few minutes.")
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func loopbackAddress(address string) bool {
	u, err := url.Parse(address)
	return err == nil && Loopback(u.Host)
}

// plainHelp says where an app may use plain HTTP.
func (s *Service) plainHelp(address string) string {
	help := "Plain http works only for an app on this machine"
	if s.plain.AtHome() {
		help += ", or at a home address the server’s OVERLOOK_HOME_HTTP allows"
	}
	if u, err := url.Parse(address); err == nil && u.Scheme == "http" && !s.plain.Allows(u.Host) {
		if advice := connect.HomeAdvice("overlook", u.Host); advice != "" {
			if s.plain.AtHome() {
				name, value, _ := strings.Cut(advice, "=")
				advice = name + " with " + value + " added to it"
			}
			return help + ". To allow this address without encryption, whoever runs Overlook can set " + advice + "."
		}
	}
	return help + "."
}

// flowOwner ties a connection to one account and session, so nobody else's
// approval can finish it.
func flowOwner(session, account string) string {
	return token.SessionCSRF(session, flowPurpose+"-"+account)
}

// connectReturn receives the browser from an app, trades the code for a key
// and keeps the key once it has proved to be read-only.
func (s *Service) connectReturn(w http.ResponseWriter, r *http.Request) {
	account := s.authenticatedAccountKey(currentViewer(r))
	session, ok := s.settingsSession(r)
	if account == "" || !ok {
		http.Redirect(w, r, "/settings/apps", http.StatusSeeOther)
		return
	}
	flow, code, err := s.flows.Return(flowOwner(session, account), r.URL.Query())
	switch {
	case errors.Is(err, connect.ErrDenied):
		s.writeApps(w, r, http.StatusOK, appName(flow.App)+" was not connected.", "")
		return
	case err != nil:
		s.writeApps(w, r, http.StatusBadRequest, "", "That connection expired or was already finished. Press Connect again.")
		return
	}
	set := s.apps()
	if !set.startedAt(flow) {
		s.writeApps(w, r, http.StatusConflict, "", movedProblem(flow.App))
		return
	}
	access, err := s.connect.Exchange(r.Context(), flow, code)
	if err != nil {
		s.writeApps(w, r, http.StatusBadGateway, "", exchangeProblem(flow.App, err))
		return
	}
	if problem := s.keep(r.Context(), set, account, flow, access); problem != "" {
		s.endKey(r.Context(), flow.App, flow.Base, access.Key)
		s.writeApps(w, r, http.StatusBadGateway, "", problem)
		return
	}
	http.Redirect(w, r, "/?connected="+flow.App+"#today", http.StatusSeeOther)
}

// startedAt reports whether flow's app still lives where the flow began. The
// admin may have moved or removed it since.
func (a *appSet) startedAt(flow connect.Flow) bool {
	address := a.address(flow.App)
	return address != "" && strings.TrimRight(address, "/") == strings.TrimRight(flow.Base, "/")
}

func movedProblem(app string) string {
	return "The address of " + appName(app) + " changed while you were connecting. Press Connect again."
}

func exchangeProblem(app string, err error) string {
	var problem connect.Problem
	if errors.As(err, &problem) {
		return appName(app) + " said: " + problem.Error()
	}
	return "You approved the connection, but Overlook could not finish it with " + appName(app) + ". Check that this server can reach it, then press Connect again."
}

// keep verifies and stores a new key, then gives up the one it replaces.
func (s *Service) keep(ctx context.Context, set *appSet, account string, flow connect.Flow, access connect.Access) string {
	username, problem := set.verify(ctx, flow.App, access.Key)
	if problem != "" {
		return problem
	}
	if username == "" {
		username = access.Username
	}
	// Look again under the lock: a key belongs to the server that made it.
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	if set = s.apps(); !set.startedAt(flow) {
		return movedProblem(flow.App)
	}
	old, err := set.connection(ctx, account, flow.App)
	if err != nil && !errors.Is(err, errHubNotConnected) {
		slog.Error("apps: load a connection", "app", flow.App, "error", err)
		return "Could not save the " + appName(flow.App) + " connection."
	}
	if err := set.saveConnection(ctx, account, flow.App, hubConnection{key: access.Key, username: username}); err != nil {
		slog.Error("apps: save a connection", "app", flow.App, "error", err)
		return "Could not save the " + appName(flow.App) + " connection."
	}
	if old.key != "" && old.key != access.Key {
		s.endKey(ctx, flow.App, flow.Base, old.key)
	}
	return ""
}

// endKey asks an app to delete a key, and reports whether it did. It
// finishes even when the browser has gone.
func (s *Service) endKey(ctx context.Context, app, base, key string) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
	defer cancel()
	if err := s.connect.End(ctx, base, key); err != nil {
		slog.Warn("apps: could not end a key", "app", app, "error", err)
		return false
	}
	return true
}

func (s *Service) disconnect(w http.ResponseWriter, r *http.Request, account, app string) {
	set, name := s.apps(), appName(app)
	conn, err := set.connection(r.Context(), account, app)
	if errors.Is(err, errHubNotConnected) {
		http.Redirect(w, r, "/settings/apps", http.StatusSeeOther)
		return
	}
	if err == nil && app == "tidings" && set.tidings.tokens[account] == conn.key {
		s.writeApps(w, r, http.StatusConflict, "", "This connection comes from the server’s OVERLOOK_TIDINGS_FILE. Remove it there.")
		return
	}
	if err == nil {
		err = set.removeConnection(r.Context(), account, app)
	}
	if err != nil {
		slog.Error("apps: disconnect", "app", app, "error", err)
		s.writeApps(w, r, http.StatusInternalServerError, "", "Could not disconnect "+name+".")
		return
	}
	if !s.endKey(r.Context(), app, set.address(app), conn.key) {
		s.writeApps(w, r, http.StatusOK, "Overlook has forgotten "+name+", but could not tell "+name+". Revoke Overlook’s key there too.", "")
		return
	}
	s.writeApps(w, r, http.StatusOK, name+" is disconnected.", "")
}

func (s *Service) writeApps(w http.ResponseWriter, r *http.Request, status int, notice, problem string) {
	v := currentViewer(r)
	account := s.authenticatedAccountKey(v)
	page := struct {
		Theme, CSRF, Notice, Problem, Address string
		Palette                               template.HTMLAttr
		SignedIn, Admin, HomeHTTP             bool
		Apps                                  []appState
	}{Notice: notice, Problem: problem, SignedIn: account != "", Admin: s.appAdmin(v), HomeHTTP: s.plain.AtHome()}
	d := v.Store.current()
	page.Theme, page.Palette = d.Theme, ui.PaletteAttrs(ui.SiteDefault(d.Palette, ui.Sage))
	if problem != "" && r.PathValue("action") == "add" {
		page.Address = r.PostForm.Get("address")
	}
	if page.SignedIn {
		session, _ := s.settingsSession(r)
		page.CSRF = token.SessionCSRF(session, appsCSRFPurpose)
		var err error
		if page.Apps, err = s.states(r.Context(), account); err != nil {
			slog.Error("apps: load connections", "error", err)
			http.Error(w, "Could not load your app connections.", http.StatusInternalServerError)
			return
		}
		again := strings.Fields(r.URL.Query().Get("again"))
		for i := range page.Apps {
			app := &page.Apps[i]
			_, app.Sent = forYouApps[app.ID]
			app.Again = app.State == "connected" && slices.Contains(again, app.ID)
		}
	}
	// Browsers apply form-action to the redirect that follows a form, and
	// an app may use plain HTTP where the server allows it.
	policy := documentPolicy
	for _, app := range page.Apps {
		if u, err := url.Parse(app.Address); err == nil && u.Scheme == "http" && s.plain.Allows(u.Host) {
			policy = strings.Replace(policy, "form-action 'self'", "form-action 'self' http://"+u.Host, 1)
		}
	}
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := appsTemplate.Execute(w, page); err != nil {
		slog.Warn("could not render the apps page", "error", err)
	}
}
