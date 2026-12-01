//go:build linux

package e2e

import (
	"strings"
	"testing"
)

// TestCheckerFlagsEveryForbiddenSequence proves the raw-output checker bites:
// each of these must be reported, and the clean ones must not.
func TestCheckerFlagsEveryForbiddenSequence(t *testing.T) {
	t.Parallel()
	bad := map[string]string{
		"OSC 52 clipboard":       "x\x1b]52;c;ZXZpbA==\x07y",
		"OSC 52 with ST":         "x\x1b]52;c;ZXZpbA==\x1b\\y",
		"OSC 0 title":            "\x1b]0;pwned\x07",
		"OSC 2 title":            "\x1b]2;pwned\x1b\\",
		"OSC 8 link":             "\x1b]8;;http://evil.invalid/\x1b\\text\x1b]8;;\x1b\\",
		"OSC 9 notification":     "\x1b]9;hello\x07",
		"OSC 777 notification":   "\x1b]777;notify;a;b\x07",
		"DCS":                    "\x1bP1$r\x1b\\",
		"APC":                    "\x1b_apc\x1b\\",
		"PM":                     "\x1b^pm\x1b\\",
		"SOS":                    "\x1bXsos\x1b\\",
		"raw C1 CSI byte":        "a\x9b31mb",
		"encoded C1 CSI":         "a\u009b31mb",
		"encoded C1 OSC":         "a\u009d52;c;QQ==\u009cb",
		"right-to-left override": "a\u202eb",
		"isolate":                "a\u2066b",
		"bell inside text":       "a\ab",
		"bell not allowed":       "\x1b[0m\a\x1b[0m",
		"carriage return":        "abc\rdef",
		"mouse reporting on":     "\x1b[?1000h",
		"unknown CSI":            "\x1b[2~",
		"window report":          "\x1b[21t",
		"title push":             "\x1b[22;0t",
		"save cursor":            "\x1b7",
		"reset":                  "\x1bc",
		"NUL":                    "a\x00b",
		"escape then text":       "\x1bZ",
	}
	for name, raw := range bad {
		if got := checkRaw([]byte(raw), false); len(got) == 0 {
			t.Errorf("%s: not reported", name)
		}
	}
	good := []string{
		"\x1b]11;?\x1b\\\x1b[6n\x1b[?25l\x1b[?1049h\x1b[2J\x1b[H\x1b[?2004h",
		"\x1b[H\r\x1b[1;38;5;232;48;5;202m glabby \x1b[0m x\r\ny\r\n\x1b[30;H\x1b[K",
		"\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?1049l\x1b[?25h",
		"text with emoji 🎉 and 日本語 and \u200d joiner",
	}
	for _, raw := range good {
		if got := checkRaw([]byte(raw), false); len(got) != 0 {
			t.Errorf("%q reported: %v", raw, got)
		}
	}
	if got := checkRaw([]byte("\x1b[0m\a\x1b[0m"), true); len(got) != 0 {
		t.Errorf("the app's own bell reported: %v", got)
	}
	if got := checkRaw([]byte("a\ab"), true); len(got) == 0 {
		t.Error("a bell inside text passes as the app's own")
	}
}

func TestPlainTextDropsSequences(t *testing.T) {
	t.Parallel()
	raw := "\x1b[1;31mred\x1b[0m \x1b]0;title\x07text\r\nnext"
	if got := plainText([]byte(raw)); got != "red text\nnext" {
		t.Fatalf("got %q", got)
	}
	if !strings.Contains(plainText([]byte("\x1b[H\r\x1b[1mCNRYx\x1b[0m")), "CNRYx") {
		t.Fatal("canary lost")
	}
}

// TestLoopbackRecognition covers the address forms of /proc/net/tcp.
func TestLoopbackRecognition(t *testing.T) {
	t.Parallel()
	for addr, want := range map[string]bool{
		"0100007F:1F90":                         true,
		"0200007F:0050":                         true,
		"00000000:0000":                         true,
		"010200C0:0009":                         false, // 192.0.2.1
		"00000000000000000000000001000000:01BB": true,
		"0000000000000000FFFF00000100007F:01BB": true,
		"B80D01200000000000000000FA00A000:01BB": false,
	} {
		if got := loopback(addr); got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
}
