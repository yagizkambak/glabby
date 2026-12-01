package cli

import (
	"strings"

	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// SafeErrorText is err's text for the terminal: every line goes through
// textsafe.Text, so a path or flag value with escape sequences or control
// bytes cannot reach the terminal, while a multi-line error stays readable.
func SafeErrorText(err error) string {
	lines := strings.Split(err.Error(), "\n")
	for i, l := range lines {
		lines[i] = textsafe.Text(l)
	}
	return strings.Join(lines, "\n")
}
