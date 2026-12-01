package ui

import (
	"errors"
	"net/http"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
)

// ErrText turns an API error into a one-line, user-facing message. Known
// statuses get actionable wording; everything else is the flattened error text.
func ErrText(err error) string {
	if err == nil {
		return ""
	}
	var ut interface{ UserText() string }
	if errors.As(err, &ut) {
		return clean(ut.UserText())
	}
	if gitlab.IsTLSHandshakeTimeout(err) {
		return "TLS handshake timed out — see README.md#network-trouble"
	}
	switch gitlab.StatusCode(err) {
	case http.StatusUnauthorized:
		return "token rejected — see README.md#token"
	case http.StatusTooManyRequests:
		return "rate limited, retrying"
	}
	return clean(err.Error())
}

// maxCleanInput bounds the text Fields walks: only 200 cells are shown, and
// View runs this on every frame.
const maxCleanInput = 4 << 10

// clean flattens whitespace and removes terminal escapes: server text is
// untrusted and reaches the toast.
func clean(s string) string {
	if len(s) > maxCleanInput {
		s = strings.ToValidUTF8(s[:maxCleanInput], "")
	}
	return ansi.Strip(textfmt.SanitizeRow(strings.Join(strings.Fields(s), " "), 200))
}
