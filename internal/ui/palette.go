package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Match returns modules whose Name contains q or whose Alias starts with q,
// preserving order. An empty q matches everything.
func Match(q string, mods []Module) []Module {
	q = strings.ToLower(strings.TrimSpace(q))
	out := []Module{}
	for _, m := range mods {
		if q == "" || strings.Contains(strings.ToLower(m.Name), q) ||
			strings.HasPrefix(strings.ToLower(m.Alias), q) {
			out = append(out, m)
		}
	}
	return out
}

// builtinCommands are the palette entries that are not modules.
func builtinCommands() []Command {
	return []Command{
		{Name: "quit", Alias: "q", Description: "Quit", Run: func(*Shell) tea.Cmd { return tea.Quit }},
	}
}

// MatchCommands returns commands whose Name contains q or whose Alias starts
// with q, preserving order. An empty q matches everything.
func MatchCommands(q string, cmds []Command) []Command {
	q = strings.ToLower(strings.TrimSpace(q))
	out := []Command{}
	for _, c := range cmds {
		if q == "" || strings.Contains(strings.ToLower(c.Name), q) ||
			strings.HasPrefix(strings.ToLower(c.Alias), q) {
			out = append(out, c)
		}
	}
	return out
}

// exactCommand finds a command whose name or alias equals q.
func exactCommand(q string, cmds []Command) *Command {
	q = strings.ToLower(strings.TrimSpace(q))
	for i := range cmds {
		if q != "" && (strings.ToLower(cmds[i].Name) == q || strings.ToLower(cmds[i].Alias) == q) {
			return &cmds[i]
		}
	}
	return nil
}

// box draws lines inside a rounded border of the given outer width.
func box(lines []string, width int) []string {
	inner := width - 2
	b := theme.Border
	out := []string{b.Render("╭" + strings.Repeat("─", inner) + "╮")}
	for _, l := range lines {
		l = ansi.Truncate(l, inner, "")
		pad := inner - ansi.StringWidth(l)
		out = append(out, b.Render("│")+l+strings.Repeat(" ", pad)+b.Render("│"))
	}
	return append(out, b.Render("╰"+strings.Repeat("─", inner)+"╯"))
}

// renderPalette returns the input box plus the match list box.
func renderPalette(query, errText string, mods []Module, cmds []Command, width int) []string {
	lines := box([]string{theme.Accent.Render(" :") + textsafe.Text(query) + theme.Accent.Render("█")}, width)
	matches := Match(query, mods)
	var rows []string
	for i, m := range matches {
		row := " :" + padTo(m.Name, 18) + padTo(m.Alias, 6) + m.Description
		row = ansi.Truncate(row, width-2, "")
		row += strings.Repeat(" ", max(0, width-2-ansi.StringWidth(row)))
		if i == 0 && query != "" && exactCommand(query, cmds) == nil {
			row = theme.Selected.Render(row)
		}
		rows = append(rows, row)
	}
	for _, c := range MatchCommands(query, cmds) {
		row := " :" + padTo(c.Name, 18) + padTo(c.Alias, 6) + c.Description
		row = ansi.Truncate(row, width-2, "")
		row += strings.Repeat(" ", max(0, width-2-ansi.StringWidth(row)))
		if ex := exactCommand(query, cmds); ex != nil && ex.Name == c.Name {
			row = theme.Selected.Render(row)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		rows = []string{theme.Dim.Render(" no match")}
	}
	if errText != "" {
		rows = []string{theme.Accent.Render(" " + errText)}
	}
	return append(lines, box(rows, width)...)
}

func padTo(s string, n int) string {
	if w := ansi.StringWidth(s); w < n {
		return s + strings.Repeat(" ", n-w)
	}
	return s + " "
}
