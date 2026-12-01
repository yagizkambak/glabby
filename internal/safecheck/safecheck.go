// Package safecheck is the oracle of the fuzz tests: it says what must never
// reach a terminal. It shares no code or table with textsafe, which it checks,
// and only tests import it.
package safecheck

import (
	"fmt"
	"unicode"
	"unicode/utf8"
)

// ignorable is Unicode's Default_Ignorable_Code_Point (DerivedCoreProperties),
// written out. A true entry shapes the glyph beside it, so prose may hold it.
var ignorable = []struct {
	lo, hi  rune
	shaping bool
}{
	{0x00ad, 0x00ad, false},
	{0x034f, 0x034f, true},
	{0x061c, 0x061c, false},
	{0x115f, 0x1160, false},
	{0x17b4, 0x17b5, true},
	{0x180b, 0x180d, true},
	{0x180e, 0x180e, false},
	{0x180f, 0x180f, true},
	{0x200b, 0x200c, false},
	{0x200d, 0x200d, true},
	{0x200e, 0x200f, false},
	{0x202a, 0x202e, false},
	{0x2060, 0x206f, false},
	{0x3164, 0x3164, false},
	{0xfe00, 0xfe0f, true},
	{0xfeff, 0xfeff, false},
	{0xffa0, 0xffa0, false},
	{0xfff0, 0xfff8, false},
	{0x1bca0, 0x1bca3, false},
	{0x1d173, 0x1d17a, false},
	{0xe0000, 0xe00ff, false},
	{0xe0100, 0xe01ef, true},
	{0xe01f0, 0xe0fff, false},
}

// HiddenInText reports a character that prose must not hold: a control, a line
// or paragraph separator, a format character or a default-ignorable one that
// shapes nothing.
func HiddenInText(r rune) bool {
	for _, x := range ignorable {
		if r >= x.lo && r <= x.hi {
			return !x.shaping
		}
	}
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

// HiddenInIdent adds what an identifier must not hold either: every
// default-ignorable character and every blank but the ASCII space.
func HiddenInIdent(r rune) bool {
	for _, x := range ignorable {
		if r >= x.lo && r <= x.hi {
			return true
		}
	}
	return HiddenInText(r) || r == 0x2800 || (r != ' ' && unicode.Is(unicode.Zs, r))
}

// Text names the first thing in s that prose must not hold, "" for none.
func Text(s string) string { return first(s, HiddenInText) }

// Ident names the first thing in s that an identifier must not hold.
func Ident(s string) string { return first(s, HiddenInIdent) }

func first(s string, bad func(rune) bool) string {
	if !utf8.ValidString(s) {
		return "invalid UTF-8"
	}
	for _, r := range s {
		if bad(r) {
			return fmt.Sprintf("U+%04X", r)
		}
	}
	return ""
}

// Plain reports valid text without a control character, so that a sanitiser
// may touch nothing in it but its hidden characters.
func Plain(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.Is(unicode.Cc, r) {
			return false
		}
	}
	return true
}
