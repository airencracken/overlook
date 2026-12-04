// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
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
