package joblog

import (
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// TestHostileSectionHeadersAreClean draws logs whose section headers, with and
// without a name, end in control sequences. No frame may hold a control, a
// format character or a line separator once its own colours are taken out.
func TestHostileSectionHeadersAreClean(t *testing.T) {
	hostile := []string{
		"a\u009d52;c;mtiz\u009cb", "a\u009b2Jb", "a\x1b]52;c;QQ==\x07b", "a\bb\ac\x0ed\x0be", "a\u202eb\u2066c\u200bd", "a\u2028b\u2029c",
		"a\u0085b", "\xffa\x9bb\xc2", "\x1b[2Ja", "a\x1b[38:5:1mb", "a\x1b[31", "\x00a\x7f",
	}
	for _, h := range hostile {
		for _, name := range []string{"", h, "step_script", "cleanup_file_variables", " ", "[collapsed=true]"} {
			log := strings.Repeat("\x1b[0Ksection_start:1:"+name+"\r\x1b[0K"+h+"\nbody "+h+"\n\x1b[0Ksection_end:9:"+name+"\r\x1b[0K\n", 4)
			for _, st := range []model.Status{model.StatusRunning, model.StatusFailed, model.StatusSuccess} {
				s := fixedState
				s.Status = st
				v := feed(newView(), s, log)
				for range 8 {
					checkDrawn(t, v.View(104, 12))
					v = press(v, "k")
				}
			}
		}
	}
}

// frameSGR is the only sequence a frame may hold: its own colours.
var frameSGR = regexp.MustCompile("\x1b\\[[0-9;:]*m")

func checkDrawn(t *testing.T, frame string) {
	t.Helper()
	text := strings.ReplaceAll(frameSGR.ReplaceAllString(frame, ""), "\n", "")
	if !utf8.ValidString(frame) {
		t.Fatalf("invalid UTF-8 in %q", frame)
	}
	for _, r := range text {
		if unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp) || (unicode.Is(unicode.Cf, r) && r != 0x200d) {
			t.Fatalf("U+%04X drawn in %q", r, text)
		}
	}
}
