package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

func themeCfg(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := (&config.Config{Theme: name}).Save(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolveTheme(t *testing.T) {
	t.Cleanup(func() { _ = theme.Apply("") })
	cases := []struct {
		name, flag, cfg, want string
		warn, err             bool
	}{
		{name: "none", want: "charcoal-orange"},
		{name: "config", cfg: "forest-canopy", want: "forest-canopy"},
		{name: "flag wins", flag: "arctic-frost", cfg: "forest-canopy", want: "arctic-frost"},
		{name: "bad config falls back", cfg: "bogus", want: "charcoal-orange", warn: true},
		{name: "bad flag errors", flag: "bogus", err: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_ = theme.Apply("")
			warn, err := resolveTheme(c.flag, themeCfg(t, c.cfg))
			if (err != nil) != c.err {
				t.Fatalf("err = %v", err)
			}
			if c.err {
				return
			}
			if (warn != "") != c.warn || (c.warn && !strings.Contains(warn, "bogus")) {
				t.Fatalf("warn = %q", warn)
			}
			if theme.Current() != c.want {
				t.Fatalf("current = %q, want %q", theme.Current(), c.want)
			}
		})
	}
}
