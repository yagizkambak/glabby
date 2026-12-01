// Package app holds the application identity shared by every package, and the
// environment its child processes get.
package app

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// Name is the single source of the application name.
const Name = "glabby"

// Version is set at build time via -ldflags "-X .../internal/app.Version=...".
// A build without it (go install module@version) takes the module version Go
// recorded in the binary, without the leading "v".
var Version = "dev"

func init() {
	if info, ok := debug.ReadBuildInfo(); ok {
		Version = resolveVersion(Version, info.Main.Version)
	}
}

// moduleVersion is a semantic version as Go records it for the main module,
// including pseudo-versions and a "+dirty" suffix.
var moduleVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

// resolveVersion keeps a version set by -ldflags and replaces the default
// "dev" with the recorded module version when there is a valid one.
func resolveVersion(set, module string) string {
	if set != "dev" || !moduleVersion.MatchString(module) {
		return set
	}
	return strings.TrimPrefix(module, "v")
}
