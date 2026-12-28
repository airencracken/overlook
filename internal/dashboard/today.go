// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

// Today reads the connected apps through the widget routes under an ID no
// saved widget can have, so it shares their checks, clients and caches.
const todayID = ".today"

// visitGap separates one visit from the next. Leaving Today for less than
// this and coming back keeps the same things marked as new.
const visitGap = 30 * time.Minute

type freshRead struct{}

// upToDate asks for a read past the short caches when it is for Today, which
// people come back to right after dealing with something it lists.
func upToDate(ctx context.Context, widget Widget) context.Context {
	if widget.ID != todayID {
		return ctx
	}
	return context.WithValue(ctx, freshRead{}, true)
}

func wantsFresh(ctx context.Context) bool { return ctx.Value(freshRead{}) != nil }

// todayWidget returns the settings Today uses for one app's widget.
func todayWidget(kind string) (Widget, bool) {
	w := Widget{ID: todayID, Kind: kind, Title: appName(kind)}
	switch kind {
	case "tidings":
		w.Shelf, w.Limit = "unread", 6
	case "imvault":
		w.Mode = imvaultOnThisDay
	case "witmoot":
		w.Limit = 5
	case "folkweave", "songstead":
		w.Limit = 4
	default:
		return Widget{}, false
	}
	return w, true
}

// viewWidget finds a widget in d, or Today's own.
func viewWidget(d Dashboard, id, kind string) (Page, Widget, bool) {
	if id == todayID {
		w, ok := todayWidget(kind)
		return Page{}, w, ok
	}
	return findWidget(d, id, kind)
}

// visit notes that account has Today open and returns when its last visit
// ended, or 0 on the first.
func (s *Settings) visit(ctx context.Context, account string, now time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var latest, previous int64
	err = tx.QueryRowContext(ctx, "SELECT latest,previous FROM today_visits WHERE account_key=?", account).Scan(&latest, &previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	at := max(now.Unix(), latest) // a clock set back changes nothing
	if at-latest >= int64(visitGap/time.Second) {
		previous = latest
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO today_visits(account_key,latest,previous) VALUES(?,?,?)
		ON CONFLICT(account_key) DO UPDATE SET latest=excluded.latest, previous=excluded.previous`, account, at, previous); err != nil {
		return 0, err
	}
	return previous, tx.Commit()
}

// todayVisit answers with the end of the viewer's last visit, in Unix seconds.
func (s *Service) todayVisit(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Dashboard-Request") != "1" || !sameOrigin(r) {
		sendJSON(w, http.StatusForbidden, map[string]string{"error": "Cross-site update blocked"})
		return
	}
	account := s.authenticatedAccountKey(currentViewer(r))
	if account == "" || s.addresses == nil {
		// Without sign-in there are no connected apps, so nothing is new.
		sendJSON(w, http.StatusOK, map[string]int64{"since": 0})
		return
	}
	since, err := s.addresses.settings.visit(r.Context(), account, time.Now())
	if err != nil {
		slog.Error("today: note a visit", "error", err)
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "Could not check what is new."})
		return
	}
	sendJSON(w, http.StatusOK, map[string]int64{"since": since})
}
