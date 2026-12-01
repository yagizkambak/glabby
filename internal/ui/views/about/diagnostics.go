package about

import (
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const none = "-"

// termPattern is what a TERM value looks like; anything else is not copied.
var termPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,31}$`)

// buildVersion is what the version of this build may look like: it is a
// constant of the build, so the pattern is wide ("0.5.0-preview", "dev",
// "v0.5.0+abc1234").
var buildVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,31}$`)

// The closed sets a diagnostics line may carry besides constants of the build.
var (
	sources = []string{"keyring", "GITLAB_TOKEN", "glab"}
	scopes  = []string{"api", "read_api"}
)

const unknown = "unknown"

// build is what the binary knows about itself: constants of the build.
type build struct {
	version, commit string
	goVersion       string
	goos, goarch    string
}

// thisBuild reads the running binary.
func thisBuild() build {
	return build{version: app.Version, commit: app.Commit(), goVersion: runtime.Version(), goos: runtime.GOOS, goarch: runtime.GOARCH}
}

// diag is everything the diagnostics read, so the text can be tested without a view.
type diag struct {
	build
	info          model.ServerInfo
	scope, source string
	width, height int
	term          string
	profile       termenv.Profile
	theme         string
}

// allowed returns v when it is one of set, else fallback.
func allowed(v string, set []string, fallback string) string {
	if slices.Contains(set, v) {
		return v
	}
	return fallback
}

// shownCommit is the commit to show, or "" when it is unknown or already part
// of the version after a "+".
func shownCommit(version, commit string) string {
	if _, meta, ok := strings.Cut(version, "+"); ok && strings.Contains(meta, commit) {
		return ""
	}
	return commit
}

// commitPart is " (<commit>)", or "" when there is no commit to show.
func commitPart(version, commit string) string {
	if c := shownCommit(version, commit); c != "" {
		return " (" + c + ")"
	}
	return ""
}

func depth(p termenv.Profile) string {
	switch p {
	case termenv.TrueColor:
		return "truecolor"
	case termenv.ANSI256:
		return "256"
	case termenv.ANSI:
		return "16"
	}
	return "ascii"
}

func themeName(name string) string {
	return allowed(name, theme.Names(), none)
}

// text is the three lines people paste into an issue. Every part is a
// constant of the build or was matched against an allow-list or a pattern, so
// no user, host, project, group, context name or path can get in.
func (d diag) text() string {
	gitlab := edition(d.info, false)
	if gitlab == "" {
		gitlab = none
	}
	term := none
	if termPattern.MatchString(d.term) {
		term = d.term
	}
	version := d.version
	if !buildVersion.MatchString(version) {
		version = none
	}
	return strings.Join([]string{
		app.Name + " " + version + commitPart(d.version, d.commit) + " " + d.goVersion + " " + d.goos + "/" + d.goarch,
		"gitlab " + gitlab + " · token " + allowed(d.scope, scopes, unknown) + " · " + allowed(d.source, sources, unknown),
		"terminal " + strconv.Itoa(d.width) + "x" + strconv.Itoa(d.height) + " " + term + " " + depth(d.profile) + " · theme " + themeName(d.theme),
	}, "\n")
}

// edition is "<version> <enterprise|community>" (capitalised when title is
// set), or "" when the server's version is not known.
func edition(info model.ServerInfo, title bool) string {
	v := model.SafeVersion(info.Version)
	if v == "" {
		return ""
	}
	name := "community"
	if info.Enterprise {
		name = "enterprise"
	}
	if title {
		name = strings.ToUpper(name[:1]) + name[1:]
	}
	return v + " " + name
}
