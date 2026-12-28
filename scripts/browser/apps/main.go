// SPDX-License-Identifier: AGPL-3.0-or-later

// Command apps runs stand-ins for Tidings and Witmoot on loopback for the
// browser checks. Their approval pages are comfylib's real ones. It prints
// each address as "id url", and POST /test/arrive makes something new appear.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/token"
)

type app struct {
	id  string
	mu  sync.Mutex
	key string
	new bool
}

func main() {
	failed := make(chan error)
	for _, id := range []string{"tidings", "witmoot"} {
		handler, err := (&app{id: id}).handler()
		if err != nil {
			fail(err)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fail(err)
		}
		fmt.Printf("%s http://%s\n", id, listener.Addr())
		server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
		go func() { failed <- server.Serve(listener) }()
	}
	fail(<-failed)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "apps:", err)
	os.Exit(1)
}

func (a *app) mint(context.Context, int64, string) (string, string, error) {
	key := token.NewPrefixed("wit").Full
	if a.id == "tidings" {
		raw, _ := token.New()
		key = "tds_" + raw
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.key = key
	return "alex", key, nil
}

func (a *app) handler() (http.Handler, error) {
	provider, err := connect.NewProvider(connect.Config{
		App: a.id, Scopes: []apiscope.Scope{{Name: "read", Label: "Read", Description: "See what is waiting for you."}},
		Member:    func(*http.Request) (connect.Member, bool) { return connect.Member{ID: 1, Name: "alex"}, true },
		CSRF:      func(*http.Request) (string, string) { return "csrf", "token" },
		CheckCSRF: func(r *http.Request) bool { return r.PostFormValue("csrf") == "token" },
		Prompt: func(*http.Request, connect.Member) (connect.Prompt, error) {
			return connect.Prompt{Password: true}, nil
		},
		Confirm: func(_ *http.Request, _ connect.Member, password string) error {
			if password != "app-password" {
				return connect.Problem("That is not your password.")
			}
			return nil
		},
		Mint:  a.mint,
		Stamp: func(context.Context, int64) (string, error) { return "same", nil },
		End: func(_ context.Context, key string) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.key == key {
				a.key = ""
			}
			return nil
		},
		SignIn: "/login", Cookie: a.id,
	})
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle(connect.Path, provider)
	mux.Handle(connect.Path+"/", provider)
	mux.HandleFunc("POST /test/arrive", func(http.ResponseWriter, *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.new = true
	})
	mux.HandleFunc("GET /api/v1/reading-shelf", a.read(func(r *http.Request, arrived bool) any {
		stories := []map[string]any{{"id": 1, "title": "The quiet work of repairing a radio", "source": "Workbench", "published": time.Now().Add(-48 * time.Hour).Unix(), "read": false}}
		if arrived {
			stories = append([]map[string]any{{"id": 2, "title": "A new trail opens", "source": "City news", "published": time.Now().Unix() + 1, "read": false}}, stories...)
		}
		return map[string]any{"shelf": r.URL.Query().Get("shelf"), "more": false, "stories": stories}
	}))
	mux.HandleFunc("GET /api/v1/unread", a.read(func(*http.Request, bool) any {
		return map[string]any{"page": 1, "next_page": nil, "counts": map[string]int{"conversations": 1, "replies": 4, "mentions": 0},
			"replies": []map[string]any{{"conversation_id": 9, "title": "Sunday <b>lunch</b>", "board_id": 1, "board": "The kitchen table", "unread": 4,
				"url": "https://forum.example/topics/9#post-31"}}, "mentions": []any{}}
	}))
	return mux, nil
}

// read answers one API route for the current key.
func (a *app) read(answer func(*http.Request, bool) any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, err := apiscope.Bearer{}.Token(r)
		a.mu.Lock()
		held, arrived := a.key, a.new
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err != nil || held == "" || strings.TrimSpace(key) != held {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+a.id+`", error="invalid_token"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err := json.NewEncoder(w).Encode(answer(r, arrived)); err != nil && !errors.Is(err, net.ErrClosed) {
			fmt.Fprintln(os.Stderr, "apps:", err)
		}
	}
}
