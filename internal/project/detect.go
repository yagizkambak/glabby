// Package project detects the GitLab project path from a git remote.
package project

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/config"
)

// ErrNotDetected is returned when no project path can be derived.
var ErrNotDetected = errors.New("project not detected")

const gitTimeout = 5 * time.Second

// hostOnly normalizes a configured host and drops the port (and the brackets
// of an IPv6 address, as url.URL.Hostname does). Userinfo never survives
// config.NormalizeHost.
func hostOnly(h string) string {
	h = config.NormalizeHost(h)
	if u, err := url.Parse("https://" + h); err == nil && h != "" {
		return u.Hostname()
	}
	return ""
}

// splitRemote returns the host and path parts of a URL or scp-like remote.
func splitRemote(remote string) (host, path string, ok bool) {
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return "", "", false
		}
		return u.Hostname(), u.Path, true
	}
	// scp-like: [user@]host:path
	i := strings.IndexByte(remote, ':')
	if i < 0 {
		return "", "", false
	}
	host, path = remote[:i], remote[i+1:]
	if j := strings.LastIndexByte(host, '@'); j >= 0 {
		host = host[j+1:]
	}
	return host, path, true
}

// sameHost compares two hosts ASCII-case-insensitively. Unicode folding is
// wrong here: strings.ToLower maps U+0130 to "i", so a remote on "gİtlab.com"
// would pass for gitlab.com. Any non-ASCII host never matches.
func sameHost(a, b string) bool {
	if a == "" || len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if x >= 0x80 || lowerASCII(x) != lowerASCII(y) {
			return false
		}
	}
	return true
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// FromRemoteURL extracts the "group/project" path from a git remote URL when
// the remote's host matches host.
func FromRemoteURL(remote, host string) (string, bool) {
	rhost, path, ok := splitRemote(strings.TrimSpace(remote))
	if !ok || !sameHost(rhost, hostOnly(host)) {
		return "", false
	}
	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.Trim(path, "/")
	segs := strings.Split(path, "/")
	if len(segs) < 2 {
		return "", false
	}
	for _, s := range segs {
		if !validSegment(s) {
			return "", false
		}
	}
	return path, true
}

// validSegment reports whether s is a plausible GitLab path segment: only
// letters, digits, '.', '_' and '-', not starting with '-', not "." or
// "..", and not ending in ".git" or ".atom". The remote comes from
// .git/config, which an attacker may control, so anything else (escape
// sequences, bidi controls, spaces) is rejected rather than cleaned.
func validSegment(s string) bool {
	if s == "" || s[0] == '-' || s == "." || s == ".." ||
		strings.HasSuffix(s, ".git") || strings.HasSuffix(s, ".atom") {
		return false
	}
	for _, c := range []byte(s) {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// Detect reads the origin remote of the repository in dir and returns the
// project path for host.
func Detect(dir, host string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", "origin") //nolint:gosec // fixed git command; dir is the user's working directory
	// git needs no GitLab credentials.
	cmd.Env = app.ChildEnv()
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrNotDetected, gitReason(err))
	}
	p, ok := FromRemoteURL(strings.TrimSpace(string(out)), host)
	if !ok {
		return "", fmt.Errorf("%w: remote host does not match %s", ErrNotDetected, hostOnly(host))
	}
	return p, nil
}

// gitReason is the first line of git's stderr (or a generic note), never the
// remote URL.
func gitReason(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		line, _, _ := strings.Cut(strings.TrimSpace(string(ee.Stderr)), "\n")
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return "git remote \"origin\" not available"
}
