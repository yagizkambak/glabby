package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/app"
)

func TestLoadMissingFile(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope", "config.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg == nil || cfg.CurrentContext != "" || len(cfg.Contexts) != 0 {
		t.Fatalf("want empty config, got %+v", cfg)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub")
	path := filepath.Join(dir, "config.yaml")
	cfg := &Config{Theme: "ocean-depths"}
	cfg.Upsert(Context{Name: "work", Host: "gitlab.com", Project: "g/s/p", CACert: "/ca.pem", PollInterval: 3 * time.Second})
	cfg.Upsert(Context{Name: "home", Host: "git.example.com"})
	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.CurrentContext != cfg.CurrentContext || got.Theme != "ocean-depths" || len(got.Contexts) != 2 || got.Contexts[0] != cfg.Contexts[0] || got.Contexts[1] != cfg.Contexts[1] {
		t.Fatalf("round trip mismatch: %+v vs %+v", got, cfg)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
	}
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, want 0700", di.Mode().Perm())
	}
}

func TestUseUnknown(t *testing.T) {
	cfg := &Config{}
	err := cfg.Use("ghost")
	if !errors.Is(err, ErrUnknownContext) {
		t.Fatalf("got %v, want ErrUnknownContext", err)
	}
}

func TestUpsertFirstBecomesCurrent(t *testing.T) {
	cfg := &Config{}
	cfg.Upsert(Context{Name: "a", Host: "h1"})
	cfg.Upsert(Context{Name: "b", Host: "h2"})
	cfg.Upsert(Context{Name: "a", Host: "h3"})
	if cfg.CurrentContext != "a" {
		t.Errorf("current = %q, want a", cfg.CurrentContext)
	}
	if len(cfg.Contexts) != 2 || cfg.Contexts[0].Host != "h3" || cfg.Contexts[1].Name != "b" {
		t.Errorf("unexpected contexts %+v", cfg.Contexts)
	}
	cur, err := cfg.Current()
	if err != nil || cur.Host != "h3" {
		t.Errorf("Current = %+v, %v", cur, err)
	}
}

func TestDeleteCurrentClears(t *testing.T) {
	cfg := &Config{}
	cfg.Upsert(Context{Name: "a"})
	cfg.Upsert(Context{Name: "b"})
	if err := cfg.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if cfg.CurrentContext != "" || len(cfg.Contexts) != 1 {
		t.Errorf("got %+v", cfg)
	}
	if _, err := cfg.Current(); !errors.Is(err, ErrNoContext) {
		t.Errorf("Current err = %v, want ErrNoContext", err)
	}
	if err := cfg.Delete("a"); !errors.Is(err, ErrUnknownContext) {
		t.Errorf("Delete unknown err = %v", err)
	}
}

func TestPollDefault(t *testing.T) {
	if got := (Context{}).Poll(); got != 5*time.Second {
		t.Errorf("Poll = %v", got)
	}
	if got := (Context{PollInterval: time.Second}).Poll(); got != time.Second {
		t.Errorf("Poll = %v", got)
	}
	if got := (Context{Host: "gitlab.com"}).BaseURL(); got != "https://gitlab.com" {
		t.Errorf("BaseURL = %q", got)
	}
}

func TestDefaultPathXDG(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, app.Name, "config.yaml")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestNormalizeHost(t *testing.T) {
	for in, want := range map[string]string{
		"gitlab.com":                       "gitlab.com",
		"https://gitlab.com":               "gitlab.com",
		"  HTTPS://GitLab.com/ ":           "gitlab.com",
		"http://gitlab.example.com:8443//": "gitlab.example.com:8443",
		"gitlab.com/group/proj":            "gitlab.com",
		"https://gitlab.com/group/":        "gitlab.com",
		"":                                 "",
	} {
		if got := NormalizeHost(in); got != want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
	if got := (Context{Host: "https://GitLab.com/"}).BaseURL(); got != "https://gitlab.com" {
		t.Errorf("BaseURL = %q", got)
	}
}

func TestLoadRejectsUnknownCurrentContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("current-context: ghost\ncontexts:\n  - name: a\n    host: gitlab.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); !errors.Is(err, ErrDanglingContext) {
		t.Fatalf("want ErrDanglingContext, got %v", err)
	}
	if err := os.WriteFile(path, []byte("contexts:\n  - name: a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("want error for empty host")
	}
}

func TestUpdateConcurrentNoLostWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	seed := &Config{}
	seed.Upsert(Context{Name: "a", Host: "gitlab.com"})
	if err := seed.Save(path); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 2)
	go func() { errs <- Update(path, func(c *Config) error { c.Theme = "ocean-depths"; return nil }) }()
	go func() {
		errs <- Update(path, func(c *Config) error { c.Upsert(Context{Name: "b", Host: "git.example.com"}); return nil })
	}()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Theme != "ocean-depths" || len(got.Contexts) != 2 {
		t.Fatalf("lost write: %+v", got)
	}
}

func TestUpdateRepairsInvalidConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("current-context: ghost\ncontexts:\n  - name: a\n    host: gitlab.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLenient(path); err != nil {
		t.Fatalf("lenient load: %v", err)
	}
	if err := Update(path, func(c *Config) error { return c.Use("a") }); err != nil {
		t.Fatalf("repair: %v", err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("still invalid: %v", err)
	}
}

func TestLoadErrorsHideYAMLFragments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("contexts: [secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.HasPrefix(err.Error(), "config is not valid YAML") {
		t.Fatalf("got %v", err)
	}
	if err := os.WriteFile(path, []byte("contexts:\n  - name: b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Load(path)
	if err == nil || err.Error() != `invalid config (config.yaml): context "b" has no host` {
		t.Fatalf("got %v", err)
	}
}

func TestUpdateRepairsTwoProblemsOneAtATime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := "current-context: ghost\ncontexts:\n  - name: a\n    host: gitlab.com\n  - name: b\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Update(path, func(c *Config) error { return c.Use("a") }); err != nil {
		t.Fatalf("first repair: %v", err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("one problem should remain")
	}
	if err := Update(path, func(c *Config) error { return c.Delete("b") }); err != nil {
		t.Fatalf("second repair: %v", err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("still invalid: %v", err)
	}
	// A change that adds a problem is still rejected.
	err := Update(path, func(c *Config) error { c.Upsert(Context{Name: "c"}); return nil })
	if err == nil || !strings.Contains(err.Error(), `context "c" has no host`) {
		t.Fatalf("got %v", err)
	}
}

func TestDefaultPathHasNoFilesystemEffect(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, app.Name)
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // loose on purpose
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", base)
	if _, err := DefaultPath(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o755 {
		t.Fatalf("DefaultPath chmod-ed the directory: %v", fi.Mode().Perm())
	}
	path, _ := DefaultPath()
	if err := Update(path, func(c *Config) error { c.Theme = "x"; return nil }); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("Update did not tighten the app dir: %v", fi.Mode().Perm())
	}
	other := filepath.Join(t.TempDir(), "user")
	if err := os.Mkdir(other, 0o755); err != nil { //nolint:gosec // loose on purpose
		t.Fatal(err)
	}
	if err := Update(filepath.Join(other, "c.yaml"), func(*Config) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(other); fi.Mode().Perm() != 0o755 {
		t.Fatalf("user dir chmod-ed: %v", fi.Mode().Perm())
	}
}

func TestGetAndUseUnknownContext(t *testing.T) {
	cfg := &Config{}
	cfg.Upsert(Context{Name: "work", Host: "gitlab.com"})
	if got, err := cfg.Get("work"); err != nil || got.Host != "gitlab.com" {
		t.Fatalf("Get(work) = %+v, %v", got, err)
	}
	cases := map[string]func() error{
		"Get": func() error { _, err := cfg.Get("nope"); return err },
		"Use": func() error { return cfg.Use("nope") },
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			err := fn()
			if !errors.Is(err, ErrUnknownContext) || !strings.Contains(err.Error(), "nope") {
				t.Fatalf("err = %v, want ErrUnknownContext naming nope", err)
			}
			if cfg.CurrentContext != "work" {
				t.Fatalf("current changed to %q", cfg.CurrentContext)
			}
		})
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	cases := []struct {
		name, content, want string
	}{
		{"with line", "contexts: [\n  - name: x\n    host: glpat-test-secret\n  : :\n", "not valid YAML"},
		{"wrong type", "contexts: glpat-test-secret\n", "not valid YAML"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, load := range []func(string) (*Config, error){Load, LoadLenient} {
				requireInvalidYAML(t, load, path, c.want)
			}
		})
	}
}

// requireInvalidYAML checks that load fails with want and without quoting the file.
func requireInvalidYAML(t *testing.T, load func(string) (*Config, error), path, want string) {
	t.Helper()
	_, err := load(path)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if strings.Contains(err.Error(), "glpat-") {
		t.Fatal("error quotes file content")
	}
}

func TestParseSize(t *testing.T) {
	good := map[string]int64{"1": 1, "500MiB": 500 << 20, "2GiB": 2 << 30, "2gib": 2 << 30, " 3 KiB ": 3 << 10, "7B": 7}
	for in, want := range good {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-1", "GiB", "1TiB", "1.5GiB", "9999999999GiB", "99999999999999999999", "1 2"} {
		if _, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) accepted", in)
		}
	}
}

func TestMaxDownload(t *testing.T) {
	if n, err := (&Config{}).MaxDownload(); err != nil || n != 2<<30 {
		t.Fatalf("default = %d, %v", n, err)
	}
	if n, err := (&Config{DownloadMaxSize: "1MiB"}).MaxDownload(); err != nil || n != 1<<20 {
		t.Fatalf("set = %d, %v", n, err)
	}
	if _, err := (&Config{DownloadMaxSize: "x"}).MaxDownload(); err == nil || !strings.Contains(err.Error(), "download_max_size") {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigExperimentalRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := (&Config{Experimental: []string{"one", "celebrate"}}).Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Experimental) != 2 || got.Experimental[0] != "one" || got.Experimental[1] != "celebrate" {
		t.Fatalf("Experimental = %v", got.Experimental)
	}
	if err := (&Config{}).Save(path); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "experimental") {
		t.Fatalf("empty list must be omitted: %s", data)
	}
}

func TestConfigCelebrateSoundRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := (&Config{CelebrateSound: true}).Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || !got.CelebrateSound {
		t.Fatalf("CelebrateSound = %v, err = %v", got.CelebrateSound, err)
	}
	if err := (&Config{}).Save(path); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "celebrate_sound") {
		t.Fatalf("false must be omitted: %s", data)
	}
}

func TestParseHostAccepts(t *testing.T) {
	for in, want := range map[string]string{
		"[::1]:8443":                  "[::1]:8443",
		"https://[2001:DB8::1]/g/p":   "[2001:db8::1]",
		"GitLab.Example.com:8443/sub": "gitlab.example.com:8443",
		"git_lab-1.example.com":       "git_lab-1.example.com",
		"gitlab.com:":                 "gitlab.com",
		"https://gitlab.com:/g":       "gitlab.com",
	} {
		if got, err := ParseHost(in); err != nil || got != want {
			t.Errorf("ParseHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestParseHostRefuses(t *testing.T) {
	for _, in := range []string{
		"gitlab.com@evil.com", `gitlab.com\@evil.com`, "gitlab.com#@evil.com", "gitlab.com?x",
		"//gitlab.com", "user:pa55word@gitlab.com", "https://user:pa55word@gitlab.com/x",
		"gitlab.com::", "gitlab.com/x://evil.com", "a;b.com", "git\x7flab.com", `[::1]\x`, "gitlab.com:abc", "gitlab.com:80a", "git lab.com", "git\tlab.com",
		"gitlab\x00.com", "gitlab\x1b.com", `gitlab.com\evil.com`, "gitlab。com", "gé.com",
		"https://", "://gitlab.com", "gitlab.com%2f", "[::1", "gitlab.com:8080:9",
	} {
		got, err := ParseHost(in)
		if err == nil || got != "" {
			t.Errorf("ParseHost(%q) = %q, %v; want an error", in, got, err)
			continue
		}
		if strings.Contains(err.Error(), "pa55word") {
			t.Errorf("error echoes the password: %v", err)
		}
		if NormalizeHost(in) != "" {
			t.Errorf("NormalizeHost(%q) must be empty", in)
		}
	}
}

func TestBadHostContextIsAProblemNotUnreadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "contexts:\n  - name: ok\n    host: gitlab.com\n  - name: bad\n    host: user:pa55word@gitlab.com\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadLenient(path)
	if err != nil || len(cfg.Contexts) != 2 {
		t.Fatalf("LoadLenient: %v %v", cfg, err)
	}
	err = cfg.Contexts[1].Problem()
	if err == nil || !strings.Contains(err.Error(), `context "bad": host`) || strings.Contains(err.Error(), "pa55word") {
		t.Fatalf("Problem = %v", err)
	}
	if cfg.Contexts[0].Problem() != nil {
		t.Fatal("good context flagged")
	}
	if _, err := Load(path); err == nil || strings.Contains(err.Error(), "pa55word") {
		t.Fatalf("Load = %v", err)
	}
}

func TestHostLabelNeverShowsCredentials(t *testing.T) {
	for host, want := range map[string]string{
		"https://GitLab.com/":     "gitlab.com",
		"u:pa55word@host.example": "(invalid host)",
		"":                        "",
	} {
		if got := (Context{Host: host}).HostLabel(); got != want {
			t.Errorf("HostLabel(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestTelemetryFieldsRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	in := &Config{Telemetry: "on"}
	if err := in.Save(p); err != nil {
		t.Fatal(err)
	}
	out, err := Load(p)
	if err != nil || out.Telemetry != "on" {
		t.Fatalf("got %+v, err %v", out, err)
	}
	empty := filepath.Join(t.TempDir(), "empty.yaml")
	if err := (&Config{}).Save(empty); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(empty)
	if strings.Contains(string(raw), "telemetry") {
		t.Fatalf("unset telemetry must not be written: %s", raw)
	}
}
