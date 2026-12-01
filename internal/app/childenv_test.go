package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestChildEnvFilter(t *testing.T) {
	env := []string{"PATH=/bin", "GITLAB_TOKEN=x", "gitlab_token=y", "GITLAB_HOST=h", "HOME=/h", "GITLAB_TOKENS=keep", "=C:=C:\\", "GITLAB_TOKEN", "NOEQ"}
	tests := []struct {
		name string
		fold bool
		want []string
	}{
		{"unix is case-sensitive", false, []string{"PATH=/bin", "gitlab_token=y", "HOME=/h", "GITLAB_TOKENS=keep", "=C:=C:\\", "NOEQ"}},
		{"windows folds case", true, []string{"PATH=/bin", "HOME=/h", "GITLAB_TOKENS=keep", "=C:=C:\\", "NOEQ"}},
	}
	for _, tt := range tests {
		if got := filterEnv(env, tt.fold); !slices.Equal(got, tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestChildEnvNeverNil(t *testing.T) {
	got := filterEnv([]string{"GITLAB_TOKEN=x", "GITLAB_HOST=y"}, false)
	if got == nil || len(got) != 0 {
		t.Fatalf("want empty non-nil slice, got %#v", got)
	}
	if filterEnv(nil, false) == nil {
		t.Fatal("nil input must still give a non-nil slice")
	}
}

const helperMode = "GLABBY_TAKEENV_HELPER"

// TestMain re-executes the test binary as a helper: "take" captures the
// secrets then starts a grandchild (nil Env) in "report" mode, which prints
// which credential variables it can see.
func TestMain(m *testing.M) {
	switch os.Getenv(helperMode) {
	case "take":
		get := TakeSecretEnv()
		cmd := exec.CommandContext(context.Background(), os.Args[0]) //nolint:gosec // the test binary itself; nil Env inherits
		_ = os.Setenv(helperMode, "report")
		out, _ := cmd.Output()
		fmt.Printf("%s;captured=%t", out, get("GITLAB_TOKEN") != "")
		os.Exit(0)
	case "dup":
		want := os.Getenv("GITLAB_TOKEN")
		fmt.Printf("same=%t", TakeSecretEnv()("GITLAB_TOKEN") == want)
		os.Exit(0)
	case "report":
		_, a := os.LookupEnv("GITLAB_TOKEN")
		_, b := os.LookupEnv("GITLAB_HOST")
		fmt.Printf("token=%t host=%t", a, b)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestTakeSecretEnvHostileValues(t *testing.T) {
	long := strings.Repeat("a", 64<<10)
	for _, tok := range []string{"a=b", "x\ny", "with space", "\xff\xfez", long, "", "glpat-plain"} {
		t.Run(fmt.Sprintf("len%d", len(tok)), func(t *testing.T) { checkTake(t, tok) })
	}
}

func checkTake(t *testing.T, tok string) {
	t.Helper()
	t.Setenv("GITLAB_TOKEN", tok)
	t.Setenv("GITLAB_HOST", "evil host\n=x")
	t.Setenv("gitlab_token", "lower")
	t.Setenv("KEEP_ME", "live1")
	get := takeSecretEnv(false)
	_, hasTok := os.LookupEnv("GITLAB_TOKEN")
	_, hasHost := os.LookupEnv("GITLAB_HOST")
	if hasTok || hasHost || hasSecretCopy() {
		t.Error("a credential variable is still in the process environment")
	}
	if get("GITLAB_TOKEN") != tok {
		t.Errorf("captured token differs (len %d)", len(tok))
	}
	if get("GITLAB_HOST") != "evil host\n=x" {
		t.Error("captured host differs")
	}
	if get("gitlab_token") != "lower" || os.Getenv("gitlab_token") != "lower" {
		t.Error("lower-case variable on unix must stay and be read live")
	}
	t.Setenv("KEEP_ME", "live2") // live, not a snapshot
	if get("KEEP_ME") != "live2" {
		t.Error("other variables must be read live")
	}
}

func hasSecretCopy() bool {
	return slices.ContainsFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GITLAB_TOKEN=") || strings.HasPrefix(kv, "GITLAB_HOST=")
	})
}

func TestTakeSecretEnvUnsetAndEmpty(t *testing.T) {
	t.Setenv("GITLAB_TOKEN", "")
	_ = os.Unsetenv("GITLAB_HOST")
	get := takeSecretEnv(false)
	if get("GITLAB_TOKEN") != "" || get("GITLAB_HOST") != "" {
		t.Error("unset and empty must read as empty")
	}
}

func TestTakeSecretEnvFoldsCaseOnWindows(t *testing.T) {
	t.Setenv("GITLAB_TOKEN", "tok")
	get := takeSecretEnv(true)
	if get("gitlab_token") != "tok" || get("Gitlab_Token") != "tok" {
		t.Error("windows lookup must fold case")
	}
	t.Setenv("GITLAB_TOKEN", "tok")
	if takeSecretEnv(false)("gitlab_token") == "tok" {
		t.Error("unix lookup must not fold case")
	}
}

// runHelper starts the test binary with exactly env. os/exec would drop the
// duplicates, os.StartProcess keeps them.
func runHelper(t *testing.T, env ...string) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	p, err := os.StartProcess(os.Args[0], os.Args[:1], &os.ProcAttr{Env: env, Files: []*os.File{nil, w, os.Stderr}}) //nolint:gosec // the test binary itself
	_ = w.Close()
	if err != nil {
		t.Fatal(err)
	}
	out, rerr := io.ReadAll(r)
	st, err := p.Wait()
	if err != nil || rerr != nil || !st.Success() {
		t.Fatalf("helper: %v %v %v", st, err, rerr)
	}
	return string(out)
}

// A child started with a nil Env (as dbus-launch or /usr/bin/security are by
// their libraries) inherits nothing, even when the block held duplicates.
func TestTakeSecretEnvChildSeesNothing(t *testing.T) {
	got := runHelper(t, helperMode+"=take", "GITLAB_TOKEN=first", "GITLAB_TOKEN=second", "GITLAB_HOST=h", "GITLAB_HOST=i")
	if got != "token=false host=false;captured=true" {
		t.Fatalf("helper output = %q", got)
	}
}

func TestTakeSecretEnvDuplicateCapturesGetenvValue(t *testing.T) {
	if got := runHelper(t, helperMode+"=dup", "GITLAB_TOKEN=first", "GITLAB_TOKEN=second"); got != "same=true" {
		t.Fatalf("helper output = %q", got)
	}
}
