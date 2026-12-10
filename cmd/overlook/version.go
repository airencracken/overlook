// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"runtime/debug"
)

// version is stamped by release builds with -ldflags "-X main.version=X.Y.Z".
// A plain go build leaves it empty, and programVersion reports a development
// version instead of a release number the binary was never built as.
var version string

// developmentVersion is reported by builds that were not stamped.
const developmentVersion = "dev"

func programVersion() string {
	info, ok := debug.ReadBuildInfo()
	return describeVersion(version, info, ok)
}

// describeVersion returns the stamped release version, or "dev" followed by
// the commit the binary was built from when Go recorded one, such as
// dev+1a2b3c4d5e6f or dev+1a2b3c4d5e6f.dirty. The result always fits the
// shape app health accepts for a Comfyware-Version header.
func describeVersion(stamped string, info *debug.BuildInfo, ok bool) string {
	if stamped != "" {
		return stamped
	}
	if !ok || info == nil {
		return developmentVersion
	}
	var revision string
	var modified bool
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if len(revision) < 12 || !hexadecimal(revision) {
		return developmentVersion
	}
	described := developmentVersion + "+" + revision[:12]
	if modified {
		described += ".dirty"
	}
	return described
}

func hexadecimal(value string) bool {
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return value != ""
}
