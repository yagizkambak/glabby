package cmdline

import (
	"errors"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/install"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestLineNoteHasPriority(t *testing.T) {
	if got := uitest.Strip(Line("npm i x", "from npm", 40)); got != "$ npm i x  from npm" {
		t.Errorf("fits = %q", got)
	}
	// the text is cut, the note stays whole
	if got := uitest.Strip(Line("npm install something-long", "from npm", 20)); got != "$ npm ins…  from npm" {
		t.Errorf("text must be cut for the note, got %q", got)
	}
	// not even "…" and the note: the note is cut last
	if got := uitest.Strip(Line("npm i x", "from npm", 10)); got != "$ …  from…" || len([]rune(got)) != 10 {
		t.Errorf("note cut = %q", got)
	}
	if got := uitest.Strip(Line("npm i x", "", 5)); got != "$ np…" {
		t.Errorf("no note = %q", got)
	}
}

func TestFormDrawsSnippetsBehindTheirFile(t *testing.T) {
	f := install.Form{Label: "gradle", Target: "build.gradle", Text: `implementation( "g:a:1.0" )`, Note: "needs this registry in your tool's configuration"}
	got := uitest.Strip(Form(f, 118))
	if got != `build.gradle  implementation( "g:a:1.0" )  needs this registry in your tool's configuration` {
		t.Errorf("snippet = %q", got)
	}
	if strings.Contains(got, "$") {
		t.Errorf("a snippet is not a shell command: %q", got)
	}
	got = uitest.Strip(Form(f, 80))
	if !strings.HasSuffix(got, "needs this registry in your tool's configuration") || !strings.Contains(got, "…") || len([]rune(got)) > 80 {
		t.Errorf("80 cols = %q", got)
	}
	tf := install.Form{Target: "main.tf", Text: "source = \"a\"\nversion = \"1\""}
	if got := uitest.Strip(Form(tf, 60)); got != `main.tf  source = "a"  version = "1"` {
		t.Errorf("terraform = %q", got)
	}
}

func TestLineEllipsizesAndJoinsLines(t *testing.T) {
	long := "docker pull registry.gitlab.com/shop/shop-api/shop-api@sha256:a1db7d252af1ecd2c369e228d5503be75212"
	got := uitest.Strip(Line(long, "", 60))
	if !strings.HasSuffix(got, "…") || len([]rune(got)) != 60 {
		t.Errorf("want 60 cells ending in an ellipsis, got %d %q", len([]rune(got)), got)
	}
	if got := uitest.Strip(Line("a\nb", "", 20)); got != "$ a  b" {
		t.Errorf("two lines = %q", got)
	}
	if got := Line("x", "", -3); got != "" {
		t.Errorf("negative room = %q", got)
	}
}

func TestLineSanitises(t *testing.T) {
	if got := Line("a\x1b]0;evil\x07b", "n\x1b[2Jote", 80); strings.Contains(got, "evil") && strings.Contains(got, "\x1b]0") {
		t.Errorf("escape survived: %q", got)
	}
}

func TestProblem(t *testing.T) {
	if got := Problem(nil, "x", 10); got != "" {
		t.Errorf("nil err = %q", got)
	}
	if got := uitest.Strip(Problem(install.ErrUnsafe, "ignored", 40)); !strings.HasPrefix(got, "⚠ ") || !strings.Contains(got, "unsafe") {
		t.Errorf("unsafe = %q", got)
	}
	got := uitest.Strip(Problem(errors.New("e"), "something went wrong here", 10))
	if len([]rune(got)) != 10 || !strings.HasSuffix(got, "…") {
		t.Errorf("other = %q", got)
	}
}
