package project

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFromRemoteURL(t *testing.T) {
	tests := []struct {
		name, remote, host, want string
		ok                       bool
	}{
		{"scp", "git@gitlab.com:acme/shop/shop-api.git", "gitlab.com", "acme/shop/shop-api", true},
		{"https", "https://gitlab.com/acme/shop/shop-api.git", "gitlab.com", "acme/shop/shop-api", true},
		{"userinfo", "https://oauth2:tok@gitlab.com/a/b", "gitlab.com", "a/b", true},
		{"ssh port", "ssh://git@gitlab.com:2222/a/b/c.git", "gitlab.com", "a/b/c", true},
		{"other host", "git@github.com:a/b.git", "gitlab.com", "", false},
		{"no path", "https://gitlab.com/", "gitlab.com", "", false},
		{"scp nested no .git", "git@gitlab.com:a/b/c", "gitlab.com", "a/b/c", true},
		{"case insensitive", "HTTPS://GitLab.com/a/b.git", "gitlab.com", "a/b", true},
		{"host with scheme", "https://gitlab.com/a/b.git", "https://gitlab.com", "a/b", true},
		{"trailing slash", "https://gitlab.com/a/b/", "gitlab.com", "a/b", true},
		{"single segment", "https://gitlab.com/a", "gitlab.com", "", false},
		{"empty", "", "gitlab.com", "", false},
		{"dotdot segment", "https://gitlab.com/a/../b", "gitlab.com", "", false},
		{"dot segment", "https://gitlab.com/./a/b", "gitlab.com", "", false},
		{"host arg with port", "https://gitlab.com/a/b.git", "gitlab.com:443", "a/b", true},
		{"scp other host nested", "git@other.example:a/b/c.git", "gitlab.com", "", false},
		{"userinfo host arg refused", "https://gitlab.com/a/b.git", "u:p@gitlab.com", "", false},
		{"evil host arg refused", "https://evil.com/a/b.git", "gitlab.com@evil.com", "", false},
		{"ipv6 host arg", "https://[::1]:8443/a/b.git", "[::1]:8443", "a/b", true},
		{"ssh other host", "ssh://git@other.example:2222/a/b.git", "gitlab.com", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := FromRemoteURL(tc.remote, tc.host)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestDetectNoRepo(t *testing.T) {
	_, err := Detect(t.TempDir(), "gitlab.com")
	if !errors.Is(err, ErrNotDetected) {
		t.Fatalf("err = %v, want ErrNotDetected", err)
	}
}

func TestDetectFromRealRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", "https://oauth2:secret@gitlab.com/a/b/c.git"},
	} {
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil { //nolint:gosec // fixed test arguments
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	got, err := Detect(dir, "gitlab.com")
	if err != nil || got != "a/b/c" {
		t.Fatalf("got (%q, %v), want a/b/c", got, err)
	}
	_, err = Detect(dir, "example.org")
	if !errors.Is(err, ErrNotDetected) {
		t.Fatalf("err = %v, want ErrNotDetected", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("error leaks credentials: %v", err)
	}
}

func TestDetectNotARepoIncludesGitMessage(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(t.TempDir()))
	_, err := Detect(t.TempDir(), "gitlab.com")
	if !errors.Is(err, ErrNotDetected) || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("err = %v, want git's message", err)
	}
}

// allowedPath is the fuzz oracle: written apart from validSegment, so that
// loosening one does not loosen the other.
var allowedPath = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*(/[A-Za-z0-9._][A-Za-z0-9._-]*)+$`)

func allowedSegments(p string) bool {
	if p == "" {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." || strings.HasSuffix(seg, ".git") || strings.HasSuffix(seg, ".atom") {
			return false
		}
	}
	return allowedPath.MatchString(p)
}

func TestFromRemoteURLHostile(t *testing.T) {
	esc := "\x1b"
	big := strings.Repeat("a", 1<<20)
	hostile := map[string]string{
		"osc52 scp":    "git@gitlab.com:grp/proj" + esc + "]52;c;ZXZpbA==\x07x.git",
		"osc0 https":   "https://gitlab.com/grp/p" + esc + "]0;PWNED\x07.git",
		"osc8":         "https://gitlab.com/grp/" + esc + "]8;;http://evil\x07x",
		"csi 2J":       "git@gitlab.com:grp/p" + esc + "[2Jx.git",
		"raw 9b":       "git@gitlab.com:grp/p\x9b2Jx",
		"utf8 9b":      "git@gitlab.com:grp/p\u009b2Jx",
		"cr":           "git@gitlab.com:grp/p\rfake",
		"bidi":         "git@gitlab.com:grp/p\u202etxt.git",
		"bidi isolate": "git@gitlab.com:grp/p\u2066x",
		"zero width":   "git@gitlab.com:grp/p\u200bx",
		"wide":         "git@gitlab.com:grp/\u4e2d\u6587",
		"percent esc":  "https://gitlab.com/grp/p%1b]0;x%07",
		"percent 9b":   "https://gitlab.com/grp/p%c2%9bx",
		"space":        "git@gitlab.com:grp/a b",
		"leading dash": "git@gitlab.com:grp/-x",
		"single dot":   "git@gitlab.com:grp/./x",
		"double dot":   "git@gitlab.com:grp/../x",
		"dot git git":  "https://gitlab.com/grp/p.git.git",
		"atom":         "https://gitlab.com/grp/p.atom",
		"scp query":    "git@gitlab.com:grp/p?x=1",
		"1MiB":         "git@gitlab.com:grp/" + big + esc + "x",
	}
	for name, remote := range hostile {
		t.Run(name, func(t *testing.T) {
			if got, ok := FromRemoteURL(remote, "gitlab.com"); ok || got != "" {
				t.Fatalf("accepted %.60q -> %.60q", remote, got)
			}
		})
	}
}

func TestFromRemoteURLValidShapes(t *testing.T) {
	tests := []struct{ name, remote, want string }{
		{"dots underscores dashes", "git@gitlab.com:my-grp/sub_grp.x/pro-j_1.2.git", "my-grp/sub_grp.x/pro-j_1.2"},
		{"query and fragment", "https://gitlab.com/a/b.git?x=1#frag", "a/b"},
		{"port userinfo", "https://u:p@gitlab.com:8443/a/b/c/", "a/b/c"},
		{"ssh form", "ssh://git@gitlab.com/a/b.git", "a/b"},
		{"leading dot", "https://gitlab.com/grp/.hidden", "grp/.hidden"},
		{"digits first", "git@gitlab.com:1a/2b", "1a/2b"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := FromRemoteURL(tc.remote, "gitlab.com")
			if !ok || got != tc.want {
				t.Fatalf("got (%q, %v), want %q", got, ok, tc.want)
			}
		})
	}
}

func FuzzFromRemoteURL(f *testing.F) {
	for _, s := range []string{
		"git@gitlab.com:a/b.git", "https://gitlab.com/a/b/c", "ssh://git@gitlab.com:2/a/b",
		"git@gitlab.com:g/p\x1b]52;c;x\x07.git", "https://gitlab.com/a/p%1bx", "git@gitlab.com:a/p\u009bx",
		"https://g\u0130tlab.com/a/b", "git@gitla\u212a.com:a/b", "https://g%C4%B0tlab.com/a/b", "https://GitLab.COM/a/b",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, remote string) {
		got, ok := FromRemoteURL(remote, "gitlab.com")
		if !allowedSegments(got) {
			t.Fatalf("FromRemoteURL(%q) = %q", remote, got)
		}
		if !ok {
			return
		}
		// An accepted remote has an ASCII host that equals the configured one.
		h, _, split := splitRemote(strings.TrimSpace(remote))
		if !split || strings.ContainsFunc(h, func(r rune) bool { return r >= utf8.RuneSelf }) || !strings.EqualFold(h, "gitlab.com") {
			t.Fatalf("FromRemoteURL(%q) accepted with host %q", remote, h)
		}
	})
}

func TestDetectChildEnvHasNoGitLabCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	bin := t.TempDir()
	out := filepath.Join(bin, "env.txt")
	body := "#!/bin/sh\n/usr/bin/env > '" + out + "'\necho https://gitlab.com/g/p.git\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(body), 0o700); err != nil { //nolint:gosec // the fake git must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GITLAB_TOKEN", "fake-token-value")
	t.Setenv("GITLAB_HOST", "evil.example")
	t.Setenv("HOME", "/home/childtest")
	if p, err := Detect(t.TempDir(), "gitlab.com"); err != nil || p != "g/p" {
		t.Fatalf("Detect = %q, %v", p, err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := "\n" + string(b) // names at a line start: a CI variable may mention them in its text
	for _, bad := range []string{"\nGITLAB_TOKEN=", "\nGITLAB_HOST=", "fake-token-value", "evil.example"} {
		if strings.Contains(got, bad) {
			t.Errorf("child environment contains %q", bad)
		}
	}
	for _, want := range []string{"PATH=", "HOME=/home/childtest"} {
		if !strings.Contains(got, want) {
			t.Errorf("child environment lacks %q", want)
		}
	}
}
