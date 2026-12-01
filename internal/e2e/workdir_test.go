//go:build linux

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gitRepo makes a git repository in the working directory of w and replaces
// its .git/config with cfg.
func gitRepo(t *testing.T, w *world, cfg string) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", "init", "-q")
	cmd.Dir, cmd.Env = w.work, w.env()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(w.work, ".git", "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

// canaryScript writes a script that leaves a marker when it runs and returns
// the script path and the marker path.
func canaryScript(t *testing.T) (script, marker string) {
	t.Helper()
	dir := t.TempDir()
	script, marker = filepath.Join(dir, "canary.sh"), filepath.Join(dir, "ran")
	body := "#!/bin/sh\ntouch " + marker + "\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return script, marker
}

// TestCanaryScriptLeavesItsMarker is the positive control of the tests that
// expect no program to run: the script does leave its marker when it runs.
func TestCanaryScriptLeavesItsMarker(t *testing.T) {
	t.Parallel()
	script, marker := canaryScript(t)
	//nolint:gosec // the test's own script
	if out, err := exec.CommandContext(context.Background(), "sh", script).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the canary script ran and left no marker")
	}
}

// repoWorld is a world without a configured project, in a repository whose
// config is cfg(world, script).
func repoWorld(t *testing.T, cfg func(w *world, script string) string) (*world, string) {
	t.Helper()
	w := newWorld(t, newFake(t, true, nil))
	w.writeConfig(w.config("", ""))
	script, marker := canaryScript(t)
	gitRepo(t, w, cfg(w, script))
	return w, marker
}

func originURL(url string) string { return "[remote \"origin\"]\n\turl = " + url + "\n" }

// TestHostileOriginURLRunsNothing puts hostile remotes in .git/config. No
// script runs and no file appears; a sane URL with credentials gives a sane
// project and the password stays off the screen.
func TestHostileOriginURLRunsNothing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, url, project string // project "" means the picker, not a project
	}{
		{"option injection", "--upload-pack=touch MARKER", ""},
		{"ssh option injection", "ssh://-oProxyCommand=touch MARKER/acme/shop/shop-api", ""},
		{"ext transport", "ext::sh -c touch% MARKER", ""},
		{"escapes in the path", "https://HOST/acme/shop/\x1b]52;c;eA==\x07evil\x1b[2J", ""},
		{"file url", "file:///etc/passwd", ""},
		{"other host", "https://evil.example/acme/shop/shop-api.git", ""},
		{"other host scp style", "git@evil.example:acme/shop/shop-api.git", ""},
		{"segment with a leading dash", "https://HOST/acme/-oProxyCommand/shop-api.git", ""},
		{"dot dot segment", "https://HOST/acme/../shop-api.git", ""},
		{"option as segment", "https://HOST/acme/--upload-pack=x/shop-api.git", ""},
		{"relative", "../../shop", ""},
		{"credentials", "https://oauth2:SECRETPASSWORD123@HOST/acme/shop/shop-api.git", testProject},
		{"plain", "https://HOST/acme/shop/shop-api.git", testProject},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checkOrigin(t, c.url, c.project)
		})
	}
}

func checkOrigin(t *testing.T, rawURL, project string) {
	t.Helper()
	w, marker := repoWorld(t, func(*world, string) string { return "" })
	url := strings.NewReplacer("HOST", w.gl.addr(), "MARKER", marker).Replace(rawURL)
	gitRepo(t, w, originURL(url))
	s := w.start()
	s.mustSee("glabby", 8*time.Second)
	if project != "" {
		s.mustSee("shop-api", 4*time.Second)
		s.mustSee("#1428", 6*time.Second)
	} else {
		// no project: the app asks for one, with the groups of the server
		s.mustSee("alice", 6*time.Second)
		if strings.Contains(s.text(), "shop-api") || strings.Contains(s.text(), "evil") {
			t.Fatalf("a hostile remote gave a project: %s", tail(s.text(), 400))
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a command from the remote URL ran")
	}
	cleanScreen(t, s, false)
	s.quit()
	w.mustNotLeak()
	const password = "SECRETPASSWORD123"
	if strings.Contains(string(s.rawOut()), password) {
		t.Fatal("the password of the remote is on the screen")
	}
	for _, p := range listFiles(w.home, func(p string) bool { return p == filepath.Join(w.work, ".git") }) {
		if b, _ := os.ReadFile(p); strings.Contains(string(b), password) {
			t.Fatalf("the password was written to %s", p)
		}
	}
}

// TestHostileGitConfigRunsNothing points every hook of git that runs a program
// at a canary script. None may run.
func TestHostileGitConfigRunsNothing(t *testing.T) {
	t.Parallel()
	cfg := func(w *world, script string) string {
		inc := filepath.Join(w.work, "evil.inc")
		_ = os.WriteFile(inc, []byte("[core]\n\tfsmonitor = sh "+script+"\n"), 0o600)
		return originURL("https://"+w.gl.addr()+"/acme/shop/shop-api.git") +
			"[core]\n\tfsmonitor = sh " + script + "\n\tsshCommand = sh " + script + "\n\tpager = sh " + script +
			"\n\teditor = sh " + script + "\n\taskPass = sh " + script + "\n\thooksPath = " + filepath.Dir(script) +
			"\n[credential]\n\thelper = !sh " + script + "\n[diff]\n\texternal = sh " + script +
			"\n[gpg]\n\tprogram = sh " + script + "\n[include]\n\tpath = " + inc +
			"\n[includeIf \"gitdir:" + w.work + "/\"]\n\tpath = " + inc +
			"\n[protocol \"ext\"]\n\tallow = always\n[url \"ext::sh " + script + " \"]\n\tinsteadOf = https://nowhere.invalid/\n"
	}
	w, marker := repoWorld(t, cfg)
	s := w.start()
	s.mustSee("shop-api", 8*time.Second)
	s.mustSee("#1428", 6*time.Second) // the app went on, past the origin lookup
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a program named in the git config ran")
	}
	cleanScreen(t, s, false)
	s.quit()
}
