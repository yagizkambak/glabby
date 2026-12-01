// Package frame renders rounded bordered boxes and wrapped paragraphs shared
// by the modal and form components.
package frame

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Box renders rows inside a rounded border of total width boxW with horizontal
// inner padding padX.
func Box(rows []string, boxW, padX int) string {
	inner := boxW - 2
	contentW := inner - 2*padX
	margin := strings.Repeat(" ", padX)
	b := theme.Border

	lines := make([]string, 0, len(rows)+2)
	lines = append(lines, b.Render("╭"+strings.Repeat("─", inner)+"╮"))
	for _, r := range rows {
		fitted := ansi.Truncate(r, contentW, "…")
		pad := max(contentW-ansi.StringWidth(fitted), 0)
		lines = append(lines, b.Render("│")+margin+fitted+strings.Repeat(" ", pad)+margin+b.Render("│"))
	}
	lines = append(lines, b.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return strings.Join(lines, "\n")
}

// Wrap splits s into lines of at most maxW display cells, preserving blank
// lines and truncating single words wider than maxW with an ellipsis.
func Wrap(s string, maxW int) []string {
	if maxW <= 0 {
		return nil
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		if strings.TrimSpace(para) == "" {
			out = append(out, "")
			continue
		}
		out = wrapPara(out, para, maxW)
	}
	return out
}

// wrapPara greedily wraps one non-blank paragraph onto out.
func wrapPara(out []string, para string, maxW int) []string {
	cur := ""
	for _, w := range strings.Fields(para) {
		switch {
		case ansi.StringWidth(w) > maxW:
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			out = append(out, ansi.Truncate(w, maxW, "…"))
		case cur == "":
			cur = w
		case ansi.StringWidth(cur)+1+ansi.StringWidth(w) <= maxW:
			cur += " " + w
		default:
			out = append(out, cur)
			cur = w
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
