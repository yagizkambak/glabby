package joblog

import (
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/safecheck"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// FuzzViewDrawsCleanText draws a log with sections in any shape: whatever part
// of a line a frame shows (the rows, the section strip, the fold headers), it
// holds nothing a terminal must not get.
func FuzzViewDrawsCleanText(f *testing.F) {
	for _, name := range []string{"", "x", "step_script", "\u009b2J", "a\u202eb"} {
		for _, text := range []string{"plain", "a\u009d52;c;mtiz\u009cb", "a\x1b]52;c;QQ==\x07b", "\x1b[31mred\x1b[0m", "a\bb\ac\x0ed", "a\u202eb\u2028c\u200bd", "\xff\x9b2J", "a\x1b[38:5:1mb", "a\x1b[31"} {
			f.Add([]byte("\x1b[0Ksection_start:1:"+name+"\r\x1b[0K"+text+"\nbody "+text+"\n\x1b[0Ksection_end:9:"+name+"\r\x1b[0K\n"+text), "kk")
			f.Add([]byte("section_start:1:"+name+"\r"+text+"\n"+text), " gG")
		}
	}
	f.Fuzz(func(t *testing.T, log []byte, keys string) {
		st := fixedState
		st.Status = []model.Status{model.StatusRunning, model.StatusFailed, model.StatusSuccess}[len(log)%3]
		v := feed(newView(), st, string(log))
		checkFrame(t, v)
		for _, k := range keys[:min(len(keys), 6)] {
			if k < ' ' || k > '~' || strings.ContainsRune("rcdyp", k) { // the write, copy and download keys
				continue
			}
			v = press(v, string(k))
			checkFrame(t, v)
		}
	})
}

func checkFrame(t *testing.T, v *View) {
	t.Helper()
	frame := v.View(104, 12)
	if bad := safecheck.Text(strings.ReplaceAll(frameSGR.ReplaceAllString(frame, ""), "\n", "")); bad != "" {
		t.Fatalf("%s drawn in %q", bad, uitest.Strip(frame))
	}
}
