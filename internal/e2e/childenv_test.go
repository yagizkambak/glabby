//go:build linux

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestGitChildGetsNoGitLabCredentials puts a git in front of the real one that
// records its environment. The app asks git for the remote when no project is
// configured, and the child must see neither the token nor the host variable.
func TestGitChildGetsNoGitLabCredentials(t *testing.T) {
	t.Parallel()
	w, _ := repoWorld(t, func(*world, string) string { return "" })
	gitRepo(t, w, originURL("https://"+w.gl.addr()+"/acme/shop/shop-api.git"))
	bin, record := t.TempDir(), filepath.Join(t.TempDir(), "git-env")
	wrapper := "#!/bin/sh\nenv > " + record + "\nexec /usr/bin/git \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o700); err != nil { //nolint:gosec // a script the test runs
		t.Fatal(err)
	}
	w.extraEnv = []string{"PATH=" + bin + ":/usr/bin:/bin"}
	s := w.start()
	s.mustSee("shop-api", 8*time.Second) // the project came from git, so git ran
	s.mustSee("#1428", 6*time.Second)
	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("the wrapper never ran: %v", err)
	}
	env := string(b)
	if !strings.Contains(env, "HOME="+w.home) {
		t.Fatalf("the child has no HOME, so it is not the environment of a child:\n%s", env)
	}
	for _, bad := range []string{"GITLAB_TOKEN", "GITLAB_HOST", leakProbePart} {
		if strings.Contains(env, bad) {
			t.Fatalf("the git child got %s", bad)
		}
	}
	cleanScreen(t, s, false)
	s.quit()
	w.mustNotLeak()
}
