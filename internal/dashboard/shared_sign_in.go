// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/airencracken/comfylib/connect"
	sharedoidc "github.com/airencracken/comfylib/oidc"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
	_ "modernc.org/sqlite"
)

// OpenSharedSignIn enables account linking when all of the OIDC settings are present.
// The caller holds the data-directory lock and closes the returned database on shutdown.
func OpenSharedSignIn(dataDir, baseURL string, accounts *Accounts) (*sql.DB, error) {
	const prefix = "OVERLOOK_"
	issuer := os.Getenv(prefix + "SHARED_ISSUER")
	id := os.Getenv(prefix + "SHARED_CLIENT_ID")
	secret := os.Getenv(prefix + "SHARED_CLIENT_SECRET")
	if issuer == "" && id == "" && secret == "" {
		return nil, nil
	}
	if issuer == "" || strings.TrimSpace(id) == "" || strings.TrimSpace(secret) == "" {
		return nil, errors.New("shared sign-in requires OVERLOOK_SHARED_ISSUER, OVERLOOK_SHARED_CLIENT_ID, and OVERLOOK_SHARED_CLIENT_SECRET")
	}
	if accounts == nil {
		return nil, errors.New("shared sign-in requires named accounts in OVERLOOK_USERS_FILE")
	}
	if !validSharedBaseURL(baseURL, connect.ThisMachine) {
		return nil, errors.New("shared sign-in requires OVERLOOK_BASE_URL with an HTTPS origin or an HTTP loopback origin")
	}
	db, err := openIdentityDB(dataDir)
	if err != nil {
		return nil, err
	}
	usersByKey := make(map[string]account, len(accounts.users))
	for name, user := range accounts.users {
		usersByKey[user.accountKey(name)] = user
	}
	if _, err := syncIdentityUsers(db, usersByKey); err != nil {
		db.Close()
		return nil, err
	}
	auth, err := sharedoidc.FromEnvironment(prefix, baseURL, db, suite.AuthHooks{
		Current: func(r *http.Request) (int64, string) {
			user, ok := accounts.lookup(r)
			if !ok {
				return 0, ""
			}
			cookie, _ := r.Cookie(sessionCookie)
			key := user.accountKey()
			var id int64
			err := db.QueryRowContext(r.Context(), "SELECT id FROM users WHERE username=?", key).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				// A local account may have joined since the startup roster was synced.
				err = db.QueryRowContext(r.Context(), `INSERT INTO users(username) VALUES(?)
					ON CONFLICT(username) DO UPDATE SET username=excluded.username RETURNING id`, key).Scan(&id)
			}
			if err != nil {
				return 0, ""
			}
			return id, cookie.Value
		},
		CSRF: func(r *http.Request) (string, string) {
			cookie, err := r.Cookie(sessionCookie)
			if err != nil {
				return "csrf", ""
			}
			return "csrf", token.SessionCSRF(cookie.Value, "overlook-shared-sign-in")
		},
		SignIn: func(w http.ResponseWriter, r *http.Request, id int64) (string, error) {
			var key string
			if err := db.QueryRowContext(r.Context(), "SELECT username FROM users WHERE id=?", id).Scan(&key); err != nil ||
				!accounts.issue(w, r, accounts.nameForKey(key)) {
				return "", errors.New("local account or session unavailable")
			}
			return "/", nil
		},
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	accounts.shared = auth
	return db, nil
}

func validSharedBaseURL(raw string, plain connect.PlainHTTP) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.ContainsAny(u.Host, "\\%") ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || u.RawPath != "" ||
		(u.Path != "" && u.Path != "/") {
		return false
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return false
		}
	}
	return u.Scheme == "https" || (u.Scheme == "http" && plain.Allows(u.Host))
}

func openIdentityDB(dataDir string) (*sql.DB, error) {
	return openDashboardDB(dataDir, "shared-identities.db")
}

func openDashboardDB(dataDir, name string) (*sql.DB, error) {
	path, err := filepath.Abs(filepath.Join(dataDir, name))
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		if err := file.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("%s must be a private regular file", name)
	}
	fileURL := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)"}
	if name == settingsFile {
		fileURL.RawQuery += "&_pragma=busy_timeout(5000)"
	}
	db, err := sql.Open("sqlite", fileURL.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func syncIdentityUsers(db *sql.DB, users map[string]account) (map[string]int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL UNIQUE)"); err != nil {
		return nil, err
	}
	rows, err := tx.Query("SELECT id, username FROM users")
	if err != nil {
		return nil, err
	}
	ids := make(map[string]int64, len(users))
	var removed []int64
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, err
		}
		if _, exists := users[name]; exists {
			ids[name] = id
		} else {
			removed = append(removed, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range removed {
		if _, err := tx.Exec("DELETE FROM users WHERE id=?", id); err != nil {
			return nil, err
		}
	}
	for name := range users {
		if ids[name] != 0 {
			continue
		}
		result, err := tx.Exec("INSERT INTO users(username) VALUES(?)", name)
		if err != nil {
			return nil, err
		}
		ids[name], err = result.LastInsertId()
		if err != nil {
			return nil, err
		}
	}
	return ids, tx.Commit()
}

func (a *Accounts) registerSharedSignIn(mux *http.ServeMux) {
	sharedRoutes := http.NewServeMux()
	a.shared.Register(sharedRoutes)
	mux.Handle("/auth/shared/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && (!sameOrigin(r) || r.Header.Get("Sec-Fetch-Site") == "cross-site") {
			http.Error(w, "Cross-site request blocked", http.StatusForbidden)
			return
		}
		sharedRoutes.ServeHTTP(w, r)
	}))
}

func (a *Accounts) sharedSignInEnabled() bool { return a.shared != nil }
