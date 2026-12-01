// Package cmdline renders the one-line command row of a detail box: "$ cmd"
// with an optional note, or the reason there is no command. A leaf package,
// like the other components.
package cmdline

import (
	"errors"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/install"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Line is "$ text" on one line, cut with an ellipsis at room cells. Newlines
// in text become two spaces (a two-line form must fit one row). note follows
// dimmed and has priority over the text: see Form.
func Line(text, note string, room int) string {
	return Form(install.Form{Text: text, Note: note}, room)
}

// Form draws f on one row of room cells: "$ text" for a shell command, the
// dim target file and the text for a snippet, then the dim note. The note
// wins over the text. When both do not fit the text is cut with "…" and the
// note stays; when not even "…" and the note fit, the note is cut last.
func Form(f install.Form, room int) string {
	prefix := theme.OK.Render("$ ")
	if f.Target != "" {
		prefix = theme.Dim.Render(textsafe.Text(f.Target) + "  ")
	}
	text := textsafe.Text(strings.ReplaceAll(f.Text, "\n", "  "))
	note := ""
	if n := textsafe.Text(f.Note); strings.TrimSpace(n) != "" {
		note = "  " + n
	}
	room = max(room, 0)
	free := room - ansi.StringWidth(prefix) - ansi.StringWidth(note)
	switch {
	case note == "" || free >= ansi.StringWidth(text):
		return ansi.Truncate(prefix+text+theme.Dim.Render(note), room, "…")
	case free >= 1:
		return prefix + ansi.Truncate(text, free, "…") + theme.Dim.Render(note)
	}
	return ansi.Truncate(prefix+"…"+theme.Dim.Render(note), room, "…")
}

// Problem is why there is no command: a warning for an unsafe name, else
// errText dimmed and cut at inner cells. It is "" for a nil err.
func Problem(err error, errText string, inner int) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, install.ErrUnsafe):
		return theme.Warn.Render("⚠ " + install.ErrUnsafe.Error())
	}
	return theme.Dim.Render(ansi.Truncate(textsafe.Text(errText), max(inner, 0), "…"))
}
