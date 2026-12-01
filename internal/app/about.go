package app

import (
	"runtime/debug"
	"strings"
)

// Tagline is the one-line description shown on the about screen.
const Tagline = "a keyboard-first terminal UI for GitLab"

// License and Copyright are the notice of the project; a test checks both
// against the NOTICE file.
const (
	License   = "Apache-2.0"
	Copyright = "2026 Yağız Küçükkambak"
)

// repoURL is the one place that names the repository.
const repoURL = "https://gitlab.com/yagizkambak/glabby"

// Link is a labelled URL.
type Link struct{ Label, URL string }

// Links are the project's pages, in the order the about screen lists them.
func Links() []Link {
	return []Link{
		{"source", repoURL},
		{"issues", repoURL + "/-/issues"},
		{"changelog", repoURL + "/-/releases"},
	}
}

// commitLen is how many hex digits of the revision are shown.
const commitLen = 7

// Commit is the first 7 hex digits of the revision the binary was built from,
// or "" when the build carries none.
func Commit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return commitOf(info)
}

// commitOf reads vcs.revision from info. Anything that is not hex is ignored.
func commitOf(info *debug.BuildInfo) string {
	for _, s := range info.Settings {
		if s.Key != "vcs.revision" || len(s.Value) < commitLen {
			continue
		}
		rev := strings.ToLower(s.Value[:commitLen])
		if strings.Trim(rev, "0123456789abcdef") == "" {
			return rev
		}
	}
	return ""
}
