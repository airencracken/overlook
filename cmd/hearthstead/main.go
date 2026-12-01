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

	"github.com/airencracken/comfylib/suite"
	"github.com/gofrs/flock"

	"github.com/airencracken/hearthstead/internal/dashboard"
)

var version = "0.1.0-dev"

func option(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func run() error {
	address := flag.String("addr", option("HEARTHSTEAD_ADDR", "127.0.0.1:8086"), "listen address")
	data := flag.String("data-dir", option("HEARTHSTEAD_DATA_DIR", "./data"), "dashboard data directory")
	showVersion := flag.Bool("version", false, "print the program version")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}

	var password string
	if file := os.Getenv("HEARTHSTEAD_PASSWORD_FILE"); file != "" {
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
		password = strings.TrimRight(string(raw), "\r\n")
		if len(password) < 12 || strings.ContainsAny(password, "\r\n\x00") {
			return errors.New("use a password of at least 12 bytes on one line")
		}
	}
	if password == "" && !dashboard.Loopback(*address) {
		return errors.New("set HEARTHSTEAD_PASSWORD_FILE to listen outside loopback")
	}
	apps, err := suite.ParseApps(os.Getenv("HEARTHSTEAD_APPS"))
	if err != nil {
		return fmt.Errorf("HEARTHSTEAD_APPS: %w", err)
	}
	var links []dashboard.Link
	for _, app := range apps {
		links = append(links, dashboard.Link{Label: app.Name(), URL: app.URL})
	}

	if err := os.MkdirAll(*data, 0700); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(*data, ".lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("another process is using this data directory")
	}
	defer lock.Close()
	store, err := dashboard.Open(*data, links)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           dashboard.NewHandler(store, dashboard.Config{Password: password, Apps: apps}),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second,
	}
	slog.Info("Hearthstead is ready", "url", "http://"+listener.Addr().String(), "version", version)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func main() {
	if err := run(); err != nil {
		slog.Error("hearthstead", "error", err)
		os.Exit(1)
	}
}
