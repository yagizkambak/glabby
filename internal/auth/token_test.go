package auth

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/config"
)

type fakeKeyring struct {
	data map[string]string
	err  error
}

func (f *fakeKeyring) Get(service, user string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	v, ok := f.data[service+"/"+user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (f *fakeKeyring) Set(service, user, secret string) error {
	f.data[service+"/"+user] = secret
	return nil
}

func (f *fakeKeyring) Delete(service, user string) error {
	if _, ok := f.data[service+"/"+user]; !ok {
		return keyring.ErrNotFound
	}
	delete(f.data, service+"/"+user)
	return nil
}

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// kr is a keyring holding tok for context user, bound to host.
func kr(user, host, tok string) *fakeKeyring {
	f := &fakeKeyring{data: map[string]string{}}
	if err := StoreToken(f, user, host, tok); err != nil {
		panic(err)
	}
	return f
}

// legacyKr is a keyring with an unbound (old version) entry.
func legacyKr(user, tok string) *fakeKeyring {
	return &fakeKeyring{data: map[string]string{app.Name + "/" + user: tok}}
}

var gitlabCtx = config.Context{Name: "work", Host: "gitlab.com"}

func TestResolverEnvWins(t *testing.T) {
	r := Resolver{Getenv: env(map[string]string{"GITLAB_TOKEN": "a"}), Keyring: kr("work", "gitlab.com", "b"), GlabConfigPath: "testdata/missing.yml"}
	tok, src, err := r.Token(gitlabCtx)
	if err != nil || tok != "a" || src != SourceEnv {
		t.Fatalf("token match=%v src=%q err=%v", tok == "a", src, err)
	}
}

func TestResolverEnvHostMismatch(t *testing.T) {
	r := Resolver{Getenv: env(map[string]string{"GITLAB_TOKEN": "a", "GITLAB_HOST": "other.example"}), Keyring: kr("work", "gitlab.com", "b"), GlabConfigPath: "testdata/missing.yml"}
	tok, src, err := r.Token(gitlabCtx)
	if err != nil || tok != "b" || src != SourceKeyring {
		t.Fatalf("token match=%v src=%q err=%v", tok == "b", src, err)
	}
}

func TestResolverEnvHostMatchIgnoresScheme(t *testing.T) {
	r := Resolver{Getenv: env(map[string]string{"GITLAB_TOKEN": "a", "GITLAB_HOST": "https://gitlab.com/"}), GlabConfigPath: "testdata/missing.yml"}
	tok, src, err := r.Token(gitlabCtx)
	if err != nil || tok != "a" || src != SourceEnv {
		t.Fatalf("token match=%v src=%q err=%v", tok == "a", src, err)
	}
}

func TestResolverEnvHostScope(t *testing.T) {
	glabPath := writeGlab(t, "hosts:\n  gitlab.com:\n    token: glab-com\n  git.corp.example:\n    token: glab-corp\n")
	missing := "testdata/missing.yml"
	corpCtx := config.Context{Name: "corp", Host: "git.corp.example"}

	cases := []struct {
		name     string
		env      map[string]string
		ctx      config.Context
		keyring  Keyring
		glabPath string
		wantTok  string
		wantSrc  Source
		wantErr  error
	}{
		{
			name:     "unset GITLAB_HOST matches gitlab.com",
			env:      map[string]string{"GITLAB_TOKEN": "env-tok"},
			ctx:      gitlabCtx,
			glabPath: missing,
			wantTok:  "env-tok",
			wantSrc:  SourceEnv,
		},
		{
			name:     "unset GITLAB_HOST matches normalized GitLab.com/",
			env:      map[string]string{"GITLAB_TOKEN": "env-tok"},
			ctx:      config.Context{Name: "work", Host: "GitLab.com/"},
			glabPath: missing,
			wantTok:  "env-tok",
			wantSrc:  SourceEnv,
		},
		{
			name:     "unset GITLAB_HOST matches https://gitlab.com",
			env:      map[string]string{"GITLAB_TOKEN": "env-tok"},
			ctx:      config.Context{Name: "work", Host: "https://gitlab.com"},
			glabPath: missing,
			wantTok:  "env-tok",
			wantSrc:  SourceEnv,
		},
		{
			name:     "unset GITLAB_HOST ignores self-managed host and falls back to keyring",
			env:      map[string]string{"GITLAB_TOKEN": "env-tok"},
			ctx:      corpCtx,
			keyring:  kr("corp", "git.corp.example", "kr-corp"),
			glabPath: glabPath,
			wantTok:  "kr-corp",
			wantSrc:  SourceKeyring,
		},
		{
			name:     "unset GITLAB_HOST ignores self-managed host and falls back to glab",
			env:      map[string]string{"GITLAB_TOKEN": "env-tok"},
			ctx:      corpCtx,
			glabPath: glabPath,
			wantTok:  "glab-corp",
			wantSrc:  SourceGlab,
		},
		{
			name:     "unset GITLAB_HOST ignores self-managed host with no fallback",
			env:      map[string]string{"GITLAB_TOKEN": "env-tok"},
			ctx:      corpCtx,
			glabPath: missing,
			wantErr:  ErrNoToken,
		},
		{
			name:     "matching GITLAB_HOST applies to self-managed host",
			env:      map[string]string{"GITLAB_TOKEN": "env-corp", "GITLAB_HOST": "git.corp.example"},
			ctx:      corpCtx,
			keyring:  kr("corp", "git.corp.example", "kr-corp"),
			glabPath: glabPath,
			wantTok:  "env-corp",
			wantSrc:  SourceEnv,
		},
		{
			name:     "matching GITLAB_HOST normalizes scheme and case for self-managed host",
			env:      map[string]string{"GITLAB_TOKEN": "env-corp", "GITLAB_HOST": "https://Git.Corp.Example/"},
			ctx:      corpCtx,
			glabPath: missing,
			wantTok:  "env-corp",
			wantSrc:  SourceEnv,
		},
		{
			name:     "self-managed GITLAB_HOST ignores gitlab.com and falls back to keyring",
			env:      map[string]string{"GITLAB_TOKEN": "env-corp", "GITLAB_HOST": "git.corp.example"},
			ctx:      gitlabCtx,
			keyring:  kr("work", "gitlab.com", "kr-com"),
			glabPath: glabPath,
			wantTok:  "kr-com",
			wantSrc:  SourceKeyring,
		},
		{
			name:     "self-managed GITLAB_HOST ignores gitlab.com and falls back to glab",
			env:      map[string]string{"GITLAB_TOKEN": "env-corp", "GITLAB_HOST": "git.corp.example"},
			ctx:      gitlabCtx,
			glabPath: glabPath,
			wantTok:  "glab-com",
			wantSrc:  SourceGlab,
		},
		{
			name:     "whitespace GITLAB_HOST fails closed on self-managed host",
			env:      map[string]string{"GITLAB_TOKEN": "env-tok", "GITLAB_HOST": "   "},
			ctx:      corpCtx,
			glabPath: missing,
			wantErr:  ErrNoToken,
		},
		{
			name:     "whitespace GITLAB_HOST fails closed on gitlab.com",
			env:      map[string]string{"GITLAB_TOKEN": "env-tok", "GITLAB_HOST": "   "},
			ctx:      gitlabCtx,
			glabPath: missing,
			wantErr:  ErrNoToken,
		},
		{
			name:     "scheme-only GITLAB_HOST does not match empty host",
			env:      map[string]string{"GITLAB_TOKEN": "env-tok", "GITLAB_HOST": "https://"},
			ctx:      config.Context{Name: "empty", Host: ""},
			glabPath: missing,
			wantErr:  ErrNoToken,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Resolver{Getenv: env(c.env), Keyring: c.keyring, GlabConfigPath: c.glabPath}
			tok, src, err := r.Token(c.ctx)
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err = %v, want %v", err, c.wantErr)
			}
			if tok != c.wantTok || src != c.wantSrc {
				t.Fatalf("token match=%v src=%q, want src=%q", tok == c.wantTok, src, c.wantSrc)
			}
		})
	}
}

func TestResolverKeyringUnavailableFallsThrough(t *testing.T) {
	r := Resolver{Getenv: env(nil), Keyring: &fakeKeyring{err: errors.New("dbus: no such service")}, GlabConfigPath: "testdata/glab-config.yml"}
	tok, src, err := r.Token(gitlabCtx)
	if err != nil || tok != "glpat-fixture" || src != SourceGlab {
		t.Fatalf("token match=%v src=%q err=%v", tok == "glpat-fixture", src, err)
	}
}

func TestResolverGlabEmptyToken(t *testing.T) {
	r := Resolver{Getenv: env(nil), GlabConfigPath: "testdata/glab-config.yml"}
	_, _, err := r.Token(config.Context{Name: "e", Host: "empty.example"})
	if !errors.Is(err, ErrNoToken) {
		t.Fatalf("want ErrNoToken, got %v", err)
	}
	if !strings.Contains(err.Error(), `"e"`) || !strings.Contains(err.Error(), "empty.example") {
		t.Fatalf("error lacks context: %v", err)
	}
}

func TestResolverMissingGlabFile(t *testing.T) {
	r := Resolver{Getenv: env(nil), GlabConfigPath: "testdata/nope.yml"}
	if _, _, err := r.Token(gitlabCtx); !errors.Is(err, ErrNoToken) {
		t.Fatalf("want ErrNoToken, got %v", err)
	}
}

func TestErrNoTokenMentionsReadme(t *testing.T) {
	if !strings.Contains(ErrNoToken.Error(), "README.md#token") {
		t.Fatal(ErrNoToken)
	}
}

func TestResolverGlabHostNormalized(t *testing.T) {
	r := Resolver{Getenv: env(nil), GlabConfigPath: "testdata/glab-config.yml"}
	tok, src, err := r.Token(config.Context{Name: "w", Host: "GitLab.com/"})
	if err != nil || tok != "glpat-fixture" || src != SourceGlab {
		t.Fatalf("token match=%v src=%q err=%v", tok == "glpat-fixture", src, err)
	}
}

func TestResolverGlabConfigDir(t *testing.T) {
	dir, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	data, err := os.ReadFile(filepath.Join(dir, "glab-config.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yml"), data, 0o600); err != nil { //nolint:gosec // cfgDir is t.TempDir
		t.Fatal(err)
	}
	r := Resolver{Getenv: env(map[string]string{"GLAB_CONFIG_DIR": cfgDir})}
	tok, src, err := r.Token(gitlabCtx)
	if err != nil || tok != "glpat-fixture" || src != SourceGlab {
		t.Fatalf("token match=%v src=%q err=%v", tok == "glpat-fixture", src, err)
	}
}

func TestResolverReresolvesUpdatedGlabToken(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	write := func(tok string) {
		t.Helper()
		content := "hosts:\n  gitlab.com:\n    token: " + tok + "\n"
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("oauth-token-1")
	r := Resolver{Getenv: env(nil), GlabConfigPath: cfgPath}
	tok1, src1, err := r.Token(gitlabCtx)
	if err != nil || tok1 != "oauth-token-1" || src1 != SourceGlab {
		t.Fatalf("first resolve: match=%v src=%q err=%v", tok1 == "oauth-token-1", src1, err)
	}
	write("oauth-token-2")
	tok2, src2, err := r.Token(gitlabCtx)
	if err != nil || tok2 != "oauth-token-2" || src2 != SourceGlab {
		t.Fatalf("second resolve: match=%v src=%q err=%v", tok2 == "oauth-token-2", src2, err)
	}
}

func writeGlab(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestGlabTokenEdgeCases(t *testing.T) {
	multi := "hosts:\n  gitlab.example.org:\n    token: glpat-test-other\n  git.corp.io:\n    token: glpat-test-corp\n"
	cases := []struct {
		name string
		host string
		path func(t *testing.T) string
		want string
	}{
		{"invalid yaml", "gitlab.com", func(t *testing.T) string { return writeGlab(t, "hosts: [unclosed\n\t: :") }, ""},
		{"unreadable (directory)", "gitlab.com", func(t *testing.T) string { return t.TempDir() }, ""},
		{"no matching host", "gitlab.com", func(t *testing.T) string { return writeGlab(t, multi) }, ""},
		{"empty host fails closed", "", func(t *testing.T) string {
			return writeGlab(t, "hosts:\n  \"\":\n    token: glpat-test-empty\n")
		}, ""},
		{"scheme-only host fails closed", "https://", func(t *testing.T) string {
			return writeGlab(t, "hosts:\n  \"https://\":\n    token: glpat-test-scheme\n")
		}, ""},
		{"matching among several", "gitlab.com", func(t *testing.T) string {
			return writeGlab(t, multi+"  gitlab.com:\n    token: glpat-test-com\n")
		}, "glpat-test-com"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Resolver{GlabConfigPath: c.path(t)}
			if got := r.glabToken(c.host, env(nil)); got != c.want {
				t.Fatalf("token match = %v (len %d), want len %d", got == c.want, len(got), len(c.want))
			}
		})
	}
}

func TestGlabTokenPrecedence(t *testing.T) {
	file := writeGlab(t, "hosts:\n  gitlab.com:\n    token: glpat-test-explicit\n")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte("hosts:\n  gitlab.com:\n    token: glpat-test-dir\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		r    Resolver
		env  map[string]string
		want string
	}{
		{"explicit path beats GLAB_CONFIG_DIR", Resolver{GlabConfigPath: file}, map[string]string{"GLAB_CONFIG_DIR": dir}, "glpat-test-explicit"},
		{"GLAB_CONFIG_DIR beats XDG", Resolver{}, map[string]string{"GLAB_CONFIG_DIR": dir, "XDG_CONFIG_HOME": t.TempDir()}, "glpat-test-dir"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := c.r
			if got := r.glabToken("gitlab.com", env(c.env)); got != c.want {
				t.Fatalf("wrong token source (got len %d)", len(got))
			}
		})
	}
}

func TestResolverEnvHostTrickyInputsGetNoToken(t *testing.T) {
	for _, h := range []string{"gitlab.com@evil.com", `gitlab.com\@evil.com`, "gitlab.com#@evil.com", "gitlab.com?x", "//gitlab.com", "gitlab。com"} {
		for _, ctxHost := range []string{h, "gitlab.com"} {
			r := Resolver{Getenv: env(map[string]string{"GITLAB_TOKEN": "a", "GITLAB_HOST": h}), GlabConfigPath: "testdata/missing.yml"}
			if tok, _, err := r.Token(config.Context{Name: "x", Host: ctxHost}); err == nil || tok != "" {
				t.Errorf("GITLAB_HOST=%q ctx=%q: got token", h, ctxHost)
			}
		}
	}
}

const hostileSecret = "glpat-SECRET-do-not-leak" //nolint:gosec // fake token

func noFallback(k Keyring) Resolver {
	return Resolver{Getenv: env(nil), Keyring: k, GlabConfigPath: "testdata/missing.yml"}
}

// A token stored for host A is never returned for a context that now points at B.
func TestKeyringHostChangeDoesNotSendToken(t *testing.T) {
	k := kr("work", "gitlab.com", hostileSecret)
	tok, _, err := noFallback(k).Token(config.Context{Name: "work", Host: "other.example"})
	if tok != "" || !errors.Is(err, ErrKeyringHostMismatch) || !errors.Is(err, ErrNoToken) {
		t.Fatalf("tok set=%v err=%v", tok != "", err)
	}
	if !strings.Contains(err.Error(), "set-token") || strings.Contains(err.Error(), hostileSecret) {
		t.Fatalf("message = %q", err)
	}
}

func TestKeyringHostSpellingsMatch(t *testing.T) {
	k := kr("work", "gitlab.com", "tok")
	for _, h := range []string{"GitLab.com", "gitlab.com/", "https://gitlab.com", "https://GITLAB.com/", " gitlab.com "} {
		tok, src, err := noFallback(k).Token(config.Context{Name: "work", Host: h})
		if err != nil || tok != "tok" || src != SourceKeyring {
			t.Errorf("host %q: err=%v src=%q", h, err, src)
		}
	}
	// Binding stored with a decorated spelling is normalised too.
	k2 := kr("work", "https://GitLab.com/", "tok")
	if tok, _, err := noFallback(k2).Token(gitlabCtx); err != nil || tok != "tok" {
		t.Errorf("decorated binding: err=%v", err)
	}
}

func TestKeyringLookalikeHostsDoNotMatch(t *testing.T) {
	k := kr("work", "gitlab.com", hostileSecret)
	for _, h := range []string{
		"gitlab.com@evil.com", "https://gitlab.com@evil.com", "gitlab.com.evil.com", "evilgitlab.com",
		"user:pw@gitlab.com", "xn--gitlb-6ve.com", "gitlab.com:8443", "gitlab.com:443", "gitlаb.com", "",
	} {
		if tok, _, _ := noFallback(k).Token(config.Context{Name: "work", Host: h}); tok != "" {
			t.Errorf("host %q got the token", h)
		}
	}
}

// A hostile binding value must not match either.
func TestKeyringBindingLookalikeDoesNotMatch(t *testing.T) {
	for _, bound := range []string{"gitlab.com@evil.com", "gitlab.com.evil.com", "xn--gitlb-6ve.com"} {
		k := kr("work", "gitlab.com", "x")
		k.data[app.Name+"/work"] = `{"host":"` + bound + `","token":"` + hostileSecret + `"}`
		if tok, _, _ := noFallback(k).Token(gitlabCtx); tok != "" {
			t.Errorf("binding %q matched gitlab.com", bound)
		}
	}
}

// An old unbound entry cannot be tied to a host, so it is ignored (fail closed).
func TestKeyringLegacyEntryIgnored(t *testing.T) {
	tok, _, err := noFallback(legacyKr("work", hostileSecret)).Token(gitlabCtx)
	if tok != "" || !errors.Is(err, ErrKeyringUnbound) || errors.Is(err, ErrKeyringHostMismatch) {
		t.Fatalf("tok set=%v err=%v", tok != "", err)
	}
	if strings.Contains(err.Error(), hostileSecret) {
		t.Fatal("error leaks token")
	}
}

// A legacy value that happens to be JSON without a host is still unbound.
func TestKeyringLegacyJSONLookalikeIgnored(t *testing.T) {
	for _, v := range []string{`{"token":"` + hostileSecret + `"}`, `{"host":"","token":"x"}`, `{"host":"gitlab.com"}`, `[]`} {
		if tok, _, _ := noFallback(legacyKr("work", v)).Token(gitlabCtx); tok != "" {
			t.Errorf("value %q used", v)
		}
	}
}

// A refused keyring entry still lets the host-bound glab token win.
func TestKeyringMismatchFallsThroughToGlab(t *testing.T) {
	k := kr("work", "gitlab.com", hostileSecret)
	r := Resolver{Getenv: env(nil), Keyring: k, GlabConfigPath: writeGlab(t, "hosts:\n  other.example:\n    token: glab-other\n")}
	tok, src, err := r.Token(config.Context{Name: "work", Host: "other.example"})
	if err != nil || tok != "glab-other" || src != SourceGlab {
		t.Fatalf("src=%q err=%v", src, err)
	}
}

func TestStoreTokenRejectsUnusableHost(t *testing.T) {
	k := &fakeKeyring{data: map[string]string{}}
	for _, h := range []string{"", "gitlab.com@evil.com", "https://"} {
		if err := StoreToken(k, "work", h, hostileSecret); err == nil {
			t.Errorf("host %q accepted", h)
		}
	}
	if len(k.data) != 0 {
		t.Fatal("keyring written")
	}
}

func TestRefusalReasonsAndHint(t *testing.T) {
	_, _, err := noFallback(kr("work", "gitlab.com", hostileSecret)).Token(config.Context{Name: "work", Host: "other.example"})
	if !errors.Is(err, ErrKeyringHostMismatch) || errors.Is(err, ErrKeyringUnbound) ||
		!strings.Contains(err.Error(), "`config set-token \"work\"`") || !strings.Contains(err.Error(), "--config") {
		t.Fatalf("mismatch err = %v", err)
	}
	_, _, err = noFallback(legacyKr("work", hostileSecret)).Token(gitlabCtx)
	if !errors.Is(err, ErrKeyringUnbound) || !errors.Is(err, ErrNoToken) || !strings.Contains(err.Error(), "older version") ||
		strings.Contains(err.Error(), "no token in") {
		t.Fatalf("unbound err = %v", err)
	}
	empty := kr("work", "gitlab.com", "x")
	empty.data[app.Name+"/work"] = `{"host":"gitlab.com","token":""}`
	_, _, err = noFallback(empty).Token(gitlabCtx)
	if !errors.Is(err, ErrKeyringEmpty) || errors.Is(err, ErrKeyringUnbound) {
		t.Fatalf("empty-token err = %v", err)
	}
}

func TestRefusalLogsDebugLine(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	r := Resolver{
		Getenv: env(nil), Keyring: kr("work", "gitlab.com", hostileSecret),
		GlabConfigPath: writeGlab(t, "hosts:\n  other.example:\n    token: glab-other\n"),
	}
	if _, src, err := r.Token(config.Context{Name: "work", Host: "other.example"}); err != nil || src != SourceGlab {
		t.Fatalf("src=%q err=%v", src, err)
	}
	out := buf.String()
	if !strings.Contains(out, "work") || !strings.Contains(out, "another host") || strings.Contains(out, hostileSecret) || strings.Contains(out, "glab-other") {
		t.Fatalf("log = %q", out)
	}
}

func TestErrNoTokenPlainBranchUsesHostLabel(t *testing.T) {
	_, _, err := noFallback(nil).Token(config.Context{Name: "w", Host: "https://u:" + "pa55word@gitlab.com"})
	if err == nil || strings.Contains(err.Error(), "pa55word") {
		t.Fatalf("err = %v", err)
	}
}

func TestClearToken(t *testing.T) {
	cases := []struct {
		name string
		k    *fakeKeyring
		host string
		want ClearResult
		left int
	}{
		{"bound to old host", kr("w", "gitlab.com", "t"), "GitLab.com/", ClearRemoved, 0},
		{"nothing there", &fakeKeyring{data: map[string]string{}}, "gitlab.com", ClearNothing, 0},
		{"bound elsewhere", kr("w", "other.example", "t"), "gitlab.com", ClearKept, 1},
		{"legacy", legacyKr("w", "t"), "gitlab.com", ClearRemoved, 0},
	}
	for _, c := range cases {
		res, err := ClearToken(c.k, "w", c.host)
		if err != nil || res != c.want || len(c.k.data) != c.left {
			t.Errorf("%s: res=%v err=%v left=%d", c.name, res, err, len(c.k.data))
		}
	}
	if _, err := ClearToken(&fakeKeyring{err: errors.New("dbus: no such service")}, "w", "gitlab.com"); err == nil {
		t.Error("unreachable keyring must be an error")
	}
}

func TestOtherHostEntry(t *testing.T) {
	if !OtherHostEntry(kr("w", "other.example", "t"), "w", "gitlab.com") {
		t.Error("entry for another host not reported")
	}
	if OtherHostEntry(kr("w", "gitlab.com", "t"), "w", "GitLab.com/") || OtherHostEntry(legacyKr("w", "t"), "w", "gitlab.com") ||
		OtherHostEntry(&fakeKeyring{data: map[string]string{}}, "w", "gitlab.com") {
		t.Error("reported for same host, legacy or missing entry")
	}
}

func TestMain(m *testing.M) {
	keyring.MockInit() // no test may reach the real OS keyring
	os.Exit(m.Run())
}
