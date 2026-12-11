// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"net/url"
	"strings"

	"github.com/airencracken/comfylib/suite"
)

type appSearch struct {
	ID, Name    string
	SearchURL   string
	Shortcut    string
	ShortcutURL string
	ExploreURL  string
}

func appSearches(apps []suite.App) []appSearch {
	var searches []appSearch
	for _, app := range apps {
		base, err := url.Parse(app.URL)
		if err != nil || base.Hostname() == "" || (base.Scheme != "http" && base.Scheme != "https") ||
			base.User != nil || base.RawQuery != "" || base.Fragment != "" {
			continue
		}
		base.ForceQuery = false
		switch app.ID {
		case "imvault":
			searches = append(searches, appSearch{
				ID: app.ID, Name: app.Name(), SearchURL: base.JoinPath("gallery").String(),
				ExploreURL: base.JoinPath("moments").String(), Shortcut: "Imvault albums", ShortcutURL: base.JoinPath("albums").String(),
			})
		case "tidings":
			// Keep any proxy path prefix and ensure the reader's root ends in a slash.
			base.Path = strings.TrimRight(base.Path, "/") + "/"
			if base.RawPath != "" {
				base.RawPath = strings.TrimRight(base.RawPath, "/") + "/"
			}
			radar := base.JoinPath("radar").String()
			base.RawQuery = "view=search"
			search := base.String()
			base.RawQuery = "view=saved"
			searches = append(searches, appSearch{
				ID: app.ID, Name: app.Name(), SearchURL: search,
				ExploreURL: radar, Shortcut: "Saved stories", ShortcutURL: base.String(),
			})
		}
	}
	return searches
}
