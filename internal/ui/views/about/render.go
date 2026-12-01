package about

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/fsutil"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/kvbox"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	// boxLines is a box: two borders and four rows.
	boxLines = 6
	// wideMin is the width from which the boxes sit two by two.
	wideMin = 100
	// colGap is the column between two boxes of a row.
	colGap = 1
	// frameCols is what a box's borders and padding take from its width.
	frameCols = 4
	// linkLabel is the width of a link's label column, marker excluded.
	linkLabel = 11
	// maxName bounds a user name drawn in the session box.
	maxName = 64
	// themeGap separates "theme <name>" from the role words.
	themeGap = "   "
	// bannerGap separates the banner from the tagline, which sits on row taglineRow.
	bannerGap, taglineRow = 4, 4
)

// View draws the screen in width×height, never larger.
func (v *View) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := v.compose(width, height)
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, width, "")
	}
	return strings.Join(lines, "\n")
}

// compose picks what fits. The heading (the banner of the app's name when every
// box fits beside it, else the badge line) always stays. Boxes are dropped from the
// bottom whole (files first, then diagnostics, then links, ...), so the
// boxes that stay are the most useful ones. What is left over is spent in a
// fixed order: the blank line above the badge, the one below it, then the
// theme line with the blank before it; they go in the opposite order.
func (v *View) compose(width, height int) []string {
	units := v.units(width)
	n := 0
	if width >= kvbox.MinWidth {
		n = min(len(units), max(height-1, 0)/boxLines)
	}
	slack := height - 1 - n*boxLines // the badge takes one line
	head := []string{v.badge()}
	if b := v.bannerLines(width); n == len(units) && len(b) > 1 && slack >= len(b)-1 {
		head, slack = b, slack-(len(b)-1)
	}
	var out []string
	if slack >= 1 {
		out = append(out, "")
		slack--
	}
	out = append(out, head...)
	if slack >= 1 {
		out = append(out, "")
		slack--
	}
	for _, u := range units[:n] {
		out = append(out, u...)
	}
	if slack >= 2 && n == len(units) {
		out = append(out, "", v.themeLine())
	}
	return out
}

// badge is the app name in the top bar's badge, then the tagline.
func (v *View) badge() string {
	return " " + theme.Badge.Render(" "+app.Name+" ") + "  " + app.Tagline
}

// bannerLines is the banner with the tagline beside it, or nil when the name
// has no banner or the width has no room for both.
func (v *View) bannerLines(width int) []string {
	w := 0
	for _, l := range v.banner {
		w = max(w, ansi.StringWidth(l))
	}
	if w == 0 || width < 1+w+bannerGap+ansi.StringWidth(app.Tagline) {
		return nil
	}
	out := make([]string, len(v.banner))
	for i, l := range v.banner {
		out[i] = " " + theme.Accent.Render(l)
	}
	row := min(taglineRow, len(out)-1)
	pad := strings.Repeat(" ", w-ansi.StringWidth(v.banner[row])+bannerGap)
	out[row] += pad + app.Tagline
	return out
}

// themeLine names the theme and shows each colour role in its own colour.
func (v *View) themeLine() string {
	fg := func(c lipgloss.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }
	words := []string{
		theme.Accent.Render("Accent"), theme.Accent2.Render("Accent2"), theme.Info.Render("Info"),
		theme.OK.Render("OK"), fg(theme.ColorFail).Render("Fail"), fg(theme.ColorRunning).Render("Running"),
		fg(theme.ColorPending).Render("Pending"), theme.Dim.Render("Dim"),
	}
	return " " + theme.Dim.Render("theme "+themeName(theme.Current())) + themeGap + strings.Join(words, " ")
}

// units are the boxes as six-line blocks in drop-last-first order: two by two
// on a wide terminal, stacked on a narrow one.
func (v *View) units(width int) [][]string {
	if width < wideMin {
		return [][]string{
			v.application(width), v.session(width), v.linksBox(width), v.diagBox(width), v.files(width),
		}
	}
	left := (width - colGap) / 2
	right := width - colGap - left
	return [][]string{
		sideBySide(v.application(left), v.session(right)),
		sideBySide(v.files(left), v.linksBox(right)),
		v.diagBox(width),
	}
}

func sideBySide(l, r []string) []string {
	out := make([]string, len(l))
	for i := range l {
		out[i] = l[i] + strings.Repeat(" ", colGap) + r[i]
	}
	return out
}

// box draws a titled box of boxLines lines.
func box(title string, rows []string, width int) []string {
	return kvbox.Box(lipgloss.NewStyle().Bold(true).Render(title), rows, width, boxLines)
}

// room is the width of a row's value inside a box of the given width.
func room(width int) int { return max(width-frameCols-kvbox.KeyWidth, 0) }

// cut shortens s to w cells with an ellipsis.
func cut(s string, w int) string { return ansi.Truncate(s, w, "…") }

func (v *View) application(width int) []string {
	version := lipgloss.NewStyle().Bold(true).Render(textsafe.Text(v.build.version))
	if c := shownCommit(v.build.version, v.build.commit); c != "" {
		version += "  " + theme.Dim.Render("commit "+c)
	}
	return box("application", []string{
		kvbox.Row("version", version),
		kvbox.Row("built with", cut(v.build.goVersion+"  "+v.build.goos+"/"+v.build.goarch, room(width))),
		kvbox.Row("license", app.License),
		kvbox.Row("copyright", cut(app.Copyright, room(width))),
	}, width)
}

func (v *View) session(width int) []string {
	return box("session", []string{
		kvbox.Row("context", theme.Accent2.Render(cut(textsafe.Ident(v.deps.Context.Name), room(width)))),
		kvbox.Row("server", v.server(room(width))),
		kvbox.Row("user", v.user(room(width))),
		kvbox.Row("token", v.token(room(width))),
	}, width)
}

// minHost is the least of the host that is kept when the row is tight.
const minHost = 8

// server is the host, then the version and edition once they are known. When
// the row is tight the host is cut, never the tail.
func (v *View) server(w int) string {
	var tail string
	switch ver := edition(v.visibleInfo(), true); {
	case v.state == loading:
		tail = lipgloss.NewStyle().Foreground(theme.ColorRunning).Render(theme.StatusIcon("running", v.frame) + " loading")
	case v.state == failed || ver == "":
		tail = theme.Dim.Render(none)
	default:
		tail = theme.Dim.Render(ver)
	}
	host := cut(textsafe.Text(config.NormalizeHost(v.deps.Context.Host)), max(w-ansi.StringWidth(tail)-2, minHost))
	return host + "  " + tail
}

func (v *View) user(w int) string {
	name := textsafe.Ident(v.visibleInfo().Username)
	if name == "" {
		return theme.Dim.Render(none)
	}
	return cut("@"+name, min(w, maxName))
}

// token is where the token came from and what it may do; the value is never
// known here. When the row is tight the gaps shrink, then the note goes.
func (v *View) token(w int) string {
	note := "read only"
	if v.deps.CanWrite {
		note = "read and write"
	}
	src := allowed(v.deps.TokenSource, sources, none)
	scope := theme.Dim.Render("scopes unknown")
	switch allowed(v.deps.TokenScope, scopes, "") {
	case "api":
		scope = theme.OK.Render("api")
	case "read_api":
		scope = lipgloss.NewStyle().Foreground(theme.ColorPending).Render("read_api")
	}
	dim := theme.Dim.Render(note)
	var s string
	for _, gap := range [][2]string{{"   ", "  "}, {"  ", "  "}, {"  ", " "}} {
		if s = src + gap[0] + scope + gap[1] + dim; ansi.StringWidth(s) <= w {
			return s
		}
	}
	return src + "   " + scope
}

func (v *View) files(width int) []string {
	w := room(width)
	path := func(p string) string { return cut(textsafe.Text(fsutil.Tilde(p)), w) }
	debug := theme.Dim.Render("off")
	if v.deps.DebugLog != "" {
		debug = path(v.deps.DebugLog)
	}
	downloads := theme.Dim.Render(none)
	if v.deps.Downloads != nil {
		downloads = path(v.deps.Downloads.Dir())
	}
	cfg := theme.Dim.Render(none)
	if v.deps.ConfigPath != "" {
		cfg = path(v.deps.ConfigPath)
	}
	return box("files", []string{
		kvbox.Row("config", cfg),
		kvbox.Row("downloads", downloads),
		kvbox.Row("debug log", debug),
	}, width)
}

func (v *View) linksBox(width int) []string {
	inner := width - frameCols
	rows := make([]string, len(v.links))
	for i, l := range v.links {
		rows[i] = v.linkRow(l, i == v.sel, inner)
	}
	return box("links", rows, width)
}

// linkRow is one link: marker, label, URL; the selected row is drawn on the
// selection background to the full inner width.
func (v *View) linkRow(l app.Link, selected bool, inner int) string {
	bg, _ := listview.RowStyle(selected)
	label := bg(theme.Dim)
	if selected {
		label = bg(lipgloss.NewStyle().Bold(true))
	}
	url := shorten(l.URL, inner-listview.MarkerWidth-linkLabel)
	row := listview.Marker(selected) + label.Render(ansi.Truncate(l.Label+strings.Repeat(" ", linkLabel), linkLabel, "")) +
		bg(theme.Info).Render(url)
	if pad := inner - ansi.StringWidth(row); pad > 0 {
		row += bg(lipgloss.NewStyle()).Render(strings.Repeat(" ", pad))
	}
	return row
}

// shorten fits url into w cells. The tail ("/-/issues") is what tells links
// apart, so it goes last: first the group path becomes "…"
// (https://gitlab.com/…/project/-/issues), then the project as well
// (https://gitlab.com/…/-/issues), and only then the end is cut.
func shorten(url string, w int) string {
	if ansi.StringWidth(url) <= w {
		return url
	}
	short := elideGroup(url)
	if ansi.StringWidth(short) <= w {
		return short
	}
	if bare := elideProject(url); bare != "" && ansi.StringWidth(bare) <= w {
		return bare
	}
	return cut(short, w)
}

// split cuts url into scheme://host, the path before "/-/" and the tail from "/-/".
func split(url string) (origin string, segs []string, tail string, ok bool) {
	head, rest, _ := strings.Cut(url, "/-/")
	if rest != "" {
		tail = "/-/" + rest
	}
	scheme, hp, found := strings.Cut(head, "://")
	if !found {
		return "", nil, "", false
	}
	host, path, _ := strings.Cut(hp, "/")
	return scheme + "://" + host, strings.Split(path, "/"), tail, true
}

// elideGroup replaces the path between the host and the project by "…".
func elideGroup(url string) string {
	origin, segs, tail, ok := split(url)
	if !ok || len(segs) < 2 {
		return url
	}
	return origin + "/…/" + segs[len(segs)-1] + tail
}

// elideProject replaces the whole project path by "…"; "" when there is no tail to keep.
func elideProject(url string) string {
	origin, _, tail, ok := split(url)
	if !ok || tail == "" {
		return ""
	}
	return origin + "/…" + tail
}

func (v *View) diagBox(width int) []string {
	rows := strings.Split(v.diag().text(), "\n")
	rows = append(rows, kvbox.Actions([2]string{"y", "copy diagnostics"}))
	return box("diagnostics", rows, width)
}
