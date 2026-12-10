// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
)

const maxCalendarSources = 8

type calendarChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type calendarSource struct {
	calendarChoice
	Address string `json:"address"`
}

var (
	errCalendarMissing = errors.New("Calendar connection not found.")
	errCalendarLimit   = errors.New("You can connect up to eight calendars.")
	errCalendarAddress = errors.New("Enter a public HTTPS or webcal calendar address.")
	errCalendarLabel   = errors.New("Enter a calendar name up to 64 characters.")
	// errCalendarControl refuses a name with a control character, which is
	// not a length problem.
	errCalendarControl = errors.New( //nolint:staticcheck // ST1005: user-facing sentence.
		"Remove line breaks, tabs, and other control characters from the calendar name.")
)

func calendarAddress(raw string) (*url.URL, error) {
	if scheme, rest, ok := strings.Cut(raw, "://"); ok && strings.EqualFold(scheme, "webcal") {
		raw = "https://" + rest
	}
	u, err := feedAddress(raw)
	if err != nil || u.Scheme != "https" || u.Fragment != "" || u.RawFragment != "" || (u.Port() != "" && u.Port() != "443") {
		return nil, errCalendarAddress
	}
	return u, nil
}

type CalendarConnections struct {
	db *sql.DB
}

func (c *CalendarConnections) sources(ctx context.Context, account string) ([]calendarSource, error) {
	rows, err := c.db.QueryContext(ctx,
		"SELECT id,label,address FROM calendar_connections WHERE account_key=? ORDER BY label COLLATE NOCASE,id", account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sources []calendarSource
	for rows.Next() {
		var source calendarSource
		if err := rows.Scan(&source.ID, &source.Label, &source.Address); err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	return sources, rows.Err()
}

// The dashboard and its portable export contain only the generated IDs.
func (c *CalendarConnections) update(ctx context.Context, account, action, id, label, address string) error {
	if action == "save" {
		if controlText(label, false) {
			return errCalendarControl
		}
		if !textOK(label, 64, false, false) {
			return errCalendarLabel
		}
		if address != "" || id == "" {
			u, err := calendarAddress(address)
			if err != nil {
				return err
			}
			address = u.String()
		}
	}
	var result sql.Result
	var err error
	switch {
	case action == "remove":
		result, err = c.db.ExecContext(ctx, "DELETE FROM calendar_connections WHERE account_key=? AND id=?", account, id)
	case action == "save" && id != "":
		result, err = c.db.ExecContext(ctx, `UPDATE calendar_connections SET label=?, address=coalesce(nullif(?,''),address)
			WHERE account_key=? AND id=?`, label, address, account, id)
	case action == "save":
		var key [16]byte
		rand.Read(key[:])
		result, err = c.db.ExecContext(ctx, `INSERT INTO calendar_connections(account_key,id,label,address)
			SELECT ?,?,?,? WHERE (SELECT count(*) FROM calendar_connections WHERE account_key=?) < ?`,
			account, "cal-"+hex.EncodeToString(key[:]), label, address, account, maxCalendarSources)
	default:
		return errCalendarMissing
	}
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 0 {
		return err
	}
	if id == "" && action == "save" {
		return errCalendarLimit
	}
	return errCalendarMissing
}

func (c *CalendarConnections) choices(ctx context.Context, account string) ([]calendarChoice, error) {
	rows, err := c.db.QueryContext(ctx,
		"SELECT id,label FROM calendar_connections WHERE account_key=? ORDER BY label COLLATE NOCASE,id", account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	choices := []calendarChoice{}
	for rows.Next() {
		var choice calendarChoice
		if err := rows.Scan(&choice.ID, &choice.Label); err != nil {
			return nil, err
		}
		choices = append(choices, choice)
	}
	return choices, rows.Err()
}
