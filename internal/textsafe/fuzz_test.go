package textsafe

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gitlab.com/yagizkambak/glabby/internal/safecheck"
)

const fuzzMaxTime = 2 * time.Second

var fuzzSGR = regexp.MustCompile("\x1b\\[[0-9;:]*m")

func fuzzSeeds(f *testing.F, widths ...uint16) {
	seeds := []string{
		"", "plain", "tab\there", "line\nbreak\r\n", "nul\x00del\x7f", "\x1b]52;c;aGk=\x07x", "\x1b]0;t\x1b\\x", "\x1b]8;;http://e\x07l\x1b]8;;\x07",
		"\x1b[31mred\x1b[0m", "\x1b[2J\x1b[H", "\x1b[", "\x1b]52;c;", "\x1bP1$r", "\x1b", "\x1b[1;2;3:4m", "\x1b[?25l", "\x1b[1 q", "\x1b[99999999999999m",
		"\u009b2Jx", "\u009d52;c;x\u009cy", "\xc2\x9b31mx", "\x9b2J\x9d0;t\x07", "\x90q\x9c", "\u0085\u0080\u009f",
		"\u202eevil\u202c \u2066x\u2069 \u200bz\u200d\ufe0f \u061c\u200e\u200f", "\u2028\u2029\ufeff\u00ad\u3164\uffa0\u2800\u3000\u00a0",
		"e" + strings.Repeat("\u0301", 300), "\U0001f468\u200d\U0001f469\u200d\U0001f467", "\U000e0041\U000e0061\U000e007f\U000e0100",
		"\xff\xfe\xc3\x28\xe2\x82", "\xed\xa0\x80\xf4\x90\x80\x80", "\xe2\x80", "ma\u200bin", "main\u3000", "\"quoted\"", `\u202e`,
		strings.Repeat("x", 1<<13), strings.Repeat("\t", 1000), strings.Repeat("\x1b[", 1000), strings.Repeat("\x1b]", 1000),
		"\u65e5\u672c\u8a9e \u00fc\u00e9 \u0634", "\r\x1b[0K", "a\x1b\\b", "\x1b(B\x1b)0\x1b=", "\x1b[0m\x1b[m\x1b[;m",
		"\x1b[?1m\x1b[>4m\x1b[1;2 m\x1b[1;m", "x\u2065\ufff0\ufff8\u17b4\u17b5\u180b\u180e\u180f\u034f\u115f\U000e01f0\U000e0fff\U0001bca0y", "\u0600\u06dd\u070f\U000110bd\U0001d173\U000e0001", "a\x1b[1m\x1b",
	}
	for _, s := range seeds {
		if len(widths) == 0 {
			f.Add(s)
		}
		for _, w := range widths {
			f.Add(s, w)
		}
	}
}

func within(t *testing.T, name string, in string, fn func()) {
	t.Helper()
	start := time.Now()
	fn()
	if el := time.Since(start); el > fuzzMaxTime {
		t.Fatalf("%s of %d bytes took %v", name, len(in), el)
	}
}

// FuzzText: Text, Typed and Clip leave only printable valid UTF-8, never grow
// the input, and a second pass changes nothing.
func FuzzText(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, s string) {
		var got, typed, clip string
		within(t, "Text", s, func() { got, typed, clip = Text(s), Typed([]rune(s)), Clip(s) })
		if b := safecheck.Text(got); b != "" {
			t.Fatalf("Text(%q) = %q holds %s", s, got, b)
		}
		if len(got) > len(s) {
			t.Fatalf("Text grew %d bytes to %d", len(s), len(got))
		}
		if again := Text(got); again != got {
			t.Fatalf("Text not stable: %q then %q", got, again)
		}
		if want := Text(strings.ToValidUTF8(s, "")); typed != want && utf8.ValidString(s) {
			t.Fatalf("Typed %q, Text %q", typed, want)
		}
		if want := without(s, safecheck.HiddenInText, -1); safecheck.Plain(s) && (got != want || clip != want) {
			t.Fatalf("Text(%q) = %q, Clip %q, want %q", s, got, clip, want)
		}
		checkClip(t, s, clip)
	})
}

func checkClip(t *testing.T, s, clip string) {
	t.Helper()
	if b := safecheck.Text(strings.ReplaceAll(clip, "\t", "")); b != "" {
		t.Fatalf("Clip(%q) = %q holds %s", s, clip, b)
	}
	if len(clip) > len(s) || Clip(clip) != clip {
		t.Fatalf("Clip(%q) = %q: grew or unstable", s, clip)
	}
	if strings.Count(clip, "\t") != strings.Count(s, "\t") {
		t.Fatalf("Clip(%q) = %q changed the tabs", s, clip)
	}
}

// FuzzIdent: Ident leaves nothing hidden, and each removed piece leaves a
// visible U+FFFD, so it never shrinks to something that reads as another word.
func FuzzIdent(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, s string) {
		var got string
		within(t, "Ident", s, func() { got = Ident(s) })
		if b := safecheck.Ident(got); b != "" {
			t.Fatalf("Ident(%q) = %q holds %s", s, got, b)
		}
		// 3 bytes per replacement for one input byte at worst.
		if len(got) > 3*len(s) {
			t.Fatalf("Ident grew %d bytes to %d", len(s), len(got))
		}
		if again := Ident(got); again != got {
			t.Fatalf("Ident not stable: %q then %q", got, again)
		}
		if want := without(s, safecheck.HiddenInIdent, utf8.RuneError); safecheck.Plain(s) && got != want {
			t.Fatalf("Ident(%q) = %q, want %q", s, got, want)
		}
	})
}

// without is s with each hidden character replaced by to (-1: dropped).
func without(s string, hidden func(rune) bool, to rune) string {
	return strings.Map(func(r rune) rune {
		if hidden(r) {
			return to
		}
		return r
	}, s)
}

func plainASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e })
}

// FuzzValue: a value sent back unchanged is shown as is only when clean, and
// otherwise quoted so that nothing hidden, control or non-ASCII blank survives
// and the quoted form reads back as the original.
func FuzzValue(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, s string) {
		var got string
		within(t, "Value", s, func() { got = Value(s) })
		if b := safecheck.Ident(got); b != "" {
			t.Fatalf("Value(%q) = %q holds %s", s, got, b)
		}
		if len(got) > 4*len(s)+2 {
			t.Fatalf("Value grew %d bytes to %d", len(s), len(got))
		}
		if got == s {
			if Text(s) != s || safecheck.Ident(s) != "" {
				t.Fatalf("Value passed %q unchanged", s)
			}
			return
		}
		back, err := strconv.Unquote(got)
		if err != nil || back != s {
			t.Fatalf("Value(%q) = %q does not read back (%q, %v)", s, got, back, err)
		}
	})
}

// FuzzRow: a drawn row keeps only SGR colours, is bounded by the width, and
// stays valid UTF-8.
func FuzzRow(f *testing.F) {
	fuzzSeeds(f, 0, 1, 3, 80, 500)
	f.Fuzz(func(t *testing.T, s string, w uint16) {
		width := int(w % 600)
		var got string
		within(t, "Row", s, func() { got = Row(s, width) })
		if width == 0 {
			if got != "" {
				t.Fatalf("Row width 0 = %q", got)
			}
			return
		}
		if b := safecheck.Text(fuzzSGR.ReplaceAllString(got, "")); b != "" {
			t.Fatalf("Row(%q, %d) = %q holds %s", s, width, got, b)
		}
		// Written out: 4 bytes per cell plus 256, and a tab becomes four cells.
		kept := 4*width + 256
		if limit := 4 * kept; len(got) > limit {
			t.Fatalf("Row of width %d returned %d bytes, bound %d", width, len(got), limit)
		}
		// Whatever Row keeps, drawing it again cannot add anything.
		if again := Row(got, width); len(got) <= kept && again != got {
			t.Fatalf("Row not stable: %q then %q", got, again)
		}
		if plainASCII(s) && len(s) <= kept && got != s {
			t.Fatalf("Row changed the printable ASCII %q to %q", s, got)
		}
	})
}

// Time stays near-linear: sixteen times the input costs far less than the 256
// times of a quadratic scan, with room for a loaded machine.
func TestScanNearLinear(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	for _, unit := range []string{"\x1b[", "\x1b]52;", "\u009d", "\xe2\x80", "\u0301", "\x1b]x\x1b", "\t", "\x1b[1;"} {
		a, b := timeText(strings.Repeat(unit, 1<<12)), timeText(strings.Repeat(unit, 1<<16))
		if b > 64*a+100*time.Millisecond {
			t.Errorf("%q: n took %v, 16n took %v", unit, a, b)
		}
	}
}

func timeText(s string) time.Duration {
	d := time.Hour
	for range 3 {
		start := time.Now()
		_, _, _, _ = Text(s), Ident(s), Value(s), Clip(s)
		d = min(d, time.Since(start))
	}
	return d
}
