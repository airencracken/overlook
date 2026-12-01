// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import "testing"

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
