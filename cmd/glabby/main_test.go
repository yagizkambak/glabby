package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/auth"
	"gitlab.com/yagizkambak/glabby/internal/cli"
	"gitlab.com/yagizkambak/glabby/internal/config"
)

// panicKeyring fails the test when the token was not found in the environment.
type panicKeyring struct{ t *testing.T }

func (k panicKeyring) Get(string, string) (string, error) {
	k.t.Error("the keyring was consulted: the token did not reach the resolver")
	return "", errors.New("unexpected")
}
func (panicKeyring) Set(string, string, string) error { return nil }
func (panicKeyring) Delete(string, string) error      { return nil }

const runMain = "GLABBY_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMain) == "1" {
		main()
		for _, name := range []string{"GITLAB_TOKEN", "GITLAB_HOST"} {
			if _, ok := os.LookupEnv(name); ok {
				fmt.Fprintln(os.Stderr, name, "is still in the environment after main")
				os.Exit(3)
			}
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The last error is printed without the control bytes of the user's argument.
func TestFinalErrorIsSafeForTheTerminal(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "--x\x1b]0;title\x07\u009b2J") //nolint:gosec // the test binary itself
	dir := t.TempDir()
	cmd.Env = []string{runMain + "=1", "HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "XDG_STATE_HOME=" + dir}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatal("an unknown flag was accepted")
	}
	out := stderr.String()
	if !strings.HasPrefix(out, "error: unknown flag: --x") || strings.ContainsAny(out, "\x1b\x07\u009b") {
		t.Fatalf("stderr = %q", out)
	}
}

// After the start-up take the process environment holds no credentials, yet
// the resolver and the root's other readers still see them through getenv.
func TestStartUpTakesCredentialsOutOfTheEnvironment(t *testing.T) {
	const tok = "glpat-test=secret"
	t.Setenv("GITLAB_TOKEN", tok)
	t.Setenv("GITLAB_HOST", "gitlab.example.com")
	t.Setenv("DO_NOT_TRACK", "") // only the injected getenv may set it
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	getenv := app.TakeSecretEnv()
	for _, name := range []string{"GITLAB_TOKEN", "GITLAB_HOST"} {
		if _, ok := os.LookupEnv(name); ok {
			t.Fatalf("%s is still in the process environment", name)
		}
	}
	res := auth.Resolver{Getenv: getenv, Keyring: panicKeyring{t}}
	got, src, err := res.Token(config.Context{Name: "x", Host: "gitlab.example.com"})
	if err != nil || src != auth.SourceEnv || got != tok {
		t.Fatalf("token resolved = %t, src %q, err %v", got == tok, src, err)
	}

	var out bytes.Buffer
	// DO_NOT_TRACK is only in the injected getenv, never in the environment.
	root := newRoot(func(n string) string {
		if n == "DO_NOT_TRACK" {
			return "1"
		}
		return getenv(n)
	}, cli.WithKeyring(panicKeyring{t}))
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"telemetry", "show", "--config", filepath.Join(t.TempDir(), "c.yaml")})
	if err := root.Execute(); err != nil {
		t.Fatalf("telemetry show: %v", err)
	}
	if !strings.Contains(out.String(), "DO_NOT_TRACK set") {
		t.Fatalf("the root's getenv did not pass DO_NOT_TRACK through: %q", out.String())
	}
}

// main itself must take the credentials. The check runs after main in the
// re-executed test binary (see TestMain); no keyring and no bus is touched.
func TestMainTakesCredentialsOutOfTheEnvironment(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "version") //nolint:gosec // the test binary itself
	dir := t.TempDir()
	cmd.Env = []string{
		runMain + "=1", "HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "XDG_STATE_HOME=" + dir,
		"GITLAB_TOKEN=x", "GITLAB_HOST=h",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("main: %v %q", err, out)
	}
}
