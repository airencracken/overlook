//go:build no_ssh

// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import "testing"

func TestSSHDisabledBuild(t *testing.T) {
	var app *Service
	listener, err := app.NewSSHServer("")
	if listener != nil || err == nil {
		t.Fatal("an SSH listener was available with SSH support disabled")
	}
}
