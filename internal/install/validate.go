package install

import (
	"regexp"
	"strconv"
	"strings"

	"gitlab.com/yagizkambak/glabby/internal/config"
)

const maxValue = 255

var (
	segRe  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+-]*$`)
	typeRe = regexp.MustCompile(`^[a-z0-9_]+$`)
	// No IPv6 literal: a "[" in a copied command is a shell glob in zsh.
	hostRe   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?(?::([0-9]{1,5}))?$`)
	tagRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	digestRe = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	// Versions, each in the grammar of the tool that reads it.
	semverRe = regexp.MustCompile(`^\d{1,9}\.\d{1,9}\.\d{1,9}(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	helmRe   = regexp.MustCompile(`^v?\d{1,9}\.\d{1,9}\.\d{1,9}(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	nugetRe  = regexp.MustCompile(`^\d{1,9}\.\d{1,9}\.\d{1,9}(\.\d{1,9})?(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	pypiRe   = regexp.MustCompile(`^\d+(\.\d+)*((a|b|rc)\d+)?(\.post\d+)?(\.dev\d+)?(\+[A-Za-z0-9]+([._-][A-Za-z0-9]+)*)?$`)
	goVerRe  = regexp.MustCompile(`^v\d{1,9}\.\d{1,9}\.\d{1,9}(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+incompatible)?$`)
	conanRe  = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]*$`)
	tfNameRe = regexp.MustCompile(`^[a-z0-9-]+/[a-z0-9-]+$`)
	// Docker's path component: lower-case runs joined by ".", "_", "__" or "-"s.
	componentRe = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)
)

// validSegment accepts one path segment: no "/", no "..", no leading
// "-", "~", "." or "@", only [A-Za-z0-9._+-].
func validSegment(v string) bool {
	return len(v) <= maxValue && segRe.MatchString(v) && !strings.Contains(v, "..")
}

// validPath accepts one or more valid segments joined by single "/".
func validPath(v string) bool {
	if len(v) > maxValue {
		return false
	}
	for _, s := range strings.Split(v, "/") {
		if !validSegment(s) {
			return false
		}
	}
	return true
}

// validHost accepts host[:port] as config.NormalizeHost returns it.
func validHost(h string) bool {
	m := hostRe.FindStringSubmatch(h)
	if m == nil || len(h) > maxValue || strings.Contains(h, "..") {
		return false
	}
	if m[1] == "" {
		return true
	}
	n, err := strconv.Atoi(m[1])
	return err == nil && n >= 1 && n <= 65535
}

// validImageAddress checks host[:port][/prefix]/path as Docker reads it.
func validImageAddress(a string) bool {
	if len(a) > maxValue {
		return false
	}
	parts := strings.Split(a, "/")
	if len(parts) < 2 {
		return false
	}
	if strings.HasPrefix(parts[0], "[") { // IPv6: zsh globs "["
		return false
	}
	// An empty first segment normalises to "" without error; refuse it here.
	if h, err := config.NormalizeRegistryHost(parts[0]); err != nil || h == "" || h != parts[0] {
		return false
	}
	for _, c := range parts[1:] {
		if !componentRe.MatchString(c) {
			return false
		}
	}
	return true
}

// archiveSuffixes: npm and pip read "foo@1.0.0-x.tgz" and "foo==1.0+x.tar" as
// local files (pip's whole list, which includes npm's).
var archiveSuffixes = []string{
	".zip", ".whl", ".egg", ".tar", ".tar.gz", ".tgz", ".tar.bz2", ".tbz", ".tar.xz", ".txz", ".tlz", ".tar.lz", ".tar.lzma",
}

// namesArchive reports whether v ends like a local archive file.
func namesArchive(v string) bool {
	l := strings.ToLower(v)
	for _, s := range archiveSuffixes {
		if strings.HasSuffix(l, s) {
			return true
		}
	}
	return false
}

func validPyPI(v string) bool { return pypiRe.MatchString(v) && !namesArchive(v) }

// validMavenVersion refuses what the build tool resolves at run time.
func validMavenVersion(v string) bool {
	l := strings.ToLower(v)
	return !strings.HasSuffix(v, "+") && l != "latest" && l != "release" && !strings.HasPrefix(l, "latest.")
}

// hostOnly drops the port of a validated host.
func hostOnly(h string) string {
	if i := strings.IndexByte(h, ':'); i >= 0 {
		return h[:i]
	}
	return h
}
