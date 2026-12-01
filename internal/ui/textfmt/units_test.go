package textfmt

import (
	"strings"
	"testing"
)

func TestBytes(t *testing.T) {
	cases := map[int64]string{
		0: "0 B", 1023: "1023 B", 1048575: "1.0 MiB", 1073741823: "1.0 GiB", 1048576 - 52: "1023.9 KiB", 1024: "1.0 KiB",
		17_613: "17.2 KiB", 88_246_477: "84.2 MiB", 3 << 30: "3.0 GiB", 5000 << 30: "5000.0 GiB", -1: "-",
	}
	for n, want := range cases {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestOrDash(t *testing.T) {
	if got := OrDash(""); got != "-" {
		t.Errorf("empty = %q", got)
	}
	if got := OrDash("ok"); got != "ok" {
		t.Errorf("plain = %q", got)
	}
	if got := OrDash("a\x1b]0;x\x07b"); strings.ContainsRune(got, 0x1b) {
		t.Errorf("escape survived: %q", got)
	}
}

func TestLastSegment(t *testing.T) {
	for in, want := range map[string]string{"a/b/c": "c", "solo": "solo", "": "", "a/": ""} {
		if got := LastSegment(in); got != want {
			t.Errorf("LastSegment(%q) = %q, want %q", in, got, want)
		}
	}
}
