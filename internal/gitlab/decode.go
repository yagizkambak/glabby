package gitlab

import (
	"regexp"
	"strings"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// pageInfo is the GraphQL pageInfo selection used by paginated queries.
type pageInfo struct {
	EndCursor   string `json:"endCursor"`
	HasNextPage bool   `json:"hasNextPage"`
}

// parseTime parses an RFC3339 timestamp; empty or malformed input yields the
// zero time.
func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// parseTimePtr is parseTime for optional fields; nil yields the zero time.
func parseTimePtr(s *string) time.Time {
	if s == nil {
		return time.Time{}
	}
	return parseTime(*s)
}

// toStatus lower-cases an API status into a model.Status (GraphQL returns
// upper case, REST lower case).
func toStatus(s string) model.Status {
	return model.Status(enumText(s))
}

// enumText lower-cases a server enum and keeps only [a-z0-9_-], so a hostile
// server cannot smuggle escape sequences through status, state, tier, type or
// failure-reason fields. Real values are snake_case words.
func enumText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			return r
		}
		return -1
	}, s)
}

// shortSHA shortens a commit SHA to eight characters.
func shortSHA(sha string) string {
	sha = strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'f' {
			return r
		}
		return -1
	}, strings.ToLower(sha))
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// trailingHelpLink matches the " <a href=...>How do I fix it?</a>" GitLab
// appends to some job failure messages, case-insensitively and with an
// optional trailing period. Link text with nested tags is not matched: GitLab
// emits plain text, and [^<]* keeps the match to the last link only.
var trailingHelpLink = regexp.MustCompile(`(?i)\s*<a\s[^>]*>[^<]*</a>[.\s]*$`)

// cleanFailureMessage removes one trailing HTML help link, and the space
// before it, from a job failure message. A link anywhere else is left alone.
// The message is sanitised first, so escape sequences cannot hide the link.
func cleanFailureMessage(s string) string {
	return trailingHelpLink.ReplaceAllString(textsafe.Text(s), "")
}

// failureMessagePtr returns the cleaned message, keeping nil as nil.
func failureMessagePtr(s *string) *string {
	if s == nil {
		return nil
	}
	c := cleanFailureMessage(*s)
	return &c
}

// sanitizeAll returns a copy of in with every element passed through
// textsafe.Text.
func sanitizeAll(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = textsafe.Text(v)
	}
	return out
}
