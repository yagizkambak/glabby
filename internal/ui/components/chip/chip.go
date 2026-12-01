// Package chip renders the key/value filter chips shown above lists.
package chip

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Render draws " key " on the selected background followed by the value,
// which is highlighted when active (a filter is set).
func Render(key, val string, active bool) string {
	kPart := theme.Dim.Background(theme.ColorSelected).Render(" " + key + " ")
	vStyle := lipgloss.NewStyle().Background(theme.ColorSelected)
	if active {
		vStyle = theme.Accent.Bold(true).Background(theme.ColorSelected)
	}
	return kPart + vStyle.Render(textsafe.Text(val)+" ")
}

// Scope is the scope chip of a project/group list: "scope project", or
// "scope group <path>" highlighted.
func Scope(group bool, path string) string {
	if group {
		return Render("scope", "group "+textsafe.Text(path), true)
	}
	return Render("scope", "project", false)
}

// Line is the filter line: chips side by side, and when width is above
// legendMin and there is a legend, the legend on the right.
func Line(chips []string, legend string, width, legendMin int) string {
	left := strings.Join(chips, "  ")
	if legend == "" || width <= legendMin {
		return textfmt.JoinLR(left, "", width)
	}
	return textfmt.JoinLR(left, legend, width)
}

// Legend is the key hints of a filter line: each key accented, its label dim,
// two spaces between pairs.
func Legend(pairs ...[2]string) string {
	var b strings.Builder
	for i, p := range pairs {
		label := " " + p[1]
		if i < len(pairs)-1 {
			label += "  "
		}
		b.WriteString(theme.Accent.Render(p[0]) + theme.Dim.Render(label))
	}
	return b.String()
}
