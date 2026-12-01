package cli_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/auth"
	"gitlab.com/yagizkambak/glabby/internal/cli"
	"gitlab.com/yagizkambak/glabby/internal/config"
)

type fakeKeyring struct{ m map[string]string }

func newFakeKeyring() *fakeKeyring { return &fakeKeyring{m: map[string]string{}} }

func (f *fakeKeyring) Get(service, user string) (string, error) {
	v, ok := f.m[service+"/"+user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (f *fakeKeyring) Set(service, user, secret string) error {
	f.m[service+"/"+user] = secret
	return nil
}

func (f *fakeKeyring) Delete(service, user string) error {
	if _, ok := f.m[service+"/"+user]; !ok {
		return keyring.ErrNotFound
	}
	delete(f.m, service+"/"+user)
	return nil
}

func run(t *testing.T, kr *fakeKeyring, cfgPath, stdin string, args ...string) (string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := cli.NewRoot(cli.Streams{In: strings.NewReader(stdin), Out: &out, Err: &errb}, cli.WithKeyring(kr))
	cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func cfgFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "config.yaml")
}

func TestSetContextThenGet(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com",
		"--project", "acme/shop/shop-api"); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, kr, p, "", "config", "get-contexts")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"*", "work", "gitlab.com", "acme/shop/shop-api"}
	found := false
	for _, line := range strings.Split(out, "\n") {
		if slices.Equal(strings.Fields(line), want) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no row %v in:\n%s", want, out)
	}
	if cur, _ := run(t, kr, p, "", "config", "current-context"); strings.TrimSpace(cur) != "work" {
		t.Fatalf("current-context = %q", cur)
	}
}

func TestSetTokenFromStdin(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, kr, p, "  glpat-x \nignored\n", "config", "set-token", "work")
	if err != nil {
		t.Fatal(err)
	}
	if got := kr.m[app.Name+"/work"]; got != `{"host":"gitlab.com","token":"glpat-x"}` {
		t.Fatalf("keyring value does not bind the token to the host (%d bytes)", len(got))
	}
	if strings.Contains(out, "glpat-x") {
		t.Fatalf("stdout leaks token: %q", out)
	}
}

func TestSetTokenEmptyRejected(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, kr, p, "  \n", "config", "set-token", "work"); err == nil {
		t.Fatal("want error for empty token")
	}
	if len(kr.m) != 0 {
		t.Fatalf("keyring modified: %v", kr.m)
	}
}

func TestUseContextUnknownExit(t *testing.T) {
	_, err := run(t, newFakeKeyring(), cfgFile(t), "", "config", "use-context", "nope")
	if !errors.Is(err, config.ErrUnknownContext) {
		t.Fatalf("err = %v, want ErrUnknownContext", err)
	}
}

func TestDeleteContextRemovesToken(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, kr, p, "tok\n", "config", "set-token", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, kr, p, "", "config", "delete-context", "work"); err != nil {
		t.Fatal(err)
	}
	if len(kr.m) != 0 {
		t.Fatalf("keyring not cleared: %v", kr.m)
	}
	cfg, err := config.Load(p)
	if err != nil || len(cfg.Contexts) != 0 {
		t.Fatalf("contexts = %v, err %v", cfg.Contexts, err)
	}
}

func TestSetTokenUnknownContext(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	_, err := run(t, kr, p, "glpat-x\n", "config", "set-token", "typo")
	if !errors.Is(err, config.ErrUnknownContext) {
		t.Fatalf("err = %v, want ErrUnknownContext", err)
	}
	if len(kr.m) != 0 {
		t.Fatalf("keyring modified: %v", kr.m)
	}
}

func TestSetContextEmptyHostRejected(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", ""); err == nil {
		t.Fatal("want error for empty host on new context")
	}
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", ""); err == nil {
		t.Fatal("want error for empty host on existing context")
	}
}

func TestSetContextNegativePollRejected(t *testing.T) {
	_, err := run(t, newFakeKeyring(), cfgFile(t), "", "config", "set-context", "work",
		"--host", "gitlab.com", "--poll-interval", "-5s")
	if err == nil {
		t.Fatal("want error for negative poll interval")
	}
}

func TestSetContextNormalizesHost(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", " https://GitLab.com/ "); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cx, err := cfg.Get("work")
	if err != nil {
		t.Fatal(err)
	}
	if cx.Host != "gitlab.com" {
		t.Fatalf("host = %q", cx.Host)
	}
}

func TestSetContextRejectsSchemeOnlyHost(t *testing.T) {
	for _, h := range []string{"https://", "/x"} {
		p, kr := cfgFile(t), newFakeKeyring()
		if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", h); err == nil {
			t.Fatalf("host %q accepted", h)
		}
	}
}

func TestThemeFlagUnknownErrors(t *testing.T) {
	_, err := run(t, newFakeKeyring(), cfgFile(t), "", "--theme", "bogus")
	if err == nil || !strings.Contains(err.Error(), "ocean-depths") {
		t.Fatalf("err = %v, want list of valid themes", err)
	}
}

func TestSetThemeUnknownErrors(t *testing.T) {
	p := cfgFile(t)
	if _, err := run(t, newFakeKeyring(), p, "", "config", "set-theme", "bogus"); err == nil {
		t.Fatal("unknown theme accepted")
	}
}

func TestSetThemePersists(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, kr, p, "", "config", "set-theme", "ocean-depths"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Theme != "ocean-depths" || len(cfg.Contexts) != 1 {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestSetContextRegistryHost(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	get := func() string {
		cfg, err := config.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		cx, _ := cfg.Get("work")
		return cx.RegistryHost
	}
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "g.corp", "--registry-host", " https://Reg.Corp:5050/ "); err != nil {
		t.Fatal(err)
	}
	if got := get(); got != "reg.corp:5050" {
		t.Fatalf("registry_host = %q", got)
	}
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--project", "a/b"); err != nil {
		t.Fatal(err)
	}
	if got := get(); got != "reg.corp:5050" {
		t.Fatalf("untouched flag changed it: %q", got)
	}
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--registry-host", "$(id)"); err == nil || strings.Contains(err.Error(), "$(id)") {
		t.Fatalf("bad value accepted or echoed: %v", err)
	}
	if got := get(); got != "reg.corp:5050" {
		t.Fatalf("bad value changed it: %q", got)
	}
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--registry-host", ""); err != nil {
		t.Fatal(err)
	}
	if got := get(); got != "" {
		t.Fatalf("not cleared: %q", got)
	}
}

func TestSetThemeAliasSavesTheRealName(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	out, err := run(t, newFakeKeyring(), p, "", "config", "set-theme", "default")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "theme: charcoal-orange") || !strings.Contains(out, "charcoal-orange") {
		t.Fatalf("config %q, output %q", raw, out)
	}
}

func TestSetContextBadHostRejectedWithoutEcho(t *testing.T) {
	p := cfgFile(t)
	_, err := run(t, newFakeKeyring(), p, "", "config", "set-context", "work", "--host", "https://u:pa55word@gitlab.com")
	if err == nil || strings.Contains(err.Error(), "pa55word") {
		t.Fatalf("err = %v", err)
	}
}

func TestGetContextsHidesCredentialsInHost(t *testing.T) {
	p := cfgFile(t)
	if err := os.WriteFile(p, []byte("contexts:\n  - name: b\n    host: u:pa55word@evil.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := run(t, newFakeKeyring(), p, "", "config", "get-contexts")
	if strings.Contains(out, "pa55word") || !strings.Contains(out, "(invalid host)") {
		t.Fatalf("output: %q", out)
	}
}

const secretTok = "glpat-SECRET-do-not-leak" //nolint:gosec // fake token

func resolve(t *testing.T, kr *fakeKeyring, cfgPath, name string) (string, error) {
	t.Helper()
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cx, err := cfg.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := auth.Resolver{
		Getenv: func(string) string { return "" }, Keyring: kr,
		GlabConfigPath: filepath.Join(t.TempDir(), "none.yml"),
	}.Token(cx)
	return tok, err
}

func TestSetContextHostChangeDropsToken(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	for _, a := range [][]string{
		{"config", "set-context", "work", "--host", "gitlab.com"},
	} {
		if _, err := run(t, kr, p, "", a...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := run(t, kr, p, secretTok+"\n", "config", "set-token", "work"); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	cmd := cli.NewRoot(cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errb}, cli.WithKeyring(kr))
	cmd.SetArgs([]string{"--config", p, "config", "set-context", "work", "--host", "other.example"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(kr.m) != 0 {
		t.Fatalf("token kept after host change: %d entries", len(kr.m))
	}
	if !strings.Contains(errb.String(), `set-token "work"`) || strings.Contains(out.String()+errb.String(), secretTok) {
		t.Fatalf("note = %q", errb.String())
	}
}

// Same host, other spelling or other flags: the token stays.
func TestSetContextSameHostKeepsToken(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, kr, p, "tok\n", "config", "set-token", "work"); err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{
		{"--host", "https://GitLab.com/"},
		{"--project", "a/b"},
	} {
		if _, err := run(t, kr, p, "", append([]string{"config", "set-context", "work"}, a...)...); err != nil {
			t.Fatal(err)
		}
	}
	if tok, err := resolve(t, kr, p, "work"); err != nil || tok != "tok" {
		t.Fatalf("err = %v", err)
	}
}

// Even when the keyring delete fails, the new host does not get the old token.
func TestSetContextHostChangeKeyringDeleteFails(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, kr, p, secretTok+"\n", "config", "set-token", "work"); err != nil {
		t.Fatal(err)
	}
	lk := &lockedKeyring{fakeKeyring: kr}
	var out, errb bytes.Buffer
	cmd := cli.NewRoot(cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errb}, cli.WithKeyring(lk))
	cmd.SetArgs([]string{"--config", p, "config", "set-context", "work", "--host", "other.example"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(kr.m) != 1 {
		t.Fatal("test setup: entry should survive the failed delete")
	}
	if tok, err := resolve(t, kr, p, "work"); tok != "" || !errors.Is(err, auth.ErrKeyringHostMismatch) {
		t.Fatalf("token sent to the new host: err=%v", err)
	}
	if strings.Contains(out.String()+errb.String(), secretTok) {
		t.Fatal("output leaks token")
	}
}

type lockedKeyring struct{ *fakeKeyring }

func (*lockedKeyring) Delete(string, string) error { return errors.New("keyring locked") }

// delete-context with a failing keyring delete, then a same-name context on another host.
func TestDeleteContextFailedKeyringThenRecreate(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, kr, p, secretTok+"\n", "config", "set-token", "work"); err != nil {
		t.Fatal(err)
	}
	lk := &lockedKeyring{fakeKeyring: kr}
	var out, errb bytes.Buffer
	cmd := cli.NewRoot(cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errb}, cli.WithKeyring(lk))
	cmd.SetArgs([]string{"--config", p, "config", "delete-context", "work"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errb.String(), "warning") || strings.Contains(out.String()+errb.String(), secretTok) {
		t.Fatalf("stderr = %q", errb.String())
	}
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "evil.example"); err != nil {
		t.Fatal(err)
	}
	if tok, err := resolve(t, kr, p, "work"); tok != "" || err == nil {
		t.Fatalf("recreated context inherited the stale token: err=%v", err)
	}
}

// set-token binds to the context's host and nothing is echoed.
func TestSetTokenBindsToContextHost(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "corp", "--host", "https://Git.Corp.Example/"); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, kr, p, secretTok+"\n", "config", "set-token", "corp")
	if err != nil || strings.Contains(out, secretTok) {
		t.Fatalf("err=%v out=%q", err, out)
	}
	if tok, err := resolve(t, kr, p, "corp"); err != nil || tok != secretTok {
		t.Fatalf("err = %v", err)
	}
}

// An old unbound keyring entry is ignored and the user is told what to do.
func TestLegacyKeyringEntryIgnored(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	kr.m[app.Name+"/work"] = secretTok
	tok, err := resolve(t, kr, p, "work")
	if tok != "" || !errors.Is(err, auth.ErrKeyringUnbound) || strings.Contains(err.Error(), secretTok) {
		t.Fatalf("err = %v", err)
	}
}

// runErr is run with the stderr text returned.
func runErr(t *testing.T, k auth.Keyring, cfgPath string, args ...string) string {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := cli.NewRoot(cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errb}, cli.WithKeyring(k))
	cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	return errb.String()
}

type unreachableKeyring struct{}

func (unreachableKeyring) Get(string, string) (string, error) {
	return "", errors.New("dbus: no such service")
}

func (unreachableKeyring) Set(string, string, string) error {
	return errors.New("dbus: no such service")
}

func (unreachableKeyring) Delete(string, string) error { return errors.New("dbus: no such service") }

func TestHostChangeWithoutTokenSaysNothingAboutTokens(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	runErr(t, kr, p, "config", "set-context", "work", "--host", "gitlab.com")
	if got := runErr(t, kr, p, "config", "set-context", "work", "--host", "other.example"); got != "" {
		t.Fatalf("set-context stderr = %q", got)
	}
}

func TestDeleteContextWithoutTokenSaysNothing(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	runErr(t, kr, p, "config", "set-context", "work", "--host", "gitlab.com")
	if got := runErr(t, kr, p, "config", "delete-context", "work"); got != "" {
		t.Fatalf("delete-context stderr = %q", got)
	}
}

func TestUnreachableKeyringWarnsAsSuch(t *testing.T) {
	p := cfgFile(t)
	runErr(t, unreachableKeyring{}, p, "config", "set-context", "work", "--host", "gitlab.com")
	if got := runErr(t, unreachableKeyring{}, p, "config", "set-context", "work", "--host", "other.example"); !strings.Contains(got, "did not answer") {
		t.Fatalf("set-context stderr = %q", got)
	}
	if got := runErr(t, unreachableKeyring{}, p, "config", "delete-context", "work"); !strings.Contains(got, "did not answer") {
		t.Fatalf("delete-context stderr = %q", got)
	}
}

func TestHostChangeNoteQuotesContextName(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	runErr(t, kr, p, "config", "set-context", "my ctx", "--host", "gitlab.com")
	if _, err := run(t, kr, p, "t\n", "config", "set-token", "my ctx"); err != nil {
		t.Fatal(err)
	}
	if got := runErr(t, kr, p, "config", "set-context", "my ctx", "--host", "other.example"); !strings.Contains(got, `set-token "my ctx"`) {
		t.Fatalf("note = %q", got)
	}
}

// Another --config file may reuse the context name: its token (bound to a
// different host) must survive set-context and delete-context here.
func TestOtherConfigsTokenSurvives(t *testing.T) {
	for _, cmd := range [][]string{
		{"config", "set-context", "work", "--host", "other.example"},
		{"config", "delete-context", "work"},
	} {
		p, kr := cfgFile(t), newFakeKeyring()
		runErr(t, kr, p, "config", "set-context", "work", "--host", "gitlab.com")
		kr.m[app.Name+"/work"] = `{"host":"elsewhere.example","token":"x"}`
		if got := runErr(t, kr, p, cmd...); got != "" || len(kr.m) != 1 {
			t.Fatalf("%v: stderr=%q entries=%d", cmd, got, len(kr.m))
		}
	}
}

// A hand-written, un-normalised host in the file is the same host as its
// normalised spelling: the token stays.
func TestSetContextHandWrittenHostSpellingKeepsToken(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if err := os.WriteFile(p, []byte("current-context: work\ncontexts:\n  - name: work\n    host: https://GitLab.com/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, kr, p, "tok\n", "config", "set-token", "work"); err != nil {
		t.Fatal(err)
	}
	if got := runErr(t, kr, p, "config", "set-context", "work", "--host", "gitlab.com"); got != "" {
		t.Fatalf("stderr = %q", got)
	}
	if tok, err := resolve(t, kr, p, "work"); err != nil || tok != "tok" {
		t.Fatalf("token lost: err=%v", err)
	}
}

func TestSetTokenUnusableHostOwnError(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if err := os.WriteFile(p, []byte("current-context: work\ncontexts:\n  - name: work\n    host: \"u:pa55word@gitlab.com\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, kr, p, secretTok+"\n", "config", "set-token", "work")
	if err == nil || strings.Contains(err.Error(), "OS keyring") || strings.Contains(err.Error(), "pa55word") || !strings.Contains(err.Error(), "no usable host") {
		t.Fatalf("err = %v", err)
	}
	if len(kr.m) != 0 {
		t.Fatal("keyring written")
	}
}

func TestSetTokenNotesOverwriteOfOtherHost(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	runErr(t, kr, p, "config", "set-context", "work", "--host", "gitlab.com")
	kr.m[app.Name+"/work"] = `{"host":"elsewhere.example","token":"x"}`
	var out, errb bytes.Buffer
	cmd := cli.NewRoot(cli.Streams{In: strings.NewReader(secretTok + "\n"), Out: &out, Err: &errb}, cli.WithKeyring(kr))
	cmd.SetArgs([]string{"--config", p, "config", "set-token", "work"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errb.String(), "another host") || strings.Contains(out.String()+errb.String(), secretTok) {
		t.Fatalf("stderr = %q", errb.String())
	}
	// Same host again: no note.
	var e2 bytes.Buffer
	cmd = cli.NewRoot(cli.Streams{In: strings.NewReader("t2\n"), Out: &out, Err: &e2}, cli.WithKeyring(kr))
	cmd.SetArgs([]string{"--config", p, "config", "set-token", "work"})
	if err := cmd.Execute(); err != nil || e2.Len() != 0 {
		t.Fatalf("err=%v stderr=%q", err, e2.String())
	}
}

func TestMain(m *testing.M) {
	keyring.MockInit() // no test may reach the real OS keyring
	os.Exit(m.Run())
}
