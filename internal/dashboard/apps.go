// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/suite"
)

// connectable lists the apps Overlook reads, in the order it shows them.
var connectable = []string{"tidings", "imvault", "witmoot", "folkweave", "songstead"}

func appName(id string) string { return suite.App{ID: id}.Name() }

// appSet is the apps Overlook knows and the clients that read them. It never
// changes once made: a new address makes a new set.
type appSet struct {
	apps     []suite.App
	searches []appSearch
	health   *healthChecker
	tidings  *TidingsConnection
	imvault  *Imvault
	hubs     *Hubs
}

// carriesKeys reports whether keys may be sent to base: over HTTPS, or where
// plain allows HTTP. On this machine that takes an IP address, not localhost.
func carriesKeys(base *url.URL, plain connect.PlainHTTP) bool {
	return base.Scheme == "https" || !strings.EqualFold(base.Hostname(), "localhost") && plain.Allows(base.Host)
}

func newAppSet(apps []suite.App, tidings *TidingsConnection, imvault *Imvault, hubs *Hubs) *appSet {
	return &appSet{apps: apps, searches: appSearches(apps), health: newHealthChecker(apps), tidings: tidings, imvault: imvault, hubs: hubs}
}

func (a *appSet) address(id string) string {
	for _, app := range a.apps {
		if app.ID == id {
			return app.URL
		}
	}
	return ""
}

// AppAddresses is where each app lives: OVERLOOK_APPS, which the server's
// settings fix, and the addresses the admin added in Overlook.
type AppAddresses struct {
	settings *Settings
	fixed    []suite.App
	// plain says where keys may go without HTTPS.
	plain connect.PlainHTTP
	// tidingsTokens are the accounts connected by OVERLOOK_TIDINGS_FILE.
	tidingsTokens map[string]string
}

// AppAddresses joins the server's apps with those the admin added.
func (s *Settings) AppAddresses(fixed []suite.App, tidingsTokens map[string]string) *AppAddresses {
	return &AppAddresses{settings: s, fixed: fixed, tidingsTokens: tidingsTokens}
}

func (a *AppAddresses) isFixed(id string) bool {
	return slices.ContainsFunc(a.fixed, func(app suite.App) bool { return app.ID == id })
}

func (a *AppAddresses) list(ctx context.Context) ([]suite.App, error) {
	rows, err := a.settings.db.QueryContext(ctx, "SELECT app,address FROM app_addresses")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	apps := slices.Clone(a.fixed)
	for rows.Next() {
		var app suite.App
		if err := rows.Scan(&app.ID, &app.URL); err != nil {
			return nil, err
		}
		if !a.isFixed(app.ID) {
			apps = append(apps, app)
		}
	}
	slices.SortStableFunc(apps, func(x, y suite.App) int { return appOrder(x.ID) - appOrder(y.ID) })
	return apps, rows.Err()
}

func appOrder(id string) int {
	if i := slices.Index(connectable, id); i >= 0 {
		return i
	}
	return len(connectable)
}

// forgetKeys deletes every account's keys for one app. The SQL is fixed text.
var forgetKeys = map[string]string{
	"tidings": "DELETE FROM tidings_connections", "imvault": "DELETE FROM imvault_connections",
	"folkweave": "DELETE FROM hub_connections WHERE app='folkweave'", "witmoot": "DELETE FROM hub_connections WHERE app='witmoot'",
	"songstead": "DELETE FROM hub_connections WHERE app='songstead'",
}

// set stores the address of one app, or removes it when address is "". Keys
// belong to the server that made them, so a changed address forgets
// everyone's keys for the app in the same transaction: a key is never sent to
// another server.
func (a *AppAddresses) set(ctx context.Context, id, address string) error {
	tx, err := a.settings.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var old string
	if err := tx.QueryRowContext(ctx, "SELECT address FROM app_addresses WHERE app=?", id).Scan(&old); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if old == address {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM app_addresses WHERE app=?", id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, forgetKeys[id]); err != nil {
		return err
	}
	if address != "" {
		if _, err := tx.ExecContext(ctx, "INSERT INTO app_addresses(app,address,added_at) VALUES(?,?,?)", id, address, time.Now().Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// open reads the current addresses and makes a client for each app. An app
// whose address could carry a key in the clear is left without one.
func (a *AppAddresses) open(ctx context.Context) (*appSet, error) {
	apps, err := a.list(ctx)
	if err != nil {
		return nil, err
	}
	imvault, err := NewImvault(apps, a.settings.ImvaultConnections(), a.plain)
	if err != nil {
		slog.Warn("the Imvault widget is unavailable", "reason", err)
	}
	hubs, err := NewHubs(apps, a.settings.HubConnections(), a.plain)
	if err != nil {
		slog.Warn("an app widget is unavailable", "reason", err)
	}
	tidings, err := NewTidings(apps, a.tidingsTokens, &TidingsConnections{db: a.settings.db}, a.plain)
	if err != nil {
		if len(a.tidingsTokens) > 0 {
			// Somebody set this up by hand, so say so rather than hide it.
			return nil, fmt.Errorf("OVERLOOK_TIDINGS_FILE: %w", err)
		}
		slog.Warn("the Tidings widget is unavailable", "reason", err)
	}
	return newAppSet(apps, tidings, imvault, hubs), nil
}

// reloadApps puts the stored addresses into use.
func (s *Service) reloadApps(ctx context.Context) error {
	set, err := s.addresses.open(ctx)
	if err != nil {
		return err
	}
	s.live.Store(set)
	return nil
}

// TidingsConnections stores each account's reading token in settings.db.
type TidingsConnections struct{ db *sql.DB }

func (c *TidingsConnections) get(ctx context.Context, account string) (hubConnection, error) {
	var conn hubConnection
	err := c.db.QueryRowContext(ctx, "SELECT api_key,username FROM tidings_connections WHERE account_key=?", account).Scan(&conn.key, &conn.username)
	if errors.Is(err, sql.ErrNoRows) {
		return hubConnection{}, errHubNotConnected
	}
	return conn, err
}

func (c *TidingsConnections) save(ctx context.Context, account string, conn hubConnection) error {
	_, err := c.db.ExecContext(ctx, `INSERT INTO tidings_connections(account_key,api_key,username,connected_at) VALUES(?,?,?,?)
		ON CONFLICT(account_key) DO UPDATE SET api_key=excluded.api_key, username=excluded.username, connected_at=excluded.connected_at`,
		account, conn.key, conn.username, time.Now().Unix())
	return err
}

func (c *TidingsConnections) remove(ctx context.Context, account string) error {
	_, err := c.db.ExecContext(ctx, "DELETE FROM tidings_connections WHERE account_key=?", account)
	return err
}

// The three stores behind one set of calls, for the connections page.

func (a *appSet) connection(ctx context.Context, account, app string) (hubConnection, error) {
	switch {
	case app == "tidings" && a.tidings != nil:
		return a.tidings.connection(ctx, account)
	case app == "imvault" && a.imvault != nil:
		conn, err := a.imvault.connections.get(ctx, account)
		if errors.Is(err, errImvaultNotConnected) {
			err = errHubNotConnected
		}
		return hubConnection(conn), err
	case a.hubs.client(app) != nil:
		return a.hubs.connections.get(ctx, account, app)
	}
	return hubConnection{}, errHubNotConnected
}

func (a *appSet) saveConnection(ctx context.Context, account, app string, conn hubConnection) error {
	switch {
	case app == "tidings" && a.tidings != nil && a.tidings.connections != nil:
		return a.tidings.connections.save(ctx, account, conn)
	case app == "imvault" && a.imvault != nil:
		return a.imvault.connections.save(ctx, account, imvaultConnection(conn))
	case a.hubs.client(app) != nil:
		return a.hubs.connections.save(ctx, account, app, conn)
	}
	return errHubMissing
}

func (a *appSet) removeConnection(ctx context.Context, account, app string) error {
	switch {
	case app == "tidings" && a.tidings != nil && a.tidings.connections != nil:
		return a.tidings.connections.remove(ctx, account)
	case app == "imvault" && a.imvault != nil:
		return a.imvault.connections.remove(ctx, account)
	case a.hubs.client(app) != nil:
		return a.hubs.connections.remove(ctx, account, app)
	}
	return nil
}

// verify checks that a new key can read and nothing else. It returns the
// username the app reports, or a message for the member.
func (a *appSet) verify(ctx context.Context, app, key string) (string, string) {
	switch {
	case app == "tidings" && a.tidings != nil:
		return "", a.tidings.verify(ctx, key)
	case app == "imvault" && a.imvault != nil:
		return a.imvault.verify(ctx, key)
	case a.hubs.client(app) != nil:
		return a.hubs.client(app).verify(ctx, key)
	}
	return "", appName(app) + " needs an HTTPS address, or an HTTP address this server allows."
}
