//go:build linux

package e2e

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type tokKind int

const (
	tokText tokKind = iota
	tokCSI
	tokOSC
	tokEsc  // ESC plus one or two bytes
	tokStr  // DCS, APC, PM, SOS
	tokCtrl // a C0 byte
	tokBad  // C1 byte or invalid UTF-8
)

type token struct {
	kind tokKind
	text string
}

// tokenize splits terminal output into text and control sequences.
func tokenize(raw []byte) []token {
	var out []token
	for len(raw) > 0 {
		var t token
		var n int
		switch c := raw[0]; {
		case c == 0x1b:
			t, n = escToken(raw)
		case c < 0x20 || c == 0x7f:
			t, n = token{tokCtrl, string(c)}, 1
		default:
			t, n = textToken(raw)
		}
		out = append(out, t)
		raw = raw[n:]
	}
	return out
}

// textToken takes one run of printable text, or one bad byte.
func textToken(raw []byte) (token, int) {
	i := 0
	for i < len(raw) && raw[i] >= 0x20 && raw[i] != 0x7f {
		r, size := utf8.DecodeRune(raw[i:])
		if r == utf8.RuneError && size == 1 {
			if i == 0 {
				return token{tokBad, fmt.Sprintf("byte %#02x", raw[0])}, 1
			}
			break
		}
		if r >= 0x80 && r <= 0x9f {
			if i == 0 {
				return token{tokBad, fmt.Sprintf("C1 rune U+%04X", r)}, size
			}
			break
		}
		i += size
	}
	return token{tokText, string(raw[:i])}, i
}

// escToken reads the escape sequence at the start of raw.
func escToken(raw []byte) (token, int) {
	if len(raw) < 2 {
		return token{tokEsc, "\x1b"}, 1
	}
	switch raw[1] {
	case '[':
		i := 2
		for i < len(raw) && raw[i] >= 0x20 && raw[i] <= 0x3f {
			i++
		}
		if i < len(raw) {
			i++ // the final byte
		}
		return token{tokCSI, string(raw[1:i])}, i
	case ']':
		return strToken(tokOSC, raw, true)
	case 'P', '_', '^', 'X':
		return strToken(tokStr, raw, false)
	}
	i := 1
	for i < len(raw) && raw[i] >= 0x20 && raw[i] <= 0x2f { // intermediates, as in ESC ( B
		i++
	}
	if i < len(raw) {
		i++ // the final byte
	}
	return token{tokEsc, string(raw[1:i])}, i
}

// strToken reads a string sequence up to its terminator (BEL only for OSC).
func strToken(kind tokKind, raw []byte, belEnds bool) (token, int) {
	body := raw[2:]
	end, skip := len(body), 0
	if i := bytes.Index(body, []byte("\x1b\\")); i >= 0 {
		end, skip = i, 2
	}
	if belEnds {
		if i := bytes.IndexByte(body[:end], 7); i >= 0 {
			end, skip = i, 1
		}
	}
	return token{kind, string(raw[1:2]) + string(body[:end])}, 2 + end + skip
}

// plainText is the printable text of raw: newlines stay, sequences go.
func plainText(raw []byte) string {
	var b strings.Builder
	for _, t := range tokenize(raw) {
		switch {
		case t.kind == tokText:
			b.WriteString(t.text)
		case t.kind == tokCtrl && t.text == "\n":
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// allowedCSI is every control sequence glabby, Bubble Tea and lipgloss emit
// (learned from a run against a friendly server). Anything else is a finding.
var allowedCSI = []*regexp.Regexp{
	regexp.MustCompile(`^\[[0-9;:]*m$`),                // SGR colours and styles
	regexp.MustCompile(`^\[([0-9]+)?(;([0-9]+)?)?H$`),  // cursor position
	regexp.MustCompile(`^\[[0-2]?[JK]$`),               // erase in display and in line
	regexp.MustCompile(`^\[\?(1049|25|2004)[hl]$`),     // alternate screen, cursor, bracketed paste
	regexp.MustCompile(`^\[\?(1000|1002|1003|1006)l$`), // mouse reporting off, never on
	regexp.MustCompile(`^\[6n$`),                       // cursor position query
}

// allowedOSC is the one string sequence the program may send: the background
// colour query. OSC 52 (clipboard) is only for an explicit copy, which these
// tests never press.
var allowedOSC = regexp.MustCompile(`^\]11;\?$`)

// No other ESC sequence (save cursor, reset, character sets) is expected.

var bidi = "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069"

// checkRaw returns one line per forbidden thing in the raw output. bellOK says
// the app may ring its own bell.
func checkRaw(raw []byte, bellOK bool) []string {
	var bad []string
	toks := tokenize(raw)
	for i, t := range toks {
		if msg := checkToken(t, toks, i, bellOK); msg != "" && !slices.Contains(bad, msg) {
			bad = append(bad, msg)
		}
	}
	return bad
}

func checkToken(t token, toks []token, i int, bellOK bool) string {
	switch t.kind {
	case tokText:
		if j := strings.IndexAny(t.text, bidi); j >= 0 {
			return fmt.Sprintf("bidi control U+%04X in %q", []rune(t.text[j:])[0], clip(t.text))
		}
	case tokCSI:
		for _, re := range allowedCSI {
			if re.MatchString(t.text) {
				return ""
			}
		}
		return fmt.Sprintf("CSI not on the allow-list: %q", t.text)
	case tokOSC:
		if !allowedOSC.MatchString(t.text) {
			return fmt.Sprintf("OSC not on the allow-list: %q", clip(t.text))
		}
	case tokStr:
		return fmt.Sprintf("DCS/APC/PM/SOS sequence: %q", clip(t.text))
	case tokEsc:
		return fmt.Sprintf("ESC sequence not on the allow-list: %q", t.text)
	case tokBad:
		return "C1 or invalid byte: " + t.text
	case tokCtrl:
		return checkCtrl(t.text, toks, i, bellOK)
	}
	return ""
}

// checkCtrl allows newline, a carriage return that ends a line, and the bell
// when the app may ring it.
func checkCtrl(c string, toks []token, i int, bellOK bool) string {
	switch c {
	case "\n":
		return ""
	case "\r":
		if i+1 < len(toks) && toks[i+1].kind == tokCtrl && toks[i+1].text == "\n" {
			return ""
		}
		if i+1 < len(toks) && toks[i+1].kind == tokCSI {
			return "" // a return before a cursor movement redraws the line
		}
		if i == 0 || startsLine(toks[i-1]) {
			return "" // the renderer's return to column one after it moved the cursor
		}
		return fmt.Sprintf("carriage return inside text: %q then %q", around(toks, i-1), around(toks, i+1))
	case "\a":
		if bellOK && !textAt(toks, i-1) && !textAt(toks, i+1) {
			return "" // the app's own bell is a write of its own, between frames
		}
		return "BEL"
	}
	return fmt.Sprintf("control byte %q", c)
}

func clip(s string) string {
	if len(s) > 60 {
		return s[:60] + "..."
	}
	return s
}

// around is the text of token i, or "" outside the list.
func around(toks []token, i int) string {
	if i < 0 || i >= len(toks) {
		return ""
	}
	return clip(toks[i].text)
}

// startsLine reports a token after which a carriage return is the renderer's
// own: a cursor movement or erase, or a line feed.
func startsLine(t token) bool {
	if t.kind == tokCtrl {
		return t.text == "\n"
	}
	return t.kind == tokCSI && strings.ContainsAny(t.text[len(t.text)-1:], "HABCDJK")
}

// textAt reports whether token i is printable text.
func textAt(toks []token, i int) bool {
	return i >= 0 && i < len(toks) && toks[i].kind == tokText
}
