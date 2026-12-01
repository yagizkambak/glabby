package install

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

const shellToken = "fake-token-for-shell-test"

// shells are the shells the copied command may be pasted into.
func shells(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, sh := range []string{"sh", "zsh"} {
		if p, err := exec.LookPath(sh); err == nil {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		t.Skip("no sh on PATH")
	}
	return out
}

// runForm runs the form text in the shell with the fake token in the
// environment and bin first on PATH.
func runForm(t *testing.T, shell, text, dir, bin string) ([]byte, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell forms")
	}
	args := []string{"-c", text}
	if strings.HasSuffix(shell, "zsh") {
		args = []string{"-f", "-c", text} // no rc files
	}
	cmd := exec.CommandContext(t.Context(), shell, args...) //nolint:gosec // test shell, fixed arguments
	cmd.Dir = dir
	// Nothing else of the caller's environment leaks into the test.
	cmd.Env = []string{"GITLAB_TOKEN=" + shellToken, "HOME=" + t.TempDir(), "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
	return cmd.CombinedOutput()
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil { //nolint:gosec // the stub must be executable
		t.Fatal(err)
	}
}

func TestInstallPipFormKeepsTokenOutOfArgv(t *testing.T) {
	forms, err := Package("gitlab.corp:8443", pkg("pypi", "acme-tool", "1.2.3"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range shells(t) {
		bin := t.TempDir()
		argv, env := filepath.Join(bin, "argv"), filepath.Join(bin, "env")
		writeScript(t, filepath.Join(bin, "pip"), "printf '%s\\n' \"$@\" > '"+argv+"'\nprintf '%s' \"$PIP_INDEX_URL\" > '"+env+"'\n")
		if out, err := runForm(t, sh, forms[0].Text, bin, bin); err != nil {
			t.Fatalf("%s: %v\n%s", sh, err, out)
		}
		gotArgv, _ := os.ReadFile(argv)
		if strings.Contains(string(gotArgv), shellToken) || strings.TrimSpace(string(gotArgv)) != "install\n--only-binary=:all:\nacme-tool==1.2.3" {
			t.Errorf("%s: pip argv = %q", sh, gotArgv)
		}
		gotEnv, _ := os.ReadFile(env)
		u, err := url.Parse(string(gotEnv))
		if err != nil || u.User.Username() != "__token__" || !strings.Contains(u.User.String(), shellToken) ||
			u.Host != "gitlab.corp:8443" || u.Path != "/api/v4/projects/42/packages/pypi/simple" {
			t.Errorf("%s: PIP_INDEX_URL = %q (%v)", sh, gotEnv, err)
		}
	}
}

type authLog struct {
	mu   sync.Mutex
	auth map[string]string // server name -> Authorization header
}

func (l *authLog) set(name, v string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.auth[name] = v
}

func TestInstallCurlFormSendsBasicAuthNotAfterRedirect(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not on PATH")
	}
	realCurl, _ := exec.LookPath("curl")
	log := &authLog{auth: map[string]string{}}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.set("other", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("payload"))
	}))
	defer other.Close()
	_, otherPort, _ := net.SplitHostPort(strings.TrimPrefix(other.URL, "http://"))
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.set("home", r.Header.Get("Authorization"))
		// "localhost" is another host name than 127.0.0.1 for curl.
		http.Redirect(w, r, "http://localhost:"+otherPort+"/file", http.StatusFound)
	}))
	defer home.Close()
	hostPort := strings.TrimPrefix(home.URL, "http://")

	forms, err := Package(hostPort, pkg("generic", "tool", "1.0"), testFile)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(forms[0].Text, "https://"+hostPort, home.URL, 1)
	for _, sh := range shells(t) {
		bin, dir := t.TempDir(), t.TempDir()
		argv, spy := filepath.Join(bin, "argv"), filepath.Join(bin, "printf.called")
		// An external printf would put the token into an argv: the shell must use its builtin.
		writeScript(t, filepath.Join(bin, "printf"), "echo called > '"+spy+"'\n")
		writeScript(t, filepath.Join(bin, "curl"), "printf '%s\\n' \"$@\" > '"+argv+"'\nexec '"+realCurl+"' \"$@\"\n")
		if out, err := runForm(t, sh, text, dir, bin); err != nil {
			t.Fatalf("%s: %v\n%s", sh, err, out)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "tool-1.0-tool-1.0.tgz")); string(b) != "payload" {
			t.Errorf("%s: saved file = %q", sh, b)
		}
		if _, err := os.Stat(spy); err == nil {
			t.Errorf("%s: an external printf was run", sh)
		}
		gotArgv, _ := os.ReadFile(argv)
		if strings.Contains(string(gotArgv), shellToken) {
			t.Errorf("%s: curl argv contains the token: %q", sh, gotArgv)
		}
		// base64("__token__:" + token)
		want := "Basic X190b2tlbl9fOmZha2UtdG9rZW4tZm9yLXNoZWxsLXRlc3Q="
		if log.auth["home"] != want {
			t.Errorf("%s: first host got Authorization %q, want %q", sh, log.auth["home"], want)
		}
		if log.auth["other"] != "" {
			t.Errorf("%s: redirect target got Authorization %q", sh, log.auth["other"])
		}
	}
}
