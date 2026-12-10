// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/ssh"
)

type legacyTerminalAccess struct {
	tokens map[string]string
	keys   map[string]string
}

func readLegacyTerminalAccess(path string, accounts *Accounts, protected bool) (*legacyTerminalAccess, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := readPrivateFile(path, 64<<10)
	if err != nil {
		return nil, err
	}
	var config struct {
		Users []struct {
			Username    string   `json:"username"`
			TokenHashes []string `json:"tokenHashes"`
			SSHKeys     []string `json:"sshKeys"`
		} `json:"users"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&config) != nil || decoder.Decode(new(any)) != io.EOF || len(config.Users) == 0 || len(config.Users) > 128 {
		return nil, errors.New("invalid terminal access configuration")
	}
	access := &legacyTerminalAccess{tokens: make(map[string]string), keys: make(map[string]string)}
	seen := make(map[string]bool)
	for _, user := range config.Users {
		name := user.Username
		known := protected && name == "owner"
		if accounts != nil {
			known = accounts.nameForKey(name) != ""
		}
		if !known || seen[name] || len(user.TokenHashes)+len(user.SSHKeys) == 0 || len(user.TokenHashes)+len(user.SSHKeys) > 16 {
			return nil, fmt.Errorf("invalid terminal credentials for account %q", name)
		}
		seen[name] = true
		for _, hash := range user.TokenHashes {
			if !tokenShape(hash) || access.tokens[hash] != "" {
				return nil, errors.New("invalid or repeated terminal token digest")
			}
			access.tokens[hash] = name
		}
		for _, rawKey := range user.SSHKeys {
			fingerprint, err := parsePublicKey(rawKey)
			if err != nil {
				return nil, err
			}
			if access.keys[fingerprint] != "" {
				return nil, errors.New("repeated SSH public key")
			}
			access.keys[fingerprint] = name
		}
	}
	return access, nil
}

func parsePublicKey(raw string) (string, error) {
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil || len(options) != 0 || strings.ContainsAny(raw, "\r\n") || len(rest) != 0 {
		return "", errors.New("enter one SSH public key without options")
	}
	if _, certificate := key.(*ssh.Certificate); certificate {
		return "", errors.New("enter a raw SSH public key")
	}
	return ssh.FingerprintSHA256(key), nil
}

func tokenShape(value string) bool {
	if len(value) != token.Size*2 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func ReadTerminalToken(path string) (string, error) {
	raw, err := readPrivateFile(path, 256)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(raw))
	if !tokenShape(value) {
		return "", errors.New("invalid terminal token")
	}
	return value, nil
}

func (s *Service) accountViewer(name string) (viewer, bool) {
	if s.accounts != nil {
		account, ok := s.accounts.findAccount(name)
		return viewer{Store: account.store, Name: name, key: account.accountKey(name)}, ok
	}
	if s.protected && name == "owner" {
		return viewer{Store: s.owner, Name: name}, true
	}
	return viewer{}, false
}

// bearerToken returns the credential from an Authorization header that uses
// the Bearer scheme. The scheme name is case-insensitive (RFC 7235), and it
// must be followed by exactly one space and a single token.
func bearerToken(header string) (string, bool) {
	scheme, value, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || value == "" || strings.ContainsAny(value, " \t") {
		return "", false
	}
	return value, true
}

func (s *Service) tokenViewer(r *http.Request) (viewer, bool) {
	if s.terminal == nil || len(r.Header.Values("Authorization")) != 1 {
		return viewer{}, false
	}
	value, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok || !tokenShape(value) {
		return viewer{}, false
	}
	key, _ := s.terminal.lookup(r.Context(), "token", token.Hash(value))
	if s.accounts != nil {
		return s.accountViewer(s.accounts.nameForKey(key))
	}
	return s.accountViewer(key)
}

func terminalUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="Overlook terminal"`)
	http.Error(w, "Use a terminal access token or sign in to Overlook.", http.StatusUnauthorized)
}
