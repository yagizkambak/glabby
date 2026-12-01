package theme

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// scannable reports whether p is a non-test Go source file outside this package.
func scannable(p string, d fs.DirEntry) bool {
	slash := filepath.ToSlash(p)
	return !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") && !strings.Contains(slash, "internal/ui/theme/")
}

// TestNoStrayColourLiterals enforces that hex colour literals live only in this package.
func TestNoStrayColourLiterals(t *testing.T) {
	re := regexp.MustCompile(`lipgloss\.Color\("#|"#[0-9a-fA-F]{6}"`)
	for _, root := range []string{"../../../internal", "../../../cmd"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !scannable(p, d) {
				return err
			}
			b, err := os.ReadFile(p) //nolint:gosec // walks this repository only
			if err != nil {
				return err
			}
			if re.Match(b) {
				t.Errorf("%s has a hard-coded colour literal; use internal/ui/theme", p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
