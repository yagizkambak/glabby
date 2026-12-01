package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeRegistryHost(t *testing.T) {
	ok := map[string]string{
		"":                              "",
		"  ":                            "",
		"registry.corp":                 "registry.corp",
		" https://Registry.Corp:5050/ ": "registry.corp:5050",
		"reg.corp:5050/mirror/team-a":   "reg.corp:5050/mirror/team-a",
		"http://reg.corp//":             "reg.corp",
		"[::1]":                         "[::1]",
		"[2001:db8::1]:5050/mirror":     "[2001:db8::1]:5050/mirror",
		"HTTP://reg.corp":               "reg.corp",
		"localhost":                     "localhost",
		"localhost:5050":                "localhost:5050",
		"harbor:5050/g":                 "harbor:5050/g",
		"reg.corp:65535":                "reg.corp:65535",
		"reg.corp/a.b/c_d":              "reg.corp/a.b/c_d",
	}
	for in, want := range ok {
		got, err := NormalizeRegistryHost(in)
		if err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"reg corp", "reg.corp/a b", "$(id)", "reg.corp/$(id)", "`id`", "a..b", "reg.corp/a/../b",
		"reg.corp/..", "user:pw@reg.corp", "user@reg.corp:5050", "reg.corp:99999", "reg.corp:0",
		"reg.corp:", ".reg.corp", "reg.corp-", "reg.corp;ls", "reg.corp/a//b", "reg.corp/-x",
		"[::1", "[zz::1]", "[1.2.3.4]", "[::1]:99999", "[fe80::1%eth0]", "reg.corp\nx", "reg.corp?x=1",
		"harbor", "harbor/g/p", "ftp://reg.corp", "https://https://reg.corp", "reg.corp/a://b", "https://", "///", "http:///",
		"[:::]", "[1:2]", "[::1]x", "rég.corp", strings.Repeat("a", 300),
	}
	for _, in := range bad {
		if got, err := NormalizeRegistryHost(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestImageAddress(t *testing.T) {
	rows := []struct{ host, loc, want string }{
		{"", "gitlab.com:5050/g/p/img", "gitlab.com:5050/g/p/img"},
		{"registry.corp", "gitlab.com/g/p/img", "registry.corp/g/p/img"},
		{"registry.corp:5050", "gitlab.com:443/g/p", "registry.corp:5050/g/p"},
		{"https://Reg.Corp:5050/mirror/", "gitlab.com/g/p/img", "reg.corp:5050/mirror/g/p/img"},
		{"[::1]:5050", "gitlab.com/g", "[::1]:5050/g"},
		{"registry.corp", "no-slash", "no-slash"},
		{"$(id)", "gitlab.com/g/p", "gitlab.com/g/p"},
		{" ", "gitlab.com/g/p", "gitlab.com/g/p"},
		{"registry.corp", "", ""},
		{"registry.corp", "/g/p", "registry.corp/g/p"},
		{"registry.corp", "[::1]:5050/g/p", "registry.corp/g/p"},
		{"registry.corp", "host:5050/g", "registry.corp/g"},
	}
	for _, r := range rows {
		if got := (Context{RegistryHost: r.host}).ImageAddress(r.loc); got != r.want {
			t.Errorf("host %q loc %q = %q, want %q", r.host, r.loc, got, r.want)
		}
	}
}

func TestRegistryHostRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &Config{}
	cfg.Upsert(Context{Name: "corp", Host: "gitlab.corp", RegistryHost: "reg.corp:5050/m"})
	cfg.Upsert(Context{Name: "plain", Host: "gitlab.com"})
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Contexts[0].RegistryHost != "reg.corp:5050/m" || got.Contexts[1].RegistryHost != "" {
		t.Fatalf("round trip: %+v", got.Contexts)
	}
	raw, _ := os.ReadFile(path)
	if strings.Count(string(raw), "registry_host") != 1 {
		t.Fatalf("omitempty broken:\n%s", raw)
	}
}

func TestLoadRejectsBadRegistryHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	y := "current-context: a\ncontexts:\n- {name: a, host: gitlab.com}\n- {name: b, host: g.corp, registry_host: \"$(id)\"}\n"
	if err := os.WriteFile(path, []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "registry_host") || !strings.Contains(err.Error(), `"b"`) || strings.Contains(err.Error(), "$(id)") {
		t.Fatalf("strict Load: %v", err)
	}
	// Lenient loading and switching to the good context still work.
	if _, err := LoadLenient(path); err != nil {
		t.Fatalf("LoadLenient: %v", err)
	}
	if err := Update(path, func(c *Config) error { return c.Use("a") }); err != nil {
		t.Fatalf("switching blocked by another context: %v", err)
	}
	// Introducing a bad value is refused.
	err = Update(path, func(c *Config) error {
		c.Upsert(Context{Name: "a", Host: "gitlab.com", RegistryHost: "a b"})
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "registry_host") {
		t.Fatalf("Update accepted a bad value: %v", err)
	}
}

func TestRepairEitherOrder(t *testing.T) {
	fixes := map[string]func(*Context){
		"host first":     func(c *Context) { c.Host = "g.corp" },
		"registry first": func(c *Context) { c.RegistryHost = "reg.corp" },
	}
	for name, first := range fixes {
		path := filepath.Join(t.TempDir(), "config.yaml")
		y := "contexts:\n- {name: b, host: \"\", registry_host: \"harbor\"}\n"
		if err := os.WriteFile(path, []byte(y), 0o600); err != nil {
			t.Fatal(err)
		}
		cx, _ := mustLenient(t, path).Get("b")
		if err := cx.Problem(); err == nil || !strings.Contains(err.Error(), "no host") || !strings.Contains(err.Error(), "registry_host") {
			t.Fatalf("%s: Problem must list both: %v", name, err)
		}
		step := func(fix func(*Context)) {
			t.Helper()
			err := Update(path, func(c *Config) error {
				x, _ := c.Get("b")
				fix(&x)
				c.Upsert(x)
				return nil
			})
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		step(first)
		step(func(c *Context) {
			if c.Host == "" {
				c.Host = "g.corp"
			} else {
				c.RegistryHost = "reg.corp"
			}
		})
		if _, err := Load(path); err != nil {
			t.Fatalf("%s: still broken: %v", name, err)
		}
	}
}

func mustLenient(t *testing.T, path string) *Config {
	t.Helper()
	cfg, err := LoadLenient(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}
