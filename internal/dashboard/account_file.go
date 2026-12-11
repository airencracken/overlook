// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/airencracken/comfylib/password"
	"golang.org/x/crypto/bcrypt"
)

const maxUsersFileBytes = 16 << 10

func readAccountFile(path string, limit int64) ([]byte, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return nil, nil, fmt.Errorf("the credentials file must be private, regular, and at most %d bytes", limit)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(info, current) || current.Mode().Perm()&0077 != 0 {
		return nil, nil, errors.New("the credentials file changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(raw)) > limit {
		return nil, nil, errors.New("the credentials file exceeds its size limit")
	}
	return raw, current, nil
}

func AccountNames(path string) ([]string, error) {
	raw, _, err := readAccountFile(path, maxUsersFileBytes)
	if err != nil {
		return nil, err
	}
	users, err := userHashes(string(raw))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(users))
	for name := range users {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// ChangeAccount atomically changes a named login while keeping the account's
// dashboard and credential bindings under its existing key. The caller holds
// the data directory lock used by the running service.
func ChangeAccount(path, previous, next, newPassword string) error {
	old, info, err := readAccountFile(path, maxUsersFileBytes)
	if err != nil {
		return err
	}
	users, err := userHashes(string(old))
	if err != nil {
		return err
	}
	user, found := users[previous]
	if !found {
		return fmt.Errorf("unknown Overlook account %q", previous)
	}
	if !ValidUsername(next) {
		return errors.New("use a username beginning with a lowercase letter and containing up to 32 lowercase letters, numbers, hyphens, or underscores")
	}
	if _, duplicate := users[next]; duplicate && next != previous {
		return fmt.Errorf("Overlook account %q already exists", next)
	}
	if newPassword != "" {
		if err := password.Validate(newPassword); err != nil {
			return err
		}
		user.hash, err = bcrypt.GenerateFromPassword([]byte(newPassword), bcryptCost)
		if err != nil {
			return err
		}
	}
	line := next + ":" + string(user.hash)
	if key := user.accountKey(previous); key != next {
		line += ":" + key
	}
	rows := strings.Split(string(old), "\n")
	for i, row := range rows {
		name, _, _ := strings.Cut(strings.TrimSpace(row), ":")
		if name == previous {
			rows[i] = line
			break
		}
	}
	updated := []byte(strings.Join(rows, "\n"))
	if len(updated) > maxUsersFileBytes {
		return errors.New("the updated users file exceeds 16 KiB")
	}
	return replaceAccountFile(path, info, old, updated, maxUsersFileBytes)
}

func ResetOwnerPassword(path, newPassword string) error {
	if err := password.Validate(newPassword); err != nil {
		return err
	}
	if strings.ContainsAny(newPassword, "\r\n") {
		return errors.New("use a password on one line")
	}
	old, info, err := readAccountFile(path, 1024)
	if err != nil {
		return err
	}
	return replaceAccountFile(path, info, old, []byte(newPassword+"\n"), 1024)
}

func replaceAccountFile(path string, info os.FileInfo, old, updated []byte, limit int64) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".overlook-credentials-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	owner := info.Sys().(*syscall.Stat_t)
	staged, err := file.Stat()
	if err != nil {
		return err
	}
	stagedOwner := staged.Sys().(*syscall.Stat_t)
	if stagedOwner.Uid != owner.Uid || stagedOwner.Gid != owner.Gid {
		if err := file.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	if err := file.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if _, err := file.Write(updated); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	current, latest, err := readAccountFile(path, limit)
	if err != nil {
		return err
	}
	if !os.SameFile(info, latest) || info.Mode() != latest.Mode() || !bytes.Equal(current, old) {
		return errors.New("the credentials file changed during the update")
	}
	return os.Rename(file.Name(), path)
}
