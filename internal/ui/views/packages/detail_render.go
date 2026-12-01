package packages

import (
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/install"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/cmdline"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/kvbox"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/filedialog"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	// sideBySideMin is the width from which versions and files stand side by side.
	sideBySideMin = 100
	versionsWidth = 40
	// versionCol and agoCol are the columns of the versions box.
	versionCol = 16
	agoCol     = 4
	sizeCol    = 10
	sumCol     = 12
	// installChrome is the install box besides its command: two borders, the
	// chips, a blank row, the note row and the actions.
	installChrome = 6
	minCmdLines   = 2
	maxCmdLines   = 4
	// capLabel is shown in a box title instead of a count when the server holds more.
	capLabel = "100+"
)

// Summary implements ui.Summarizer: the type, and the age of the load.
func (v *Detail) Summary(width int) string {
	typ := theme.Dim.Render(textfmt.OrDash(v.row.Type) + " · ")
	var out string
	switch {
	case v.loading || !v.loaded && v.err == nil:
		out = theme.Accent.Render(theme.StatusIcon(model.StatusRunning, v.frame)) + theme.Dim.Render(" loading")
	case v.err != nil:
		out = typ + theme.Warn.Render("stale")
	default:
		out = typ + theme.Dim.Render("loaded "+textfmt.AgoSeconds(v.now(), v.loadedAt, none))
	}
	return ansi.Truncate(out, max(width, 0), "")
}

// View draws the versions and files boxes over the install box, or the dialog over all.
func (v *Detail) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	cmd, note := v.command(max(width-4, 0))
	instH := min(installChrome+max(len(cmd), minCmdLines), height/2)
	if instH < 2 {
		instH = 0
	}
	topH := height - instH
	lines := v.topBoxes(width, topH)
	if instH > 0 {
		lines = append(lines, v.installBox(width, instH, cmd, note)...)
	}
	out := strings.Join(lines[:min(len(lines), height)], "\n")
	if v.dl.Active() {
		return ui.Overlay(out, v.dl.View(width), width, height)
	}
	return out
}

// topBoxes is the versions box and the files box, side by side or stacked.
func (v *Detail) topBoxes(width, h int) []string {
	if width >= sideBySideMin {
		left := v.versionsBox(versionsWidth, h)
		right := v.filesBox(width-versionsWidth-1, h)
		out := make([]string, 0, h)
		for i := range min(len(left), len(right)) {
			out = append(out, left[i]+" "+right[i])
		}
		return out
	}
	hv := h / 2
	return append(v.versionsBox(width, hv), v.filesBox(width, h-hv)...)
}

func (v *Detail) border(f focus) lipgloss.Style {
	if v.focus == f {
		return theme.Accent
	}
	return theme.Border
}

func boxTitle(name string, count string) string {
	t := lipgloss.NewStyle().Bold(true).Render(name)
	if count != "" {
		t += " " + theme.Dim.Render(count)
	}
	return t
}

func (v *Detail) versionsBox(w, h int) []string {
	count := fmt.Sprint(len(v.versions))
	if v.moreVersions {
		count = capLabel
	}
	body := []string{theme.Dim.Render("  " + textfmt.Fit("VERSION", versionCol) + " PUBLISHED")}
	body = append(body, listview.Body(listview.Spec{
		Loaded: true, Total: len(v.versions), N: len(v.versions), Rows: max(h-3, 0), Sel: v.curV.Sel,
		Row: func(i int, sel bool) string { return v.versionRow(v.versions[i], sel) },
	}, max(w-4, 0))...)
	return kvbox.BoxStyled(boxTitle("versions", count), body, w, h, v.border(focusVersions))
}

func (v *Detail) versionRow(ver model.PackageVersion, selected bool) string {
	bg, _ := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())
	ago := textfmt.Ago(v.now(), ver.CreatedAt, none, false)
	row := listview.Marker(selected) +
		plain.Bold(selected).Render(textfmt.FitEllipsis(textsafe.Text(ver.Version), versionCol)) + plain.Render(" ") +
		bg(theme.Dim).Render(textfmt.Fit(ago, agoCol))
	if tags := v.tagsOf(ver); tags != "" {
		row += plain.Render("  ") + bg(theme.Accent2).Render(tags)
	}
	return row
}

// tagsOf are the tags of a version whose package is known.
func (v *Detail) tagsOf(ver model.PackageVersion) string {
	p := v.row.Tags
	if e, ok := v.cache[ver.ID]; ok {
		p = e.pkg.Tags
	} else if ver.ID != v.row.ID {
		p = nil
	}
	return textsafe.Text(strings.Join(p, ", "))
}

func (v *Detail) filesBox(w, h int) []string {
	e, ok := v.shown()
	count := ""
	if ok {
		count = fmt.Sprint(len(e.files))
		if e.moreFiles {
			count = capLabel
		}
	}
	inner := max(w-4, 0)
	var body []string
	switch err := v.failed[v.shownID()]; {
	case err != nil && !ok: // a failed reload keeps the rows it could not replace
		body = []string{theme.Warn.Render(ansi.Truncate("⚠ "+ui.ErrText(err), inner, "…"))}
	case !ok:
		body = []string{theme.Dim.Render("loading files…")}
	case len(e.files) == 0:
		body = []string{theme.Dim.Render("no files")}
	default:
		nameW := max(inner-listview.MarkerWidth-1-sizeCol-2-sumCol, 1)
		body = []string{theme.Dim.Render(strings.Repeat(" ", listview.MarkerWidth) + textfmt.Fit("FILE", nameW) + " " +
			textfmt.FitRightEllipsis("SIZE", sizeCol) + "  SHA-256")}
		body = append(body, listview.Body(listview.Spec{
			Loaded: true, Total: len(e.files), N: len(e.files), Rows: max(h-3, 0), Sel: v.curF.Sel,
			Row: func(i int, sel bool) string { return fileRow(e.files[i], sel, nameW) },
		}, inner)...)
	}
	return kvbox.BoxStyled(boxTitle("files", count), body, w, h, v.border(focusFiles))
}

func fileRow(f model.PackageFile, selected bool, nameW int) string {
	bg, _ := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())
	sum := filedialog.SumNote(f.SHA256)
	return listview.Marker(selected) +
		plain.Bold(selected).Render(textfmt.FitEllipsis(textsafe.Text(f.Name), nameW)) + plain.Render(" ") +
		plain.Render(textfmt.FitRightEllipsis(textfmt.Bytes(max(f.Size, 0)), sizeCol)) + plain.Render("  ") +
		bg(theme.Dim).Render(sum)
}

// command is the shown form wrapped to inner columns, or the reason there is
// none, with the form's note.
func (v *Detail) command(inner int) (lines []string, note string) {
	forms, err := v.forms()
	switch {
	case errors.Is(err, install.ErrPickFile):
		return []string{theme.Dim.Render(v.fileState())}, ""
	case err != nil:
		return []string{cmdline.Problem(err, ui.ErrText(err), inner)}, ""
	}
	f := forms[v.formIndex(len(forms))]
	// A shell command is drawn behind "$ "; a snippet behind its target file.
	prefix, indent := theme.OK.Render("$ "), "  "
	if f.Target != "" {
		t := textsafe.Text(f.Target) + "  "
		prefix, indent = theme.Dim.Render(t), strings.Repeat(" ", ansi.StringWidth(t))
	}
	pw := ansi.StringWidth(indent)
	for _, text := range strings.Split(f.Text, "\n") {
		for _, l := range wrapCommand(textsafe.Text(text), max(inner-pw, 1)) {
			lines = append(lines, prefix+l)
			prefix = indent
		}
	}
	if len(lines) > maxCmdLines {
		lines = append(lines[:maxCmdLines-1], ansi.Truncate(lines[maxCmdLines-1], max(inner-1, 0), "")+"…")
	}
	return lines, f.Note
}

func (v *Detail) chips() string {
	forms, err := v.forms()
	if err != nil {
		return ""
	}
	cur := v.formIndex(len(forms))
	out := make([]string, len(forms))
	for i, f := range forms {
		style := theme.Dim
		if i == cur {
			style = theme.Accent.Bold(true).Background(theme.ColorSelected)
		}
		out[i] = style.Render(" " + textsafe.Text(f.Label) + " ")
	}
	return strings.Join(out, " ")
}

func (v *Detail) installBox(w, h int, cmd []string, note string) []string {
	head := []string{v.chips(), ""}
	for range max(minCmdLines-len(cmd), 0) {
		cmd = append(cmd, "")
	}
	if note != "" {
		note = theme.Dim.Render(textsafe.Text(note))
	}
	tail := []string{note, v.actions()}
	// The height cap cuts the command first, then the actions; the note row
	// is the dependency-confusion guard and stays.
	if room := h - 2; len(head)+len(cmd)+len(tail) > room {
		cmd = cmd[:max(min(len(cmd), room-len(head)-len(tail)), 0)]
		for len(head)+len(cmd)+len(tail) > room && len(tail) > 1 {
			tail = tail[:len(tail)-1]
		}
		if len(head)+len(tail) > room && note != "" {
			head = head[:max(room-len(tail), 0)]
		}
	}
	body := append(append(head, cmd...), tail...)
	return kvbox.Box(boxTitle("install", ""), body, w, h)
}

// actions is the key row of the install box.
func (v *Detail) actions() string {
	pairs := [][2]string{{"y", "copy"}}
	if forms, _ := v.forms(); len(forms) > 1 {
		pairs = append(pairs, [2]string{"h/l", "form"})
	}
	pairs = append(pairs, [2]string{"d", "download"})
	if t := v.shownPackage().Type; t == "generic" || t == "helm" {
		pairs = append(pairs, [2]string{"tab", "pick the file"})
	}
	return kvbox.Actions(pairs...)
}

// wrapCommand cuts text into lines of at most w cells, after a "/" or a space
// when that is in the second half of the line, else hard. A command is
// ASCII (install validated it), so a rune is a cell.
func wrapCommand(text string, w int) []string {
	rs := []rune(text)
	var out []string
	for len(rs) > w {
		cut := w
		for i := w; i > w/2; i-- {
			if rs[i-1] == '/' || rs[i-1] == ' ' {
				cut = i
				break
			}
		}
		out = append(out, string(rs[:cut]))
		rs = rs[cut:]
	}
	return append(out, string(rs))
}
