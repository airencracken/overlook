// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"

	"github.com/airencracken/overlook/internal/dashboard"
)

func TestAccountCommands(t *testing.T) {
	dir := t.TempDir()
	users := filepath.Join(dir, "users")
	hash, err := bcrypt.GenerateFromPassword([]byte("previous named password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(users, []byte("owner:"+string(hash)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config := []string{"-data-dir", dir, "-users-file", users}
	var out bytes.Buffer
	if err := manageAccounts("list-users", config, &out); err != nil || out.String() != "owner\n" {
		t.Fatalf("unexpected list %q, %v", out.String(), err)
	}
	lock, err := lockData(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = manageAccounts("rename-user", append(slices.Clone(config), "owner", "newuser"), &out)
	lock.Close()
	if err == nil || !strings.Contains(err.Error(), "another process") {
		t.Fatal("rename did not reject a running server")
	}
	out.Reset()
	if err := manageAccounts("rename-user", append(slices.Clone(config), "owner", "newuser"), &out); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "input")
	if err := os.WriteFile(input, []byte("new private password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	args := append(slices.Clone(config), "-password-file", input, "newuser")
	if err := manageAccounts("reset-password", args, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "new private password") || strings.Contains(out.String(), "$2") {
		t.Fatal("credential material reached stdout")
	}
	data, err := os.ReadFile(users)
	if err != nil || !strings.HasSuffix(string(data), ":owner\n") {
		t.Fatal("credential CLI lost the account key", err)
	}
}

func TestResetSinglePassword(t *testing.T) {
	t.Setenv("OVERLOOK_USERS_FILE", "")
	dir := t.TempDir()
	target, source := filepath.Join(dir, "password"), filepath.Join(dir, "replacement")
	for path, value := range map[string]string{target: "old single-user password\n", source: "new single-user password\n"} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := manageAccounts("reset-password",
		[]string{"-data-dir", dir, "-owner-password-file", target, "-password-file", source, "owner"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(target)
	if err != nil || string(raw) != "new single-user password\n" {
		t.Fatal("single user password was not updated", err)
	}
}

func TestAccountCommandsLeavePendingRequestsAlone(t *testing.T) {
	dir := t.TempDir()
	users := filepath.Join(dir, "users")
	hash, err := bcrypt.GenerateFromPassword([]byte("previous named password"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(users, []byte("owner:"+string(hash)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	settings, err := dashboard.OpenSettings(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"INSERT INTO registered_accounts(username,account_key,password_hash) VALUES('member','member-aaaaaaaaaaaaaaaaaaaaaaaa','" + string(hash) + "')",
		"INSERT INTO registered_accounts(username,account_key,password_hash,join_nonce,join_requested_at) VALUES('asker','member-bbbbbbbbbbbbbbbbbbbbbbbb','" + string(hash) + "','" + strings.Repeat("ab", 16) + "',1)",
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	config := []string{"-data-dir", dir, "-users-file", users}
	var out bytes.Buffer
	if err := manageAccounts("list-users", config, &out); err != nil || out.String() != "member\nowner\n" {
		t.Fatalf("list-users = %q, %v; a pending request is not an account", out.String(), err)
	}
	for _, args := range [][]string{{"rename-user", "member", "asker"}, {"rename-user", "owner", "asker"}} {
		if err := manageAccounts(args[0], append(slices.Clone(config), args[1:]...), &out); err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Errorf("%v onto a pending request's name = %v", args, err)
		}
	}
	for _, command := range []string{"remove-user", "rename-user"} {
		args := append(slices.Clone(config), "asker")
		if command == "rename-user" {
			args = append(args, "other")
		}
		if err := manageAccounts(command, args, &out); err == nil || !strings.Contains(err.Error(), "unknown Overlook account") {
			t.Errorf("%s on a pending request = %v", command, err)
		}
	}
}
