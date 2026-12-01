package cli_test

import (
	"errors"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/cli"
)

func TestSafeErrorTextKeepsLinesAndDropsControls(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "unknown flag: --x", "unknown flag: --x"},
		{"two lines stay two lines", "first problem\nsecond problem", "first problem\nsecond problem"},
		{"osc title", "open /tmp/a\x1b]0;PWNED\x07b: no such file", "open /tmp/ab: no such file"},
		{"csi clear", "x\x1b[2Jy", "xy"},
		{"c1 csi", "x\u009b2Jy", "xy"},
		{"cr", "ok\rfake", "ok fake"},
		{"tab", "a\tb", "a b"},
		{"bidi", "a\u202eb", "ab"},
		{"invalid utf8", "a\xffb", "ab"},
		{"hostile line after a good one", "good\n\x1b[2Jbad", "good\nbad"},
	}
	for _, tc := range tests {
		if got := cli.SafeErrorText(errors.New(tc.in)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
