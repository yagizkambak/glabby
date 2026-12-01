package textsafe

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

func TestRow(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		width int
		want  string
	}{
		{name: "plain text", in: "hello world", width: 80, want: "hello world"},
		{name: "bidi override dropped", in: "ok \u202edeliaf\u202c", width: 80, want: "ok deliaf"},
		{name: "bidi embeddings and isolates dropped", in: "\u202aa\u202bb\u202dc\u2066d\u2067e\u2068f\u2069", width: 80, want: "abcdef"},
		{name: "direction marks dropped", in: "a\u200eb\u200fc\u061cd", width: 80, want: "abcd"},
		{name: "zero width space and bom dropped", in: "\ufeffa\u200bb\u200cc", width: 80, want: "abc"},
		{name: "bidi inside sgr dropped", in: "\x1b[31m\u202efail\x1b[0m", width: 80, want: "\x1b[31mfail\x1b[0m"},
		{name: "bidi glued to osc dropped", in: "\u202e\x1b]52;c;x\x07ok", width: 80, want: "ok"},
		{name: "tag characters dropped", in: "a\U000E0041\U000E007Fb", width: 80, want: "ab"},
		{name: "line and paragraph separators dropped", in: "a\u2028b\u2029c", width: 80, want: "abc"},
		{name: "hangul fillers dropped", in: "a\u3164b\u115fc\uffa0d", width: 80, want: "abcd"},
		{name: "zero width joiner kept", in: "\U0001F468\u200d\U0001F4BB", width: 80, want: "\U0001F468\u200d\U0001F4BB"},
		{name: "utf8 multibyte", in: "hello 世界 ─ ▸", width: 80, want: "hello 世界 ─ ▸"},
		{name: "keeps sgr color", in: "\x1b[31;1mred\x1b[0m text", width: 80, want: "\x1b[31;1mred\x1b[0m text"},
		{name: "keeps sgr trailing semicolon", in: "\x1b[36;1mPreparing\x1b[0;m", width: 80, want: "\x1b[36;1mPreparing\x1b[0;m"},
		{name: "keeps sgr colon truecolor", in: "\x1b[38:2:255:0:0mrgb\x1b[0m", width: 80, want: "\x1b[38:2:255:0:0mrgb\x1b[0m"},
		{name: "joblog binary clear home cr tab nul", in: "\x1b[2J\x1b[H\r\r\ttail\x00", width: 80, want: "    tail"},
		{name: "csi cursor moves", in: "\x1b[10A\x1b[5B\x1b[3C\x1b[2Dup", width: 80, want: "up"},
		{name: "csi erase line", in: "\x1b[0Kline", width: 80, want: "line"},
		{name: "csi private param m dropped", in: "\x1b[?1mhello", width: 80, want: "hello"},
		{name: "csi intermediate m dropped", in: "\x1b[1 mhello", width: 80, want: "hello"},
		{name: "unterminated csi", in: "abc\x1b[31", width: 80, want: "abc"},
		{name: "osc 52 bel dropped", in: "\x1b]52;c;SGVsbG8=\x07hello", width: 80, want: "hello"},
		{name: "osc 52 st dropped", in: "\x1b]52;c;SGVsbG8=\x1b\\hello", width: 80, want: "hello"},
		{name: "osc 8 hyperlink st dropped", in: "\x1b]8;;http://x\x1b\\click\x1b]8;;\x1b\\", width: 80, want: "click"},
		{name: "osc 8 hyperlink bel dropped", in: "\x1b]8;;http://x\x07click\x1b]8;;\x07", width: 80, want: "click"},
		{name: "osc 0 title dropped", in: "\x1b]0;evil title\x07safe", width: 80, want: "safe"},
		{name: "unterminated osc dropped", in: "safe\x1b]52;c;unterminated", width: 80, want: "safe"},
		{name: "keeps s-acute with 0x9b byte", in: "x \u015b y", width: 80, want: "x \u015b y"},
		{name: "keeps oe and S-circumflex (0x93, 0x9c bytes)", in: "\u0153\u015c", width: 80, want: "\u0153\u015c"},
		{name: "osc payload with 0x9c continuation byte not terminated", in: "\x1b]0;\u015c evil\x07ok", width: 80, want: "ok"},
		{name: "osc payload s-acute then real C1 ST", in: "\x1b]0;\u015b\u009cok", width: 80, want: "ok"},
		{name: "real C1 CSI rune dropped", in: "a\u009b2Jb", width: 80, want: "ab"},
		{name: "dcs dropped", in: "\x1bP1$r0m\x1b\\ok", width: 80, want: "ok"},
		{name: "apc dropped", in: "\x1b_app data\x1b\\ok", width: 80, want: "ok"},
		{name: "pm dropped", in: "\x1b^private\x1b\\ok", width: 80, want: "ok"},
		{name: "sos dropped", in: "\x1bXsos\x1b\\ok", width: 80, want: "ok"},
		{name: "two byte esc dropped", in: "\x1bc\x1b(Bok", width: 80, want: "ok"},
		{name: "trailing bare esc", in: "ok\x1b", width: 80, want: "ok"},
		{name: "c1 raw 8bit csi dropped", in: "\x9b2Jhello", width: 80, want: "hello"},
		{name: "c1 raw 8bit sgr dropped", in: "\x9b31mhello", width: 80, want: "hello"},
		{name: "c1 raw bare 0x9b dropped", in: "\x9b", width: 80, want: ""},
		{name: "c1 utf8 csi dropped", in: "\u009b2Jhello", width: 80, want: "hello"},
		{name: "c1 utf8 osc dropped", in: "\u009d52;c;abc\x07hello", width: 80, want: "hello"},
		{name: "c1 utf8 bare controls dropped", in: "\u0085\u008ehello", width: 80, want: "hello"},
		{name: "c1 utf8 bare 0x9b dropped", in: "\u009b", width: 80, want: ""},
		{name: "cr overwrite neutralised", in: "fake\roverwrite", width: 80, want: "fakeoverwrite"},
		{name: "control chars and del dropped", in: "a\x00b\x07c\x08d\x7fe", width: 80, want: "abcde"},
		{name: "tabs expand to four spaces", in: "\ta\tb", width: 80, want: "    a    b"},
		{name: "zero width returns empty", in: "hello", width: 0, want: ""},
		{name: "negative width returns empty", in: "hello", width: -10, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Row(tc.in, tc.width); got != tc.want {
				t.Errorf("Row(%q, %d) = %q, want %q", tc.in, tc.width, got, tc.want)
			}
		})
	}
}

func TestRowCapsLongLine(t *testing.T) {
	got := Row(strings.Repeat("x", 200<<10), 80)
	if len(got) > 4*80+256 {
		t.Fatalf("len(Row(200KB, 80)) = %d, want <= %d", len(got), 4*80+256)
	}
	if len(got) < 80 {
		t.Fatalf("len(Row(200KB, 80)) = %d, want >= 80", len(got))
	}
}

func randomJunk() string {
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // seeded for a reproducible test
	junk := make([]byte, 300<<10)
	_, _ = rng.Read(junk)
	return string(junk)
}

func assertNoControls(t *testing.T, stripped string) {
	t.Helper()
	if !utf8.ValidString(stripped) {
		t.Fatalf("invalid UTF-8 leaked into sanitized output: %q", stripped)
	}
	for _, r := range stripped {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			t.Fatalf("control character %U leaked into sanitized output: %q", r, stripped)
		}
	}
}

func TestRowRandomBinary(t *testing.T) {
	assertNoControls(t, ansi.Strip(Row(randomJunk(), 104)))
}

func TestTextRandomBinary(t *testing.T) {
	got := Text(randomJunk())
	if strings.ContainsRune(got, 0x1b) {
		t.Fatal("escape leaked into Text output")
	}
	assertNoControls(t, got)
}

func TestText(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "fix: crash on start", "fix: crash on start"},
		{"emoji and scripts", "ok \U0001F44D \u4e16\u754c \u0645\u0631\u062d\u0628\u0627", "ok \U0001F44D \u4e16\u754c \u0645\u0631\u062d\u0628\u0627"},
		{"zwj emoji kept", "\U0001F468\u200d\U0001F469", "\U0001F468\u200d\U0001F469"},
		{"osc52 bel", "a\x1b]52;c;aGk=\x07b", "ab"},
		{"osc52 st", "a\x1b]52;c;aGk=\x1b\\b", "ab"},
		{"csi 2j", "a\x1b[2Jb", "ab"},
		{"sgr dropped", "\x1b[31mred\x1b[0m", "red"},
		{"dcs apc pm sos", "a\x1bPq\x1b\\b\x1b_x\x1b\\c\x1b^y\x1b\\d\x1bXz\x1b\\e", "abcde"},
		{"c1 csi", "a\u009b2Jb", "ab"},
		{"c1 osc", "a\u009d52;c;aGk=\x07b", "ab"},
		{"raw c1 csi", "a\x9b2Jb", "ab"},
		{"bidi override", "evil\u202egpj.exe", "evilgpj.exe"},
		{"hidden format", "a\u200b\u200e\ufeffb\U000E0041", "ab"},
		{"default ignorable dropped", "a\u00ad\u061c\u115f\u180e\u2065\u3164\uffa0\ufff0\U0001BCA0\U0001D173\U000E0000\U000E00FF\U000E01F0b", "ab"},
		{"shaping kept", "\u2764\ufe0f 1\ufe0f\u20e3 \U0001F3F3\ufe0f\u200d\U0001F308 \u845b\U000E0100 a\u034f\u17b4\u180b", "\u2764\ufe0f 1\ufe0f\u20e3 \U0001F3F3\ufe0f\u200d\U0001F308 \u845b\U000E0100 a\u034f\u17b4\u180b"},
		{"non-ascii spaces kept in prose", "a\u00a0b\u3000c", "a\u00a0b\u3000c"},
		{"newline cr tab become space", "title\nbody\r\nmore\tx", "title body  more x"},
		{"other controls dropped", "a\x00\x07\x08\x7fb", "ab"},
		{"invalid utf8 dropped", "a\xff\xfeb", "ab"},
		{"empty", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Text(tc.in); got != tc.want {
				t.Errorf("Text(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestValue(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"clean", "main", "main"},
		{"clean with ascii space", "hello world", "hello world"},
		{"clean non-latin", "ana-dal/ü", "ana-dal/ü"},
		{"clean plain emoji", "fix-\U0001F600", "fix-\U0001F600"},
		{"zero width", "ma\u200bin", `"ma\u200bin"`},
		{"soft hyphen", "feat\u00adx", `"feat\u00adx"`},
		{"bidi", "a\u202eb", `"a\u202eb"`},
		{"escape", "\x1b[2Jx", `"\x1b[2Jx"`},
		{"newline", "l1\nl2", `"l1\nl2"`},
		{"hangul halfwidth filler", "ma\uffa0in", `"ma\uffa0in"`},
		{"hangul filler", "ma\u3164in", `"ma\u3164in"`},
		{"mongolian fvs", "ma\u180bin", `"ma\u180bin"`},
		{"khmer inherent vowel", "ma\u17b4in", `"ma\u17b4in"`},
		{"reserved default ignorable 2065", "ma\u2065in", `"ma\u2065in"`},
		{"reserved default ignorable fff0", "ma\ufff0in", `"ma\ufff0in"`},
		{"plane 14 reserved e0000", "ma\U000E0000in", `"ma\U000e0000in"`},
		{"ideographic space", "main\u3000", `"main\u3000"`},
		{"nbsp", "main\u00a0", `"main\u00a0"`},
		{"braille blank", "main\u2800", `"main\u2800"`},
		{"vs16 after digit", "v1.2.3\ufe0f", `"v1.2.3\ufe0f"`},
		{"vs15 after emoji", "x\U0001F680\ufe0e", `"x` + "\U0001F680" + `\ufe0e"`},
		{"zwj between emoji", "\U0001F468\u200d\U0001F4BB", `"` + "\U0001F468" + `\u200d` + "\U0001F4BB" + `"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Value(tt.in)
			if got != tt.want {
				t.Fatalf("Value(%q) = %q, want %q", tt.in, got, tt.want)
			}
			if Text(got) != got || Ident(got) != got {
				t.Fatalf("Value(%q) = %q is not terminal/ident-safe", tt.in, got)
			}
		})
	}
}

func TestIdent(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "feature/x-1", "feature/x-1"},
		{"ascii space kept", "a b", "a b"},
		{"zero width space", "ma\u200bin", "ma\ufffdin"},
		{"trailing zwj", "main\u200d", "main\ufffd"},
		{"cgj", "ma\u034fin", "ma\ufffdin"},
		{"variation selector", "a\ufe0fb", "a\ufffdb"},
		{"variation selector supplement", "a\U000E0100b", "a\ufffdb"},
		{"bidi override", "a\u202eb", "a\ufffdb"},
		{"tag characters", "a\U000E0041b", "a\ufffdb"},
		{"mongolian fvs", "ma\u180bin", "ma\ufffdin"},
		{"khmer inherent vowel", "ma\u17b4in", "ma\ufffdin"},
		{"reserved 2065", "ma\u2065in", "ma\ufffdin"},
		{"reserved fff0", "ma\ufff0in", "ma\ufffdin"},
		{"plane 14 e0000", "ma\U000E0000in", "ma\ufffdin"},
		{"hangul halfwidth filler", "ma\uffa0in", "ma\ufffdin"},
		{"ideographic space", "main\u3000", "main\ufffd"},
		{"nbsp", "main\u00a0", "main\ufffd"},
		{"braille blank", "main\u2800", "main\ufffd"},
		{"ogham space", "main\u1680", "main\ufffd"},
		{"thin space", "main\u2009", "main\ufffd"},
		{"narrow nbsp", "main\u202f", "main\ufffd"},
		{"math space", "main\u205f", "main\ufffd"},
		{"escape marked", "a\x1b]52;c;aGk=\x07b\x1b[2Jc", "a\ufffdb\ufffdc"},
		{"c1 csi marked", "main\u009b31m", "main\ufffd"},
		{"controls marked", "a\x00\x7fb\u0085c", "a\ufffd\ufffdb\ufffdc"},
		{"newline to space", "a\nb", "a b"},
		{"emoji kept", "fix-\U0001F600", "fix-\U0001F600"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Ident(tt.in); got != tt.want {
				t.Fatalf("Ident(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestValueJoinersAndSpaces(t *testing.T) {
	keep := []string{"main", "release/v1.2.3", "fix-\U0001F600"}
	for _, s := range keep {
		if got := Value(s); got != s {
			t.Errorf("Value(%q) = %q, want unchanged", s, got)
		}
	}
	quote := []string{
		"main\u200d", "\u200dmain", "ma\u200din", "a\u200d\U0001F600", "\U0001F600\u200db",
		"\U0001F468\u200d\U0001F469\u200d\U0001F467", "\u2764\ufe0f", "1\ufe0f\u20e3",
		"v1.2.3\ufe0f", "x\U0001F680\ufe0e",
		"ma\u034fin", "main\ufe0f", "a\ufe0eb", "\ufe0f", "\u9fa0\U000E0100", "ma\u200bin",
		"ma\uffa0in", "ma\u3164in", "ma\u180bin", "ma\u17b4in", "ma\u2065in", "ma\ufff0in", "ma\U000E0000in",
		"main\u3000", "main\u00a0", "main\u2800", "main\u1680", "main\u2009", "main\u202f", "main\u205f",
	}
	for _, s := range quote {
		got := Value(s)
		if got == s || !strings.HasPrefix(got, `"`) || Ident(got) != got {
			t.Errorf("Value(%q) = %q, want quoted and fully escaped", s, got)
		}
	}
}
