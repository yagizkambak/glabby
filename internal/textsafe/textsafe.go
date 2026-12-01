// Package textsafe makes untrusted text (API fields, job logs) safe to print
// in a terminal. It is a leaf package: it imports nothing from the UI.
//
// Hidden characters (bidi controls, zero-width characters, tag characters,
// joiners, variation selectors) cannot be told apart by eye, so two policies
// exist and every call site uses exactly one of them:
//   - Text drops them silently, except the joiners and selectors that shape a
//     visible glyph (see shaping). Use it for prose (titles, descriptions, log
//     lines) where the exact characters do not matter.
//   - Ident replaces each of them with a visible U+FFFD. Use it at decode time
//     for identifiers that a person compares by eye before a write (refs,
//     branch names, environment and user names), so "ma<ZWSP>in" reads
//     "ma\ufffdin" and cannot pass for "main". An escape sequence, control
//     character or invalid byte also leaves one U+FFFD.
//
// Value is the third tool: it draws a raw string that is sent back to the API
// unchanged, and quotes it with escapes whenever it hides anything.
package textsafe

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	bytesPerCell = 4
	extraBytes   = 256
)

// Text makes an untrusted single-line API field safe: it drops every escape
// sequence (CSI including SGR, OSC including OSC 52, DCS/APC/PM/SOS, 7-bit and
// 8-bit forms), every C0/C1 control character, the hidden format characters
// (see isHiddenFormat) and invalid UTF-8. Newline, carriage return and tab
// become one space each so single-line fields stay single-line. Printable
// text, emoji (including ZWJ and variation selectors) and non-Latin scripts
// are kept.
func Text(s string) string {
	return scan(s, false, " ", false)
}

// Typed makes typed or pasted key runes safe to append to an input buffer: it
// is Text over the runes, so a bracketed paste cannot carry an escape sequence
// or control character into a search line, and a multi-line paste becomes one
// line. Every single-line input uses it for what it takes from tea.KeyMsg.
// Like Text it drops zero-width non-joiners, so a query that needs one cannot be typed.
func Typed(r []rune) string {
	return Text(string(r))
}

// Ident is Text for identifiers: every hidden format character (all Unicode
// Default_Ignorable_Code_Point ranges, Cf, Zl, Zp), the zero-width joiner
// U+200D and non-ASCII spaces (Unicode Zs other than ASCII space plus U+2800)
// are replaced with a visible U+FFFD instead of being removed or left blank.
// So is every escape sequence, control character and invalid byte that Text
// drops: git accepts C1 controls in ref names. An identifier
// decoded with Ident is for display and comparison only and must not be sent
// back to the API; values sent back to the API must come from an ID or a raw
// copy.
func Ident(s string) string {
	return scan(s, false, " ", true)
}

// Value renders an untrusted value that is sent back to the API unchanged
// (a ref name, an input default or option). Clean values are returned as is.
// Any value that Text would change, or that holds a joiner (U+200D), variation
// selector, default-ignorable code point or non-ASCII space, is shown
// Go-quoted with every hidden, control or non-ASCII space character escaped,
// so "ma\u200bin" or "main\u3000" cannot pass for "main".
func Value(s string) string {
	if Text(s) == s && !strings.ContainsFunc(s, isHiddenInIdent) {
		return s
	}
	return escapeHidden(strconv.QuoteToGraphic(s))
}

// escapeHidden writes any rune that Ident considers hidden (format characters,
// joiners, variation selectors, non-ASCII spaces) as a \u or \U escape, since
// strconv.QuoteToGraphic leaves graphic runes such as Hangul fillers,
// variation selectors and Unicode spaces literal.
func escapeHidden(q string) string {
	var b strings.Builder
	for _, r := range q {
		switch {
		case !isHiddenInIdent(r):
			b.WriteRune(r)
		case r > 0xffff:
			fmt.Fprintf(&b, `\U%08x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

// Clip makes one log line safe to copy to the clipboard: Text, but tabs are
// kept so copied indentation survives.
func Clip(s string) string {
	parts := strings.Split(s, "\t")
	for i, p := range parts {
		parts[i] = Text(p)
	}
	return strings.Join(parts, "\t")
}

// Row makes untrusted log text safe for a terminal row: it keeps SGR colour
// sequences (\x1b[...m), drops everything Text drops, expands tabs to four
// spaces, and caps the input scanned to a multiple of width.
func Row(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lim := bytesPerCell*width + extraBytes; len(s) > lim {
		s = strings.ToValidUTF8(s[:lim], "")
	}
	return scan(s, true, "    ", false)
}

// scan is the shared sanitiser. Tabs become tab; for Text and Ident (keepSGR
// false) \n and \r also become tab (one space), for Row they are dropped.
// When ident is true, everything Text would drop and every hidden rune (see
// isHiddenInIdent) becomes one U+FFFD.
func scan(s string, keepSGR bool, tab string, ident bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c, written := s[i], b.Len()
		switch {
		case c == 0x1b:
			i = handleEscape(&b, s, i, keepSGR)
		case c == '\t' || (!keepSGR && (c == '\n' || c == '\r')):
			b.WriteString(tab)
			i++
		case c < 0x20 || c == 0x7f:
			i++
		case c < 0x80:
			b.WriteByte(c)
			i++
		default:
			i = handleMultibyte(&b, s, i, ident)
		}
		if ident && b.Len() == written {
			b.WriteRune(unicode.ReplacementChar)
		}
	}
	return b.String()
}

// handleMultibyte copies the rune at s[i] unless it is invalid, a C1 control
// (whose sequence is skipped) or hidden.
func handleMultibyte(b *strings.Builder, s string, i int, ident bool) int {
	r, size := utf8.DecodeRuneInString(s[i:])
	if r == utf8.RuneError && size == 1 {
		if c := s[i]; c <= 0x9f {
			return handleC1(s, c, i+1)
		}
		return i + 1
	}
	if r >= 0x80 && r <= 0x9f {
		return handleC1(s, byte(r), i+size)
	}
	if isHiddenFormat(r) || (ident && isHiddenInIdent(r)) {
		return i + size
	}
	b.WriteString(s[i : i+size])
	return i + size
}

// handleEscape consumes an ESC sequence starting at s[i]. Plain SGR sequences
// are copied to b when keepSGR is set; every other escape sequence is dropped.
func handleEscape(b *strings.Builder, s string, i int, keepSGR bool) int {
	if i+1 >= len(s) {
		return i + 1
	}
	switch s[i+1] {
	case '[':
		return handleCSI(b, s, i, keepSGR)
	case ']':
		return skipStringSeq(s, i+2, true)
	case 'P', 'X', '^', '_':
		return skipStringSeq(s, i+2, false)
	}
	return skipSimpleEscape(s, i)
}

// skipSimpleEscape drops a two-byte or nF escape (ESC, intermediates, final).
func skipSimpleEscape(s string, i int) int {
	j := i + 1
	for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
		j++
	}
	if j < len(s) && s[j] >= 0x30 && s[j] <= 0x7e {
		return j + 1
	}
	return i + 1
}

// handleCSI consumes ESC [ ... starting at s[i]; a plain SGR sequence is
// copied to b when keepSGR is set.
func handleCSI(b *strings.Builder, s string, i int, keepSGR bool) int {
	j := i + 2
	for j < len(s) && s[j] >= 0x30 && s[j] <= 0x3f {
		j++
	}
	params := s[i+2 : j]
	for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
		j++
	}
	if j >= len(s) {
		return j
	}
	if keepSGR && s[j] == 'm' && strings.Trim(params, "0123456789;:") == "" && j == i+2+len(params) {
		b.WriteString(s[i : j+1])
		return j + 1
	}
	if s[j] >= 0x40 && s[j] <= 0x7e {
		return j + 1
	}
	return j
}

func handleC1(s string, code byte, next int) int {
	switch code {
	case 0x9b:
		return skipCSI(s, next)
	case 0x9d:
		return skipStringSeq(s, next, true)
	case 0x90, 0x98, 0x9e, 0x9f:
		return skipStringSeq(s, next, false)
	default:
		return next
	}
}

func skipCSI(s string, j int) int {
	for j < len(s) && s[j] >= 0x30 && s[j] <= 0x3f {
		j++
	}
	for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
		j++
	}
	if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
		return j + 1
	}
	return j
}

// skipStringSeq advances past an OSC/DCS/SOS/PM/APC payload and its terminator
// (ST, 8-bit ST, or BEL when allowBEL is true).
func skipStringSeq(s string, j int, allowBEL bool) int {
	for j < len(s) {
		switch c := s[j]; {
		case c == 0x07 && allowBEL:
			return j + 1
		case c == 0x1b:
			if j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
			return j
		case c < 0x80:
			j++
		default:
			r, size := utf8.DecodeRuneInString(s[j:])
			if r == 0x9c || (r == utf8.RuneError && size == 1 && c == 0x9c) {
				return j + size
			}
			j += size
		}
	}
	return j
}

// defaultIgnorable holds the full Unicode Default_Ignorable_Code_Point ranges
// from DerivedCoreProperties, including reserved default-ignorable slots
// (U+2065, U+FFF0-U+FFF8, U+E0000-U+E0FFF), Hangul fillers, Khmer inherent
// vowels, Mongolian free variation selectors, CGJ (U+034F) and variation
// selectors.
var defaultIgnorable = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x00ad, 0x00ad, 1},
		{0x034f, 0x034f, 1},
		{0x061c, 0x061c, 1},
		{0x115f, 0x1160, 1},
		{0x17b4, 0x17b5, 1},
		{0x180b, 0x180f, 1},
		{0x200b, 0x200f, 1},
		{0x202a, 0x202e, 1},
		{0x2060, 0x206f, 1},
		{0x3164, 0x3164, 1},
		{0xfe00, 0xfe0f, 1},
		{0xfeff, 0xfeff, 1},
		{0xffa0, 0xffa0, 1},
		{0xfff0, 0xfff8, 1},
	},
	R32: []unicode.Range32{
		{0x1bca0, 0x1bca3, 1},
		{0x1d173, 0x1d17a, 1},
		{0xe0000, 0xe0fff, 1},
	},
	LatinOffset: 1,
}

// shaping holds the default-ignorable runes that change how a neighbouring
// glyph is drawn and cannot reorder text: CGJ, Khmer inherent vowels, Mongolian
// variation selectors, ZWJ and the variation selectors. Emoji and CJK variants
// need them, so Text and Row keep them; Ident and Value still catch them.
var shaping = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x034f, 0x034f, 1},
		{0x17b4, 0x17b5, 1},
		{0x180b, 0x180d, 1},
		{0x180f, 0x180f, 1},
		{0x200d, 0x200d, 1},
		{0xfe00, 0xfe0f, 1},
	},
	R32: []unicode.Range32{
		{0xe0100, 0xe01ef, 1},
	},
}

// isHiddenFormat reports invisible characters that untrusted text could use
// to spoof a line:
//   - every Unicode Default_Ignorable_Code_Point except the shaping runes
//     (bidi controls, zero-width space/non-joiner, BOM, soft hyphen, Hangul
//     fillers, tag characters and reserved default-ignorable code points);
//   - every other Unicode Cf format character;
//   - the line and paragraph separators U+2028/U+2029 (Zl, Zp), which some
//     terminals draw with a width.
func isHiddenFormat(r rune) bool {
	return !unicode.Is(shaping, r) &&
		unicode.In(r, defaultIgnorable, unicode.Cf, unicode.Zl, unicode.Zp)
}

// isNonASCIISpace reports Unicode space separators other than ASCII space
// (U+00A0, U+1680, U+2000-U+200A, U+202F, U+205F, U+3000) plus Braille
// Pattern Blank (U+2800), which render as a blank gap and could spoof space
// in an identifier or raw value.
func isNonASCIISpace(r rune) bool {
	return r == '\u2800' || (r != ' ' && unicode.Is(unicode.Zs, r))
}

// isHiddenInIdent reports runes that Ident replaces with U+FFFD and Value
// escapes: every hidden format character, the shaping runes and non-ASCII
// spaces.
func isHiddenInIdent(r rune) bool {
	return isHiddenFormat(r) || unicode.Is(shaping, r) || isNonASCIISpace(r)
}
