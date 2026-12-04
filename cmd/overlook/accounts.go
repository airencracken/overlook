// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/airencracken/comfylib/password"

	"github.com/airencracken/overlook/internal/dashboard"
)

func manageAccounts(command string, args []string, out io.Writer) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	usersFile := flags.String("users-file", option("OVERLOOK_USERS_FILE", ""), "private named accounts file")
	ownerFile := flags.String("owner-password-file", setting("PASSWORD_FILE", ""), "private single-owner credentials file")
	data := flags.String("data-dir", setting("DATA_DIR", "./data"), "dashboard data directory")
	var source *password.Source
	if command == "reset-password" {
		source = password.Flags(flags)
	}
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	argCount := map[string]int{"list-users": 0, "rename-user": 2, "reset-password": 1}[command]
	if flags.NArg() != argCount {
		usage := map[string]string{"list-users": "", "rename-user": " OLD_USERNAME NEW_USERNAME", "reset-password": " USERNAME"}[command]
		return fmt.Errorf("usage: overlook %s [flags]%s", command, usage)
	}

	if command == "list-users" {
		names, err := accountNames(*usersFile, *ownerFile)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, strings.Join(names, "\n"))
		return err
	}

	if command == "rename-user" && *usersFile == "" {
		return errors.New("rename-user requires OVERLOOK_USERS_FILE or -users-file")
	}
	lock, err := lockData(*data)
	if err != nil {
		return err
	}
	defer lock.Close()
	name := flags.Arg(0)
	if command == "rename-user" {
		next := flags.Arg(1)
		if err := dashboard.ChangeAccount(*usersFile, name, next, ""); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "Renamed %s to %s. Start Overlook to sign in with the new username.\n", name, next)
		return err
	}
	names, err := accountNames(*usersFile, *ownerFile)
	if err != nil {
		return err
	}
	if !slices.Contains(names, name) {
		return fmt.Errorf("unknown Overlook account %q", name)
	}
	secret, err := source.Read(os.Stdin, os.Stderr)
	if err != nil {
		return err
	}
	if *usersFile == "" {
		err = dashboard.ResetOwnerPassword(*ownerFile, secret)
	} else {
		err = dashboard.ChangeAccount(*usersFile, name, name, secret)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Updated the password for %s. Start Overlook to sign in.\n", name)
	return err
}

func accountNames(usersFile, ownerFile string) ([]string, error) {
	if usersFile != "" {
		return dashboard.AccountNames(usersFile)
	}
	if ownerFile == "" {
		return nil, errors.New("configure OVERLOOK_USERS_FILE or OVERLOOK_PASSWORD_FILE")
	}
	return []string{"owner"}, nil
}
