package trace

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gitlab.com/yagizkambak/glabby/internal/safecheck"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const (
	fuzzWidth   = 80
	fuzzMaxTime = 2 * time.Second
	// The bounds of doc.go, written out so that loosening one fails a seed.
	// Repairing invalid UTF-8 can triple a line.
	lineMax  = 64 << 10
	depthMax = 256
	// A drawn row is at most the capped input with every byte a tab (4 cells).
	fuzzRowMax = 4 * (4*fuzzWidth + 256)
)

var sgrRe = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// hostileTraces are logs aimed at the parser: runner prefixes with and without
// continuation, section markers, escape sequences in every form, bidi
// controls, \r overwrites, NUL, DEL, invalid UTF-8, unterminated sequences.
func hostileTraces() []string {
	const ts = "2026-11-27T19:04:26.094865Z 00O "
	return []string{
		"", "\n", "\r", "\x1b[0K", "\x1b[0Ksection_end:1:x\r", "\r\n\r\n", "\x00", "\x7f", "a\x00b\x7fc\n",
		"\x1b]52;c;aGk=\x07x\n", "\x1b]0;title\x1b\\x\n", "\x1b]8;;http://e\x07link\x1b]8;;\x07\n",
		"\x1b[2J\x1b[H\x1b[31mred\x1b[0m\n", "\x1b[", "\x1b]52;c;", "\x1bP1$r", "\x1b",
		"\u009b2Jx\n", "\u009d52;c;x\u009cy\n", "\xc2\x9b31mx\n", "\x9b2J\x9d0;t\x07\n",
		"\u202eevil\u202c \u2066x\u2069 \u200bz\u200d\ufe0f\n",
		"progress 10%\rprogress 50%\rprogress 100%\n", "a\r\n", "x\r\x1b[0Ky\n",
		"e\u0301\u0301\u0301\u0301\u0301\u0301\u0301\u0301" + strings.Repeat("\u0301", 200) + "\n",
		"\U0001f468\u200d\U0001f469\u200d\U0001f467" + strings.Repeat("\u200d\U0001f468", 50) + "\n",
		"\xff\xfe\xc3\x28\xe2\x82\n", "\xed\xa0\x80\xf4\x90\x80\x80\n",
		strings.Repeat("x", 1<<18) + "\n", strings.Repeat("\n", 5000),
		"\x1b[0Ksection_start:1700000000:a\r\x1b[0Kbody\n\x1b[0Ksection_end:1700000009:a\r\x1b[0K\n",
		"\x1b[0Ksection_start:1:a[collapsed=true]\r\x1b[0Ksection_start:2:b\r\x1b[0Ksection_end:3:a\r\x1b[0K\n",
		"section_start:9:a\r\nsection_end:3:a\r\n", "section_start:1:a\r\nsection_end:10000000000:a\r\nsection_start:-9223372036854775808:b\r\nsection_end:9223372036854775807:b\r\n",
		"section_start:9999999999999999999999:x\r\nsection_end:-1:\r\nsection_start::\rsection_end:\n",
		"\x1b[0Ksection_start:1:\x1b]0;pwned\x07\x1b[6n\r\x1b[0Kx\n",
		strings.Repeat("\x1b[0Ksection_start:1:s\r\x1b[0K", 400) + "x\n",
		strings.Repeat("\x1b[0Ksection_end:1:zz\r\x1b[0K", 400) + "\n",
		ts + "\x1b[0Khello\x1b[0;m\n" + ts + "\n", ts[:20], ts[:len(ts)-1] + "\n",
		"2026-11-27T19:04:26.094865Z 00O+ more\n2026-11-27T19:04:26.094865Z 00E+ other\n",
		ts + "a\n2026-11-27T19:04:26.094866Z 00O+b\n2026-11-27T19:04:26.094867Z 00O+c\n",
		"2026-11-27T19:04:26.094865Z 00O\n2026-11-27T19:04:26.094865Z 00O \n9999-99-99T99:99:99Z 00O x\n",
		ts + "\x1b[0Ksection_start:1:a\r\x1b[0Kx\n" + ts + "\x1b[0Ksection_end:2:a\r\x1b[0K\n",
		strings.Repeat(ts+"line\n", 50),
	}
}

func fuzzSeeds(f *testing.F) {
	for _, name := range []string{"sections.log", "timestamped.log"} {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b, uint64(0))
		f.Add(b[:len(b)/2], uint64(7))
	}
	for i, s := range hostileTraces() {
		f.Add([]byte(s), uint64(i)*2654435761)
	}
}

// chunks cuts data at pseudo-random places derived from seed; seed 0 means one
// piece. Sizes run from 1 to 64 so splits fall inside prefixes and markers.
func chunks(data []byte, seed uint64) [][]byte {
	if seed == 0 {
		return [][]byte{data}
	}
	var out [][]byte
	for len(data) > 0 {
		seed = seed*6364136223846793005 + 1442695040888963407
		n := min(1+int(seed>>58), len(data))
		out = append(out, data[:n])
		data = data[n:]
	}
	return out
}

func fuzzParse(data []byte, seed uint64) []Line {
	var d Doc
	for i, c := range chunks(data, seed) {
		d.Append(c)
		if i%7 == 3 {
			_ = d.Lines() // reading in the middle must not change the result
		}
	}
	d.Close()
	return append([]Line(nil), d.Lines()...)
}

// FuzzDocChunks: the parser never panics, gives the same lines for one piece
// and for any split, and every line it hands to the screen is safe once drawn.
func FuzzDocChunks(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		start := time.Now()
		whole := fuzzParse(data, 0)
		split := fuzzParse(data, seed)
		if el := time.Since(start); el > fuzzMaxTime {
			t.Fatalf("%d bytes took %v", len(data), el)
		}
		if !reflect.DeepEqual(whole, split) {
			t.Fatalf("split %d differs:\n whole %+v\n split %+v", seed, whole, split)
		}
		checkLines(t, whole, len(data))
		checkKept(t, data, whole)
		if len(data) > 128 {
			checkOpen(t, data, len(chunks(data, seed)[0]))
			return
		}
		for cut := range len(data) + 1 { // short enough for every cut
			checkOpen(t, data, cut)
		}
	})
}

// plainLog is a log that holds nothing the parser interprets.
func plainLog(data []byte) bool {
	s := string(data)
	return safecheck.Plain(strings.ReplaceAll(s, "\n", " ")) && !strings.Contains(s, "section_") && !prefixLike.MatchString(s) && len(s) < lineMax
}

var prefixLike = regexp.MustCompile(`(?m)^[0-9]{4}-`)

// checkKept: every line of a plain log is there, in order and unchanged.
func checkKept(t *testing.T, data []byte, lines []Line) {
	t.Helper()
	if !plainLog(data) || len(data) == 0 {
		return
	}
	got := make([]string, len(lines))
	for i, l := range lines {
		got[i] = l.Text
	}
	if want := strings.TrimSuffix(string(data), "\n"); strings.Join(got, "\n") != want {
		t.Fatalf("%q became %q", data, got)
	}
}

// checkOpen: reading the lines while one is still open changes nothing later.
func checkOpen(t *testing.T, data []byte, cut int) {
	t.Helper()
	var d, want Doc
	d.Append(data[:cut])
	_ = d.Lines()
	d.Append(data[cut:])
	want.Append(data)
	if got := d.Lines(); len(got)+len(want.Lines()) > 0 && !reflect.DeepEqual(got, want.Lines()) {
		t.Fatalf("read at %d, then:\n got  %+v\n want %+v", cut, got, want.Lines())
	}
}

func checkLines(t *testing.T, lines []Line, in int) {
	t.Helper()
	// A byte yields at most one line, plus a header per section marker (15+
	// bytes); invalid UTF-8 grows threefold when repaired.
	if len(lines) > in+1 {
		t.Fatalf("%d lines from %d bytes", len(lines), in)
	}
	total := 0
	for _, l := range lines {
		total += len(l.Text)
		checkLine(t, l)
	}
	if total > 3*in+16 {
		t.Fatalf("%d text bytes from %d input bytes", total, in)
	}
}

func checkLine(t *testing.T, l Line) {
	t.Helper()
	if !utf8.ValidString(l.Text) || !utf8.ValidString(l.Section) {
		t.Fatalf("invalid UTF-8 in %+v", l)
	}
	if strings.Contains(l.Text, "\r") {
		t.Fatalf("carriage return left in %q", l.Text)
	}
	if len(l.Text) > 3*lineMax {
		t.Fatalf("line of %d bytes", len(l.Text))
	}
	if l.Depth < 0 || l.Depth > depthMax {
		t.Fatalf("depth %d", l.Depth)
	}
	if safecheck.Text(l.Section) != "" || textsafe.Text(l.Section) != l.Section {
		t.Fatalf("section name %q is not clean text", l.Section)
	}
	if l.Duration < 0 || (!l.Header && l.Duration != 0) {
		t.Fatalf("duration %v on %+v", l.Duration, l)
	}
	row := textsafe.Row(l.Text, fuzzWidth)
	if len(row) > fuzzRowMax {
		t.Fatalf("row of %d bytes", len(row))
	}
	if bad := safecheck.Text(sgrRe.ReplaceAllString(row, "")); bad != "" {
		t.Fatalf("drawn row %q of %q holds %s", row, l.Text, bad)
	}
}

// FuzzDocLimits: with small caps the Doc stops at them and keeps the open line.
func FuzzDocLimits(f *testing.F) {
	fuzzSeeds(f)
	// Invalid bytes triple in size when repaired.
	f.Add(bytes.Repeat([]byte(strings.Repeat("\xffa", 10)+"\n"), 12), uint64(2255)) // 200 bytes, 9 lines
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		var d Doc
		maxBytes := int64(1 + seed%257)
		d.SetMaxBytes(maxBytes)
		maxLines := 1 + int(seed>>8)%9
		d.SetMaxLines(maxLines)
		for _, c := range chunks(data, seed) {
			d.Append(c)
		}
		d.Close()
		if d.Bytes() > maxBytes {
			t.Fatalf("%d bytes taken, cap %d", d.Bytes(), maxBytes)
		}
		if int64(len(data)) > maxBytes && !d.Truncated() {
			t.Fatalf("%d bytes over a cap of %d without a truncation mark", len(data), maxBytes)
		}
		if plainLog(data) && len(data) > 0 {
			checkCapped(t, strings.ToValidUTF8(string(data[:min(int64(len(data)), maxBytes)]), "\ufffd"), d.Lines())
		}
		// A commit may add one header per start marker on top of the cap.
		if n, room := len(d.Lines()), maxLines+bytes.Count(data, []byte("section_start:"))+1; n > room {
			t.Fatalf("%d lines under a cap of %d (room %d)", n, maxLines, room)
		}
		checkLines(t, d.Lines(), int(maxBytes))
		checkText(t, d.Lines(), maxBytes)
	})
}

// checkCapped: what is left of a plain log is its beginning, and not nothing.
func checkCapped(t *testing.T, taken string, lines []Line) {
	t.Helper()
	for i, want := range strings.Split(taken, "\n")[:min(len(lines), strings.Count(taken, "\n")+1)] {
		if lines[i].Text != want {
			t.Fatalf("line %d is %q, want %q", i, lines[i].Text, want)
		}
	}
	if len(lines) == 0 {
		t.Fatalf("no line from %q", taken)
	}
}

// checkText: the line that passes the cap is kept; nothing follows it.
func checkText(t *testing.T, lines []Line, maxBytes int64) {
	t.Helper()
	text, last := int64(0), int64(0)
	for _, l := range lines {
		if l.Text != "" {
			last = int64(len(l.Text))
			text += last
		}
	}
	if text-last >= maxBytes {
		t.Fatalf("%d bytes of text under a cap of %d", text, maxBytes)
	}
}

// Time stays near-linear: sixteen times the input costs far less than the 256
// times of a quadratic parser, with room for a loaded machine.
func TestDocTimeNearLinear(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	for i, unit := range hostileTraces() {
		if len(unit) == 0 || len(unit) > 400 {
			continue
		}
		small := bytes.Repeat([]byte(unit), 1+(1<<12)/len(unit))
		a, b := bestOf(small), bestOf(bytes.Repeat(small, 16))
		if b > 64*a+100*time.Millisecond {
			t.Errorf("seed %d: n took %v, 16n took %v", i, a, b)
		}
	}
}

// The duration of a section is exact, or not shown when it cannot be.
func TestDocSectionDurationBounds(t *testing.T) {
	const most = int64(math.MaxInt64 / time.Second)
	for _, tc := range []struct {
		start, end int64
		want       time.Duration
	}{
		{100, 107, 7 * time.Second},
		{107, 100, 0},
		{5, 5, 0},
		{0, most, time.Duration(most) * time.Second},
		{0, most + 1, 0},
		{1, 10_000_000_000, 0},
		{0, 20_000_000_000, 0},
		{math.MinInt64, math.MaxInt64, 0},
		{math.MaxInt64, math.MinInt64, 0},
		{math.MaxInt64, math.MinInt64 + 5808, 0},
		{math.MinInt64, 0, 0},
		{-3, 4, 7 * time.Second},
	} {
		var d Doc
		d.Append(fmt.Appendf(nil, "section_start:%d:a\r\nx\nsection_end:%d:a\r\n", tc.start, tc.end))
		d.Close()
		if got := d.Lines()[0].Duration; got != tc.want {
			t.Errorf("%d to %d: %v, want %v", tc.start, tc.end, got, tc.want)
		}
	}
}

func bestOf(data []byte) time.Duration {
	d := time.Hour
	for range 3 {
		start := time.Now()
		_ = fuzzParse(data, 0)
		d = min(d, time.Since(start))
	}
	return d
}

// A log that ends inside what could be a timestamp keeps its last line.
func TestDocEndsInsideAPrefix(t *testing.T) {
	const ts = "2026-11-27T19:04:26.094865Z 00O "
	for _, last := range []string{"0", "2026", ts[:len(ts)-1], ts[:26]} {
		for _, before := range []string{"", "a\n", ts + "a\n"} {
			var d Doc
			d.Append([]byte(before + last))
			d.Close()
			d.Close()
			if n := len(d.Lines()); n == 0 || d.Lines()[n-1].Text != last || n != 1+strings.Count(before, "\n") {
				t.Errorf("%q: %+v", before+last, d.Lines())
			}
		}
	}
}

// A log that goes on after Close loses nothing.
func TestDocAppendAfterClose(t *testing.T) {
	const ts = "2026-11-27T19:04:26.094865Z 00O "
	for _, first := range []string{"x\n2026-11-27T19:0", "x\nabc", "x\n", ts + "x\n" + ts + "ab"} {
		var d Doc
		d.Append([]byte(first))
		d.Close()
		d.Append([]byte("4:26 hello\nnext\n"))
		d.Close()
		var all []string
		for _, l := range d.Lines() {
			all = append(all, l.Text)
		}
		if got := strings.Join(all, "|"); !strings.HasSuffix(got, "4:26 hello|next") {
			t.Errorf("%q: %q", first, got)
		}
	}
}
