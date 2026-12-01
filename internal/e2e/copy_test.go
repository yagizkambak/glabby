//go:build linux

package e2e

import (
	"encoding/base64"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode"
)

var osc52 = regexp.MustCompile(`\x1b\]52;c;([A-Za-z0-9+/=]*)\x07`)

// TestJobLogCopyHoldsNoControls selects the whole of a hostile job log and
// copies it. The clipboard text the app sends to the terminal keeps the text
// and carries no escape sequence, control or bidi character.
func TestJobLogCopyHoldsNoControls(t *testing.T) {
	t.Parallel()
	tag := "copy"
	gl := newFake(t, true, hostileFixtures(tag))
	w := newWorld(t, gl)
	s := w.start()
	s.mustSee("pipelines", 8*time.Second)
	s.driveTagged([]string{"?#1428", "\r", "?@gql:graph", "\r"}, tag)
	s.mustSee("red line "+canary(routeTag(tag, "trace")), 8*time.Second)
	cleanScreen(t, s, false)
	mark := s.rawLen()
	s.send("v", "G", "y")
	s.mustSee("copied", 4*time.Second)
	m := osc52.FindSubmatch(s.rawFrom(mark))
	if m == nil {
		t.Fatalf("no clipboard sequence after the copy: %q", tail(string(s.rawFrom(mark)), 300))
	}
	b, err := base64.StdEncoding.DecodeString(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, canary(routeTag(tag, "trace"))) {
		t.Fatalf("the copied text lost the log: %q", clip(text))
	}
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || strings.ContainsRune(bidi, r) || r == '\u200b' {
			t.Fatalf("U+%04X in the copied text %q", r, clip(text))
		}
	}
	if strings.Contains(text, "ZXZpbA") {
		t.Fatalf("a sequence survived in the copy: %q", clip(text))
	}
	s.quit()
}
