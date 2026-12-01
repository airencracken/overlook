// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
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

	"github.com/airencracken/comfylib/suite"
)

//go:embed index.html static/*
var assets embed.FS

type Config struct {
	Password string
	Apps     []suite.App
}

type site struct {
	store     *Store
	feeds     *feeds
	apps      []suite.App
	password  [sha256.Size]byte
	protected bool
}

func NewHandler(store *Store, config Config) http.Handler {
	s := &site{
		store: store, feeds: newFeeds(), apps: config.Apps,
		password: sha256.Sum256([]byte(config.Password)), protected: config.Password != "",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /api/dashboard", s.dashboard)
	mux.HandleFunc("PUT /api/dashboard", s.save)
	mux.HandleFunc("GET /api/export", s.export)
	mux.HandleFunc("GET /api/feeds/{id}", s.feed)
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self' https:; frame-ancestors 'none'; base-uri 'none'")
		if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
			w.Write([]byte("ok\n"))
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" && strings.HasPrefix(r.URL.Path, "/api/") {
			http.Error(w, "Cross-site request blocked", http.StatusForbidden)
			return
		}
		if s.protected && !s.authorized(r) {
			w.Header().Set("WWW-Authenticate", `Basic realm="Hearthstead", charset="UTF-8"`)
			http.Error(w, "Sign in to your start page", http.StatusUnauthorized)
			return
		}
		if !s.protected && !Loopback(r.Host) {
			http.Error(w, "Configure a password for remote access", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *site) authorized(r *http.Request) bool {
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

func (s *site) home(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := struct {
		Theme string
		Apps  []suite.App
	}{s.store.Snapshot().Theme, s.apps}
	if err := index.Execute(w, data); err != nil {
		slog.Warn("could not render dashboard", "error", err)
	}
}

func sendJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(payload)
}

func (s *site) dashboard(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, http.StatusOK, s.store.Snapshot())
}

func (s *site) export(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Disposition", `attachment; filename="hearthstead.json"`)
	s.dashboard(w, r)
}

func (s *site) save(w http.ResponseWriter, r *http.Request) {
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
	updated, err := s.store.Save(next)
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

func (s *site) feed(w http.ResponseWriter, r *http.Request) {
	for _, page := range s.store.Snapshot().Pages {
		for _, widget := range page.Widgets {
			if widget.Kind == "feed" && widget.ID == r.PathValue("id") {
				sendJSON(w, http.StatusOK, s.feeds.read(r.Context(), widget.FeedURL))
				return
			}
		}
	}
	sendJSON(w, http.StatusNotFound, map[string]string{"error": "Feed widget not found"})
}
