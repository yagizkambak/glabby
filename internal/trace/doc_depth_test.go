package trace

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func startLine(i int) string {
	return fmt.Sprintf("\x1b[0Ksection_start:%d:s%d\r\x1b[0Kbody %d\n", 1000+i, i, i)
}

func endLine(name string) string {
	return "\x1b[0Ksection_end:2000:" + name + "\r\x1b[0K\n"
}

func parse(s string) *Doc {
	d := &Doc{}
	d.Append([]byte(s))
	d.Close()
	return d
}

func TestDocDeepSectionsLinear(t *testing.T) {
	const n = 40000
	var b strings.Builder
	for i := range n {
		b.WriteString(startLine(i))
	}
	d := parse(b.String())
	if got := len(d.stack); got != MaxSectionDepth {
		t.Fatalf("stack depth = %d, want %d", got, MaxSectionDepth)
	}
	for i, l := range d.Lines() {
		if want := i < MaxSectionDepth; l.Header != want {
			t.Fatalf("line %d Header = %v, want %v", i, l.Header, want)
		}
		if l.Depth > MaxSectionDepth {
			t.Fatalf("line %d depth %d beyond cap", i, l.Depth)
		}
	}
	// Closing everything walks the stack once per end: bounded by the cap.
	var e strings.Builder
	for i := n - 1; i >= 0; i-- {
		e.WriteString(endLine(fmt.Sprintf("s%d", i)))
	}
	d.Append([]byte(e.String()))
	d.Close()
	if d.scans > int64(n)*MaxSectionDepth {
		t.Fatalf("scans = %d, want <= %d", d.scans, int64(n)*MaxSectionDepth)
	}
	if len(d.stack) != 0 {
		t.Fatalf("stack = %d after closing all", len(d.stack))
	}
}

func TestDocUnknownEndsLinear(t *testing.T) {
	const n = 40000
	var b strings.Builder
	for i := range n {
		b.WriteString(startLine(i))
	}
	for i := range n {
		b.WriteString(endLine(fmt.Sprintf("nope%d", i)))
	}
	d := parse(b.String())
	if d.scans > int64(n)*MaxSectionDepth {
		t.Fatalf("scans = %d, want <= %d", d.scans, int64(n)*MaxSectionDepth)
	}
	if len(d.stack) != MaxSectionDepth {
		t.Fatalf("stack = %d, unknown ends must be ignored", len(d.stack))
	}
}

func TestDocDepthCapKeepsText(t *testing.T) {
	var b strings.Builder
	for i := range MaxSectionDepth {
		b.WriteString(startLine(i))
	}
	b.WriteString(startLine(MaxSectionDepth)) // over the cap
	b.WriteString(endLine("s" + fmt.Sprint(MaxSectionDepth)))
	b.WriteString("after\n")
	d := parse(b.String())
	lines := d.Lines()
	over := lines[MaxSectionDepth]
	if over.Header || over.Text != fmt.Sprintf("body %d", MaxSectionDepth) || over.Section != fmt.Sprintf("s%d", MaxSectionDepth-1) || over.Depth != MaxSectionDepth {
		t.Fatalf("over-cap start = %+v, want plain text inside the deepest section", over)
	}
	if strings.Contains(over.Text, "section_") {
		t.Fatalf("marker left in text: %q", over.Text)
	}
	if last := lines[len(lines)-1]; last.Text != "after" || last.Depth != MaxSectionDepth {
		t.Fatalf("unknown end closed something: %+v", last)
	}
}

func TestDocDepthCapPendingLine(t *testing.T) {
	var b strings.Builder
	for i := range MaxSectionDepth {
		b.WriteString(startLine(i))
	}
	b.WriteString("\x1b[0Ksection_start:5:over\r\x1b[0Ktext") // open, uncommitted
	d := &Doc{}
	d.Append([]byte(b.String()))
	l := d.Lines()
	if got := l[len(l)-1]; got.Header || got.Text != "text" {
		t.Fatalf("pending over-cap line = %+v", got)
	}
}

// Several markers on one line: only the last opened header carries the text,
// and an end after it leaves the line shown as that header.
func TestDocMarkersOnOneLine(t *testing.T) {
	const start, end = "\x1b[0Ksection_start:1:", "\x1b[0Ksection_end:2:"
	cases := []struct {
		name, line string
		want       []Line
	}{
		{"two starts", start + "a\r" + start + "b\r\x1b[0Ktext", []Line{
			{Section: "a", Header: true}, {Text: "text", Section: "b", Depth: 1, Header: true},
		}},
		{"start then end", start + "a\r\x1b[0Ktext" + end + "a\r\x1b[0K", []Line{
			{Text: "text", Section: "a", Header: true, Duration: time.Second},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var d Doc
			d.Append([]byte(tc.line))
			open := d.Lines()
			if last := open[len(open)-1]; last.Text != "text" {
				t.Fatalf("open line = %+v", last)
			}
			d.Append([]byte("\n"))
			if got := d.Lines(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("lines = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// While a line is open, a header with no text yet is shown, and one that the
// same line already closed is not.
func TestDocOpenHeaderWithoutText(t *testing.T) {
	const start, end = "\x1b[0Ksection_start:1:a\r\x1b[0K", "\x1b[0Ksection_end:2:a\r\x1b[0K"
	for _, tc := range []struct {
		name, line string
		want       int
	}{{"open", start, 1}, {"closed", start + end, 0}} {
		var d Doc
		d.Append([]byte(tc.line))
		if got := len(d.Lines()); got != tc.want {
			t.Errorf("%s: open lines = %d, want %d", tc.name, got, tc.want)
		}
	}
}
