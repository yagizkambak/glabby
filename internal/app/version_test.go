package app

import "testing"

func TestResolveVersion(t *testing.T) {
	for _, c := range []struct{ set, module, want string }{
		{"1.0.0", "v1.0.0", "1.0.0"},         // release build: -ldflags wins
		{"1.0.0", "(devel)", "1.0.0"},        // release build from a plain checkout
		{"dev", "v1.0.0", "1.0.0"},           // go install ...@v1.0.0
		{"dev", "v1.2.3-rc.1", "1.2.3-rc.1"}, // pre-release tag
		{"dev", "v1.0.1-0.20261202101500-abcdef123456+dirty", "1.0.1-0.20261202101500-abcdef123456+dirty"}, // go build in a checkout
		{"dev", "(devel)", "dev"},       // no version recorded
		{"dev", "", "dev"},              // no build info
		{"dev", "1.0.0", "dev"},         // not a module version
		{"dev", "v1.0.0\x1b[2J", "dev"}, // never draw control characters
		{"dev", "v1.0.0 extra", "dev"},
	} {
		if got := resolveVersion(c.set, c.module); got != c.want {
			t.Errorf("resolveVersion(%q, %q) = %q, want %q", c.set, c.module, got, c.want)
		}
	}
}
