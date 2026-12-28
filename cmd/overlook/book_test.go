// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBookCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	export := filepath.Join(dir, "songs.json")
	if err := os.WriteFile(export, []byte(`{"format":"songstead-account","user":{"id":1,"username":"june"},"recommendations":[{"SenderID":1,"Title":"Moon River","CreatedAt":1789853000}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.txt")
	if err := os.WriteFile(other, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "book")
	for name, args := range map[string][]string{
		"no folder": {export}, "no exports": {"--out", out}, "zone": {"--out", out, "--timezone", "Mars/Base", export},
		"missing file": {"--out", out, filepath.Join(dir, "none")}, "not an export": {"--out", out, other},
		"empty year": {"--out", out, "--year", "1999", export}, "no title": {"--out", out, "--year", "2026", "--title", " ", export},
	} {
		if err := makeBook(args, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Lstat(out); !os.IsNotExist(err) {
			t.Fatalf("%s: left a folder behind", name)
		}
	}
	var said bytes.Buffer
	if err := makeBook([]string{"--out", out, "--year", "2026", "--timezone", "UTC", export}, &said, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(filepath.Join(out, "index.html"))
	if err != nil || !strings.Contains(string(page), "Moon River") || !strings.Contains(said.String(), "Songstead from june") {
		t.Errorf("%v %s", err, said.String())
	}
	if err := makeBook([]string{"--help"}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Error(err)
	}
}
