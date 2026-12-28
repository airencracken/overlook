// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/airencracken/comfylib/clientip"
	"github.com/airencracken/comfylib/connect"

	"github.com/airencracken/comfylib/password"
	"github.com/airencracken/comfylib/suite"
	"github.com/gofrs/flock"
	"golang.org/x/crypto/bcrypt"

	"github.com/airencracken/overlook/internal/dashboard"
)

func option(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func setting(suffix, fallback string) string {
	return option("OVERLOOK_"+suffix, option("HEARTHSTEAD_"+suffix, fallback))
}

func userHash(args []string) error {
	flags := flag.NewFlagSet("user-hash", flag.ContinueOnError)
	source := password.Flags(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || !dashboard.ValidUsername(flags.Arg(0)) {
		return errors.New("usage: overlook user-hash [password flags] USERNAME (lowercase letters, numbers, hyphens, or underscores)")
	}
	secret, err := source.Read(os.Stdin, os.Stderr)
	if err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), 12)
	if err != nil {
		return err
	}
	_, err = fmt.Printf("%s:%s\n", flags.Arg(0), hash)
	return err
}

// trustedProxies reads OVERLOOK_TRUSTED_PROXIES: the reverse proxies whose
// X-Forwarded-For names the visitor for the sign-in, registration and request
// limits. Empty trusts none, so the connecting address is the visitor.
func trustedProxies() (clientip.Resolver, error) {
	trusted, err := clientip.ParseTrusted(option("OVERLOOK_TRUSTED_PROXIES", ""), "OVERLOOK_TRUSTED_PROXIES")
	return clientip.Resolver{Trusted: trusted}, err
}

func run() error {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "user-hash":
			return userHash(os.Args[2:])
		case "list-users", "rename-user", "reset-password", "remove-user":
			return manageAccounts(os.Args[1], os.Args[2:], os.Stdout)
		case "once", "--once":
			return renderOnce(os.Args[2:], os.Stdout, os.Stderr)
		case "terminal-token":
			return terminalToken(os.Args[2:])
		case "book":
			return makeBook(os.Args[2:], os.Stdout, os.Stderr)
		}
	}
	address := flag.String("addr", setting("ADDR", "127.0.0.1:8086"), "listen address")
	data := flag.String("data-dir", setting("DATA_DIR", "./data"), "dashboard data directory")
	showVersion := flag.Bool("version", false, "print the program version")
	sshAddress := flag.String("ssh-addr", option("OVERLOOK_SSH_ADDR", ""), "optional SSH listen address")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "Usage: overlook [server flags] or overlook COMMAND [flags]")
		_, _ = fmt.Fprintln(flag.CommandLine.Output(), "Commands: once, list-users, reset-password, rename-user, remove-user, user-hash, terminal-token, book")
		fmt.Fprintln(flag.CommandLine.Output(), "Run overlook COMMAND --help for command options.")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println(programVersion())
		return nil
	}

	userFile := option("OVERLOOK_USERS_FILE", "")
	var secret string
	if file := setting("PASSWORD_FILE", ""); file != "" && userFile == "" {
		info, err := os.Stat(file)
		if err != nil {
			return fmt.Errorf("read the password file: %w", err)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1024 {
			return errors.New("the password file must be a private regular file of at most 1,024 bytes")
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read the password file: %w", err)
		}
		secret = strings.TrimRight(string(raw), "\r\n")
		if len(secret) < 12 || strings.ContainsAny(secret, "\r\n\x00") {
			return errors.New("use a password of at least 12 bytes on one line")
		}
	}
	if secret == "" && userFile == "" && !dashboard.Loopback(*address) {
		return errors.New("set OVERLOOK_USERS_FILE or OVERLOOK_PASSWORD_FILE to listen outside loopback")
	}
	proxies, err := trustedProxies()
	if err != nil {
		return err
	}
	plain, err := connect.ParsePlainHTTP("overlook", option("OVERLOOK_HOME_HTTP", ""))
	if err != nil {
		return err
	}
	apps, err := suite.ParseApps(setting("APPS", ""))
	if err != nil {
		return fmt.Errorf("OVERLOOK_APPS: %w", err)
	}
	providers, err := dashboard.ReadProviderProfiles(option("OVERLOOK_PROVIDERS_FILE", ""))
	if err != nil {
		return fmt.Errorf("OVERLOOK_PROVIDERS_FILE: %w", err)
	}
	taskSources, err := dashboard.ReadTaskSources(option("OVERLOOK_TASK_SOURCES_FILE", ""))
	if err != nil {
		return fmt.Errorf("OVERLOOK_TASK_SOURCES_FILE: %w", err)
	}
	tidingsTokens, err := dashboard.ReadTidingsTokens(option("OVERLOOK_TIDINGS_FILE", ""))
	if err != nil {
		return fmt.Errorf("OVERLOOK_TIDINGS_FILE: %w", err)
	}
	if tidingsTokens != nil && secret == "" && userFile == "" {
		return errors.New("configure Overlook sign-in before connecting a private Tidings shelf")
	}
	var links []dashboard.Link
	for _, app := range apps {
		links = append(links, dashboard.Link{Label: app.Name(), URL: app.URL})
	}

	lock, err := lockData(*data)
	if err != nil {
		return err
	}
	defer lock.Close()
	settings, err := dashboard.OpenSettings(context.Background(), *data)
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	defer settings.Close()
	store, err := settings.Owner(context.Background(), links)
	if err != nil {
		return err
	}
	config := dashboard.Config{Password: secret, Apps: apps, Providers: providers, TaskSources: taskSources, PlainHTTP: plain}
	baseURL := option("OVERLOOK_BASE_URL", "")
	if userFile != "" {
		config.Accounts, err = dashboard.OpenAccounts(userFile, store, links)
		if err != nil {
			return fmt.Errorf("OVERLOOK_USERS_FILE: %w", err)
		}
		config.Accounts.TrustProxies(proxies)
		config.Accounts.AllowPlainHTTP(plain)
		if err := config.Accounts.OpenRegistration(baseURL, option("OVERLOOK_ADMIN_USER", ""), links); err != nil {
			return fmt.Errorf("registration: %w", err)
		}
		// The shared household page needs more than one possible account.
		config.Shared, err = settings.SharedPage(context.Background())
		if err != nil {
			return fmt.Errorf("shared page: %w", err)
		}
	}
	config.Terminal, err = dashboard.OpenTerminalAccess(context.Background(), *data, option("OVERLOOK_TERMINAL_ACCESS_FILE", ""), config.Accounts, secret != "")
	if err != nil {
		return fmt.Errorf("terminal credentials: %w", err)
	}
	if config.Terminal != nil {
		defer config.Terminal.Close()
	}
	if config.Accounts != nil || secret != "" {
		config.Calendars = settings.CalendarConnections()
		config.Book, err = dashboard.OpenFamilyBook(*data)
		if err != nil {
			// The dashboard still works without it.
			slog.Error("the family book is unavailable", "error", err)
			config.Book = nil
		}
		// Connections are personal, so apps connect only with sign-in.
		config.Addresses = settings.AppAddresses(apps, tidingsTokens)
	}
	identityDB, err := dashboard.OpenSharedSignIn(*data, baseURL, config.Accounts)
	if err != nil {
		return fmt.Errorf("shared sign-in: %w", err)
	}
	if identityDB != nil {
		defer identityDB.Close()
	}
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		return err
	}
	defer listener.Close()
	service := dashboard.NewService(store, config)
	if err := service.OpenApps(context.Background()); err != nil {
		return fmt.Errorf("app addresses: %w", err)
	}
	done := make(chan error, 2)
	if *sshAddress != "" {
		key := option("OVERLOOK_SSH_HOST_KEY", filepath.Join(*data, "ssh-host-ed25519"))
		ssh, err := service.NewSSHServer(key)
		if err != nil {
			return fmt.Errorf("configure SSH: %w", err)
		}
		sshListener, err := net.Listen("tcp", *sshAddress)
		if err != nil {
			return fmt.Errorf("listen for SSH: %w", err)
		}
		defer sshListener.Close()
		defer ssh.Close()
		go func() { done <- ssh.Serve(sshListener) }()
		slog.Info("Overlook SSH is ready", "address", sshListener.Addr().String())
	}
	server := &http.Server{
		Handler:           service,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second,
	}
	slog.Info("Overlook is ready", "url", "http://"+listener.Addr().String(), "version", programVersion())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { done <- server.Serve(listener) }()
	var serveErr error
	select {
	case serveErr = <-done:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return errors.Join(serveErr, server.Shutdown(shutdown))
}

func lockData(data string) (*flock.Flock, error) {
	if err := os.MkdirAll(data, 0700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(data, ".lock"))
	locked, err := lock.TryLock()
	if err != nil {
		lock.Close()
		return nil, err
	}
	if !locked {
		lock.Close()
		return nil, errors.New("another process is using this data directory")
	}
	return lock, nil
}

func main() {
	if err := run(); err != nil {
		slog.Error("overlook", "error", err)
		os.Exit(1)
	}
}
