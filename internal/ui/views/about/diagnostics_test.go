package about

import (
	"runtime"
	"testing"

	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/app"
)

func TestAboutThisBuild(t *testing.T) {
	b := thisBuild()
	if b.version != app.Version || b.goVersion != runtime.Version() || b.goos != runtime.GOOS || b.goarch != runtime.GOARCH || b.commit != app.Commit() {
		t.Fatalf("%+v", b)
	}
}

func TestAboutColourDepth(t *testing.T) {
	for p, want := range map[termenv.Profile]string{
		termenv.TrueColor: "truecolor", termenv.ANSI256: "256", termenv.ANSI: "16", termenv.Ascii: "ascii",
	} {
		if got := depth(p); got != want {
			t.Errorf("%v: %q, want %q", p, got, want)
		}
	}
}

func TestAboutTermPattern(t *testing.T) {
	for _, ok := range []string{"xterm-256color", "screen", "tmux-256color", "linux", "vt100", "xterm-ghostty", "a.b_c+d"} {
		if !termPattern.MatchString(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "-x", "x y", "x\n", "x\x1b[2J", "é", "a/b", "xterm;rm", "x" + string(make([]byte, 32))} {
		if termPattern.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
