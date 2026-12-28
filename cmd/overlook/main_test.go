// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"flag"
	"os"
	"strings"
	"testing"
)

func TestConfigurationSurvivesRename(t *testing.T) {
	t.Setenv("HEARTHSTEAD_APPS", "legacy")
	t.Setenv("OVERLOOK_APPS", "")
	if value := setting("APPS", "default"); value != "legacy" {
		t.Fatalf("legacy settings were lost: %q", value)
	}
	t.Setenv("OVERLOOK_APPS", "current")
	if value := setting("APPS", "default"); value != "current" {
		t.Fatalf("current settings should take precedence: %q", value)
	}
	t.Setenv("OVERLOOK_APPS", "")
	t.Setenv("HEARTHSTEAD_APPS", "")
	if value := setting("APPS", "default"); value != "default" {
		t.Fatalf("default settings were lost: %q", value)
	}
}

func TestTrustedProxiesSetting(t *testing.T) {
	for value, want := range map[string]int{"": 0, "  ": 0, "127.0.0.1/32, ::1": 2, "10.1.2.3/8": 1, "::ffff:192.0.2.1": 1} {
		t.Setenv("OVERLOOK_TRUSTED_PROXIES", value)
		resolver, err := trustedProxies()
		if err != nil || len(resolver.Trusted) != want {
			t.Errorf("%q: %v, %v; want %d prefixes", value, resolver.Trusted, err, want)
		}
	}
	for _, value := range []string{"nope", "10.0.0.0/33", "127.0.0.1:80", "127.0.0.1,", "fe80::1%eth0", "*"} {
		t.Setenv("OVERLOOK_TRUSTED_PROXIES", value)
		if _, err := trustedProxies(); err == nil || !strings.Contains(err.Error(), "OVERLOOK_TRUSTED_PROXIES") {
			t.Errorf("%q was accepted: %v", value, err)
		}
	}
}

func TestHomeHTTPRefusesTypingMistakes(t *testing.T) {
	flags, args := flag.CommandLine, os.Args
	t.Cleanup(func() { flag.CommandLine, os.Args = flags, args })
	flag.CommandLine, os.Args = flag.NewFlagSet("overlook", flag.ContinueOnError), []string{"overlook"}
	t.Setenv("OVERLOOK_DATA_DIR", t.TempDir())
	t.Setenv("OVERLOOK_HOME_HTTP", "yes")
	if err := run(); err == nil || !strings.Contains(err.Error(), "OVERLOOK_HOME_HTTP") {
		t.Fatal(err)
	}
}
