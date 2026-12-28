// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/ui"
	"github.com/airencracken/comfylib/websearch"
	"github.com/airencracken/overlook/internal/familybook"
)

//go:embed index.html login.html join.html ask.html invitations.html credentials.html calendars.html imvault.html hub.html apps.html book.html search.html paper.html static/*
var assets embed.FS

type Config struct {
	Password    string
	Apps        []suite.App
	Accounts    *Accounts
	Providers   []ProviderProfile
	TaskSources []TaskSource
	Tidings     *TidingsConnection
	// Addresses, when set, supplies the apps and their clients and lets the
	// admin add more. Call OpenApps before serving.
	Addresses *AppAddresses
	Terminal  *TerminalAccess
	Calendars *CalendarConnections
	// Imvault reads each account's photos with its own read-only key.
	Imvault *Imvault
	// Hubs reads each account's Folkweave timeline, Songstead queue, and
	// Witmoot unread replies with its own read-only keys.
	Hubs *Hubs
	// Shared is the household page. It is offered only with named accounts.
	Shared *SharedPage
	// Book is the household's family book. It is offered only with sign-in.
	Book *familybook.Draft
	// PlainHTTP is OVERLOOK_HOME_HTTP: how far app connections may go
	// without HTTPS.
	PlainHTTP connect.PlainHTTP
}

const documentPolicy = "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self' https:; frame-src https://www.openstreetmap.org; frame-ancestors 'none'; base-uri 'none'"

type Service struct {
	handler             http.Handler
	owner               *Store
	accounts            *Accounts
	terminal            *TerminalAccess
	feeds               *feeds
	calendars           *calendarFeeds
	calendarConnections *CalendarConnections
	shared              *SharedPage
	connectors          *connectorService
	book                *familybook.Draft
	taskSources         []TaskSource
	addresses           *AppAddresses
	live                atomic.Pointer[appSet]
	// appsMu keeps an address from changing while a key for it is saved.
	appsMu       sync.Mutex
	flows        connect.Flows
	connect      connect.Client
	plain        connect.PlainHTTP
	sharedSignIn bool
	password     [sha256.Size]byte
	protected    bool
	// How long a search gives each app, and all of them before the page
	// shows what it has.
	searchTime, searchPause time.Duration
	// paperPhotos limits how many photos are redrawn at once.
	paperPhotos chan struct{}
	// now is the clock the paper goes by.
	now func() time.Time
}

func (s *Service) apps() *appSet { return s.live.Load() }

// OpenApps loads the apps from Config.Addresses.
func (s *Service) OpenApps(ctx context.Context) error {
	if s.addresses == nil {
		return nil
	}
	return s.reloadApps(ctx)
}

func NewHandler(store *Store, config Config) http.Handler {
	return NewService(store, config)
}

func NewService(store *Store, config Config) *Service {
	return newHandler(store, config, newConnectorService(config.Providers...))
}

func newHandler(store *Store, config Config, connectors *connectorService) *Service {
	s := &Service{
		owner: store, accounts: config.Accounts, terminal: config.Terminal,
		feeds: newFeeds(), calendars: newCalendarFeeds(), connectors: connectors,
		calendarConnections: config.Calendars,
		shared:              config.Shared,
		book:                config.Book,
		password:            sha256.Sum256([]byte(config.Password)), protected: config.Password != "",
		sharedSignIn: config.Accounts != nil && config.Accounts.sharedSignInEnabled(),
		taskSources:  config.TaskSources,
		addresses:    config.Addresses,
		flows:        connect.Flows{PlainHTTP: config.PlainHTTP},
		connect:      connect.Client{PlainHTTP: config.PlainHTTP},
		plain:        config.PlainHTTP,
		searchTime:   searchTime, searchPause: searchPause,
		paperPhotos: make(chan struct{}, 3), now: time.Now,
	}
	if s.addresses != nil {
		s.addresses.plain = config.PlainHTTP
	}
	s.live.Store(newAppSet(config.Apps, config.Tidings, config.Imvault, config.Hubs))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.home)
	if s.book != nil {
		s.registerBook(mux)
	}
	mux.HandleFunc("GET /terminal", s.terminalHTTP)
	mux.HandleFunc("GET /terminal/index", s.terminalHTTP)
	mux.HandleFunc("GET /settings/terminal", s.credentialSettings)
	mux.HandleFunc("POST /settings/terminal/{action}", s.credentialSettings)
	mux.HandleFunc("GET /settings/calendars", s.calendarSettings)
	mux.HandleFunc("POST /settings/calendars/{action}", s.calendarSettings)
	mux.HandleFunc("GET /settings/imvault", s.imvaultSettings)
	mux.HandleFunc("POST /settings/imvault/{action}", s.imvaultSettings)
	mux.HandleFunc("GET /settings/apps", s.appSettings)
	mux.HandleFunc("POST /settings/apps/{action}", s.appSettings)
	mux.HandleFunc("GET "+connect.ReturnPath, s.connectReturn)
	mux.HandleFunc("GET /api/apps", s.appStates)
	mux.HandleFunc("POST /api/today/visit", s.todayVisit)
	mux.HandleFunc("GET /api/for-you/{app}", s.forYou)
	mux.HandleFunc("GET /search", s.search)
	mux.HandleFunc("GET /api/search/photos/{id}/{version}", s.searchPhoto)
	mux.HandleFunc("GET /paper", s.paper)
	mux.HandleFunc("GET /api/paper/photos/{app}/{id}/{size}", s.paperPhoto)
	mux.HandleFunc("GET /terminal/pages/{page}", s.terminalHTTP)
	mux.HandleFunc("GET /terminal/widgets/{id}", s.terminalHTTP)
	mux.HandleFunc("GET /api/dashboard", s.dashboard)
	mux.HandleFunc("PUT /api/dashboard", s.save)
	mux.HandleFunc("GET /api/export", s.export)
	mux.HandleFunc("GET /api/pages/{page}/template", s.exportPageTemplate)
	mux.HandleFunc("GET /api/feeds/{id}", s.feed)
	mux.HandleFunc("GET /api/headlines/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.widgetJSON(w, r, "headlines")
	})
	mux.HandleFunc("GET /api/agenda/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.widgetJSON(w, r, "agenda")
	})
	mux.HandleFunc("GET /api/tidings/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.widgetJSON(w, r, "tidings")
	})
	mux.HandleFunc("GET /api/imvault/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.widgetJSON(w, r, "imvault")
	})
	mux.HandleFunc("GET /api/imvault/{id}/tiles/{n}", s.imvaultTile)
	for _, app := range hubApps {
		mux.HandleFunc("GET /settings/"+app.id, s.hubSettings(app))
		mux.HandleFunc("POST /settings/"+app.id+"/{action}", s.hubSettings(app))
		mux.HandleFunc("GET /api/"+app.id+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			s.widgetJSON(w, r, app.id)
		})
	}
	mux.HandleFunc("GET /api/folkweave/{id}/photos/{n}", s.folkweavePhoto)
	mux.HandleFunc("GET /api/app-health/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.widgetJSON(w, r, "app-health")
	})
	mux.HandleFunc("GET /api/weather/{id}", s.weather)
	mux.HandleFunc("GET /api/places", s.places)
	mux.HandleFunc("GET /api/providers", s.providers)
	mux.HandleFunc("GET /api/search-providers", func(w http.ResponseWriter, r *http.Request) {
		sendJSON(w, http.StatusOK, websearch.BrowserProviders())
	})
	mux.HandleFunc("GET /api/task-sources", s.taskSourceChoices)
	mux.HandleFunc("GET /api/calendar-sources", s.calendarSourceChoices)
	mux.HandleFunc("GET /api/tasks/{id}", s.taskList)
	if config.Accounts != nil {
		mux.HandleFunc("GET /login", config.Accounts.login)
		mux.HandleFunc("POST /login", config.Accounts.login)
		mux.HandleFunc("POST /logout", config.Accounts.logout)
		if config.Accounts.registration != nil {
			mux.HandleFunc("GET /join", config.Accounts.join)
			mux.HandleFunc("POST /join", config.Accounts.join)
			mux.Handle(askPrefix, http.HandlerFunc(config.Accounts.ask))
			mux.Handle(askPrefix+"/", http.HandlerFunc(config.Accounts.ask))
			mux.HandleFunc("GET /settings/invitations", s.invitationSettings)
			mux.HandleFunc("POST /settings/invitations/{action}", s.invitationSettings)
		}
		if s.sharedSignIn {
			config.Accounts.registerSharedSignIn(mux)
		}
		if config.Shared != nil {
			s.registerSharedPage(mux)
		}
	}
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", ui.Static(static)))
	mux.Handle("GET /static/comfyware/", http.StripPrefix("/static/comfyware/", ui.Static(ui.Assets())))
	s.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", documentPolicy)
		if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
			w.Write([]byte("ok\n"))
			return
		}
		terminal := isTerminalRequest(r)
		if terminal && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "Cross-site request blocked", http.StatusForbidden)
			return
		}
		if terminal && strings.HasPrefix(strings.ToLower(r.Header.Get("Authorization")), "bearer ") {
			if r.TLS == nil && !Loopback(r.RemoteAddr) {
				http.Error(w, "Use HTTPS for terminal token access.", http.StatusForbidden)
				return
			}
			v, ok := s.tokenViewer(r)
			if !ok {
				terminalUnauthorized(w)
				return
			}
			mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), viewerKey{}, v)))
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" && strings.HasPrefix(r.URL.Path, "/api/") {
			http.Error(w, "Cross-site request blocked", http.StatusForbidden)
			return
		}
		if config.Accounts != nil {
			switch {
			case r.URL.Path == "/login", r.URL.Path == "/logout", strings.HasPrefix(r.URL.Path, "/static/"):
				mux.ServeHTTP(w, r)
			case config.Accounts.registration != nil && (r.URL.Path == "/join" || askPath(r.URL.Path)):
				mux.ServeHTTP(w, r)
			case askPath(r.URL.Path):
				joinUnavailable(w)
			case s.sharedSignIn && strings.HasPrefix(r.URL.Path, "/auth/shared/"):
				mux.ServeHTTP(w, r)
			default:
				if signedIn, ok := config.Accounts.lookup(r); ok {
					mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), viewerKey{}, signedIn)))
				} else if terminal {
					terminalUnauthorized(w)
				} else if strings.HasPrefix(r.URL.Path, "/api/") {
					sendJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in to Overlook to continue."})
				} else if !config.Accounts.redirectPending(w, r) {
					// A pending request to join sees its waiting page instead.
					http.Redirect(w, r, "/login", http.StatusSeeOther)
				}
			}
			return
		}
		if askPath(r.URL.Path) {
			joinUnavailable(w)
			return
		}
		if s.protected && !s.authorized(r) {
			w.Header().Set("WWW-Authenticate", `Basic realm="Overlook", charset="UTF-8"`)
			http.Error(w, "Sign in to your start page", http.StatusUnauthorized)
			return
		}
		if !s.protected && !Loopback(r.Host) {
			http.Error(w, "Configure a password for remote access", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), viewerKey{}, viewer{Store: store})))
	})
	return s
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Service) authorized(r *http.Request) bool {
	username, password, ok := r.BasicAuth()
	sum := sha256.Sum256([]byte(password))
	valid := subtle.ConstantTimeCompare(sum[:], s.password[:]) == 1
	return ok && username == "owner" && valid
}

func Loopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = strings.TrimSuffix(strings.TrimPrefix(address, "["), "]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

var index = template.Must(template.ParseFS(assets, "index.html"))

func (s *Service) home(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Vary", "User-Agent, Accept")
	if isTerminalRequest(r) {
		s.terminalHTTP(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Photo cards load HTTPS images in the dashboard browser.
	w.Header().Set("Content-Security-Policy", strings.Replace(documentPolicy, "img-src 'self';", "img-src 'self' https:;", 1))
	user := currentViewer(r)
	dashboard := user.Store.current()
	manageInvites := s.accounts != nil && s.accounts.registration != nil && user.accountKey() == s.accounts.registration.adminKey
	data := struct {
		Theme          string
		Apps           []suite.App
		AppSearches    []appSearch
		PaletteAttrs   template.HTMLAttr
		User           viewer
		SharedSignIn   bool
		TerminalAccess bool
		ManageInvites  bool
		Tidings        bool
		Calendars      bool
		Imvault        bool
		Hubs           string
		SharedPage     bool
		AccountKey     string
		JoinBadge      template.HTML
		Book           bool
		SearchApps     bool
	}{
		Theme: dashboard.Theme, Apps: s.apps().apps, AppSearches: s.apps().searches,
		PaletteAttrs: ui.PaletteAttrs(ui.SiteDefault(dashboard.Palette, ui.Sage)),
		User:         user, SharedSignIn: s.sharedSignIn, TerminalAccess: s.terminal != nil, ManageInvites: manageInvites,
		Tidings: s.apps().tidings != nil && s.authenticatedAccountKey(user) != "", AccountKey: s.authenticatedAccountKey(user),
		Calendars:  s.calendarConnections != nil && s.authenticatedAccountKey(user) != "",
		Imvault:    s.apps().imvault != nil && s.authenticatedAccountKey(user) != "",
		Hubs:       s.hubIDs(user),
		SharedPage: s.sharedMember(user),
		Book:       s.book != nil && s.authenticatedAccountKey(user) != "",
		SearchApps: s.canSearchApps(user),
	}
	if manageInvites {
		data.JoinBadge = s.accounts.joinBadge(r.Context())
	}
	if err := index.Execute(w, data); err != nil {
		slog.Warn("could not render dashboard", "error", err)
	}
}

func sendJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(payload)
}

func (s *Service) dashboard(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, http.StatusOK, currentViewer(r).Store.current())
}

func (s *Service) export(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Disposition", `attachment; filename="overlook.json"`)
	s.dashboard(w, r)
}

func (s *Service) save(w http.ResponseWriter, r *http.Request) {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		sendJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Send dashboard JSON"})
		return
	}
	if r.Header.Get("X-Dashboard-Request") != "1" || !sameOrigin(r) {
		sendJSON(w, http.StatusForbidden, map[string]string{"error": "Cross-site update blocked"})
		return
	}
	next, err := decode(r.Body)
	if errors.Is(err, errTooLarge) {
		sendJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	updated, err := currentViewer(r).Store.Save(next)
	if errors.Is(err, errTooLarge) {
		sendJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	if errors.Is(err, errConflict) {
		sendJSON(w, http.StatusConflict, map[string]string{"error": "This dashboard changed in another tab. Reopen the editor and try again."})
		return
	}
	if err != nil {
		slog.Error("write dashboard", "error", err)
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "The dashboard could not be saved"})
		return
	}
	sendJSON(w, http.StatusOK, updated)
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host == r.Host &&
		u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

func findWidget(dashboard Dashboard, id, kind string) (Page, Widget, bool) {
	for _, page := range dashboard.Pages {
		for _, widget := range page.Widgets {
			if (kind == "" || widget.Kind == kind) && widget.ID == id {
				return page, widget, true
			}
		}
	}
	return Page{}, Widget{}, false
}

func (s *Service) feed(w http.ResponseWriter, r *http.Request) {
	s.widgetJSON(w, r, "feed")
}

func (s *Service) weather(w http.ResponseWriter, r *http.Request) {
	s.widgetJSON(w, r, "weather")
}

func (s *Service) places(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if !textOK(query, 100, false, false) || len([]rune(query)) < 2 {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "Enter a city or postal code with at least two characters."})
		return
	}
	provider := s.connectors.provider(currentViewer(r).Store.current().Providers.Places)
	if provider.PlacesURL == "" {
		sendJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Place search is off or unavailable. You can enter coordinates instead."})
		return
	}
	matches, err := s.connectors.places(r.Context(), provider, query)
	if err != nil {
		sendJSON(w, http.StatusBadGateway, map[string]string{"error": "Place search is unavailable. You can enter coordinates instead."})
		return
	}
	sendJSON(w, http.StatusOK, matches)
}

func (s *Service) providers(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, http.StatusOK, s.connectors.publicChoices())
}

// joinUnavailable answers the request form's address when Overlook has no
// web accounts: with one owner, or with no sign-in at all.
func joinUnavailable(w http.ResponseWriter) {
	http.Error(w, "Requests to join are unavailable. Only Overlook with named accounts (OVERLOOK_USERS_FILE) takes them.", http.StatusNotFound)
}
