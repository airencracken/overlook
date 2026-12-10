// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"testing"
	"testing/quick"
)

// healthVersion is the version shape app health and comfylib's health
// package accept in a Comfyware-Version header.
var healthVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,31}$`)

func buildInfo(settings ...string) *debug.BuildInfo {
	info := &debug.BuildInfo{}
	for i := 0; i+1 < len(settings); i += 2 {
		info.Settings = append(info.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
	}
	return info
}

func TestUnstampedBuildsReportADevelopmentVersion(t *testing.T) {
	revision := "0123456789abcdef0123456789abcdef01234567"
	for _, test := range []struct {
		name, stamped string
		info          *debug.BuildInfo
		ok            bool
		want          string
	}{
		{"release", "0.7.0", buildInfo("vcs.revision", revision), true, "0.7.0"},
		{"no build info", "", nil, false, "dev"},
		{"no revision", "", buildInfo(), true, "dev"},
		{"clean checkout", "", buildInfo("vcs.revision", revision, "vcs.modified", "false"), true, "dev+0123456789ab"},
		{"edited checkout", "", buildInfo("vcs.revision", revision, "vcs.modified", "true"), true, "dev+0123456789ab.dirty"},
		{"short revision", "", buildInfo("vcs.revision", "abc"), true, "dev"},
		{"odd revision", "", buildInfo("vcs.revision", "ZZZZZZZZZZZZZZZZ"), true, "dev"},
	} {
		got := describeVersion(test.stamped, test.info, test.ok)
		if got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
		if !healthVersion.MatchString(got) {
			t.Errorf("%s: %q does not fit the health version shape", test.name, got)
		}
	}
	if version != "" {
		t.Fatalf("the source still names a release version: %q", version)
	}
}

func TestDevelopmentVersionsAlwaysFitTheHealthShape(t *testing.T) {
	property := func(revision string, modified bool) bool {
		flag := "false"
		if modified {
			flag = "true"
		}
		got := describeVersion("", buildInfo("vcs.revision", revision, "vcs.modified", flag), true)
		return healthVersion.MatchString(got) && strings.HasPrefix(got, "dev")
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
}

// TestBuiltBinaryVersion builds the program twice, as a developer and as the
// release script does, and checks what --version prints.
func TestBuiltBinaryVersion(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	directory := t.TempDir()
	for _, test := range []struct {
		flags []string
		want  *regexp.Regexp
	}{
		{nil, regexp.MustCompile(`^dev(\+[0-9a-f]{12}(\.dirty)?)?$`)},
		{[]string{"-ldflags", "-X main.version=9.8.7"}, regexp.MustCompile(`^9\.8\.7$`)},
	} {
		binary := filepath.Join(directory, "overlook")
		args := append([]string{"build", "-o", binary}, test.flags...)
		build := exec.Command("go", append(args, ".")...)
		build.Env = os.Environ()
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, output)
		}
		output, err := exec.Command(binary, "--version").Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(output)); !test.want.MatchString(got) || !healthVersion.MatchString(got) {
			t.Errorf("go build %v reported %q", test.flags, got)
		}
	}
}
