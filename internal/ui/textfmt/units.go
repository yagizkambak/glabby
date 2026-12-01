package textfmt

import (
	"fmt"
	"strconv"
	"strings"

	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const kib = 1024

// OrDash is s made safe for a terminal, or "-" when it is empty.
func OrDash(s string) string {
	if s == "" {
		return "-"
	}
	return textsafe.Text(s)
}

// Bytes prints n as B, KiB, MiB or GiB with one decimal; a negative n is "-".
func Bytes(n int64) string {
	switch {
	case n < 0:
		return "-"
	case n < kib:
		return strconv.FormatInt(n, 10) + " B"
	}
	f := float64(n)
	for _, u := range []string{"KiB", "MiB"} {
		f /= kib
		if f < kib-0.05 { // 1023.96 would print as 1024.0
			return fmt.Sprintf("%.1f %s", f, u)
		}
	}
	return fmt.Sprintf("%.1f GiB", f/kib)
}

// LastSegment is the part of a "/"-separated path after its last "/".
func LastSegment(path string) string {
	return path[strings.LastIndexByte(path, '/')+1:]
}
