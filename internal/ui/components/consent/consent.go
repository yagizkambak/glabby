// Package consent is the first-run telemetry question: a modal that asks once
// and defaults to "no". It does no I/O; the shell saves the answer.
package consent

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/internal/frame"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Width is the modal's width on a wide enough terminal.
const Width = 72

// Result is the outcome of a message.
type Result int

// Outcomes of Update.
const (
	None Result = iota
	Yes
	No
)

// Modal is the question. "no" is the highlighted answer and the only way to
// say yes is the key y. Its one piece of state is the hint shown after an
// answer key was ignored; it never changes what answers.
type Modal struct{ hint string }

// New returns the question.
func New() *Modal { return &Modal{} }

// Update answers: y is the only yes; n, esc and enter are no. Nothing else
// answers, so a stray or held key cannot opt in. Whether a key is deliberate
// at all (not queued, not held) is the shell's job.
func (m *Modal) Update(msg tea.Msg) Result {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return None
	}
	switch k.String() {
	case "y":
		return Yes
	case "n", "N", "esc", "enter":
		return No
	}
	return None
}

// Ignored records that msg was a key the shell swallowed. For y, n and esc,
// which would have answered (too early, or the keyboard was not quiet), it
// shows a fixed hint and reports true; any other key clears the hint.
// Messages that are not keys leave it as it is.
func (m *Modal) Ignored(msg tea.Msg) bool {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return false
	}
	switch s := k.String(); s {
	case "y", "n", "esc":
		m.hint = "wait a second, then press " + s
		return true
	}
	m.hint = ""
	return false
}

// ClearHint removes the hint, for when the question was not on screen.
func (m *Modal) ClearHint() { m.hint = "" }

const (
	title = "help improve "
	intro = "Send anonymous usage counts once a day. Off unless you say yes."
)

// The full lines, used as they are when they fit.
var (
	sentLines  = []string{"random install id · version · os/arch · daily counts", "of screens opened and actions used · active theme"}
	neverLines = []string{"IP address · tokens · hosts · project, branch, MR or", "job names · logs · usernames · e-mail"}
)

// View renders the box, at most Width wide and never wider than width.
func (m *Modal) View(width int) string {
	boxW := min(width, Width)
	if boxW <= 0 {
		return ""
	}
	if boxW < 6 {
		return ansi.Truncate(title+app.Name+"?", boxW, "")
	}
	cw := boxW - 4
	var rows []string
	rows = append(rows, frame.Wrap(intro, cw)...)
	rows = append(rows, "")
	rows = append(rows, labelled("sent", lipgloss.NewStyle().Foreground(theme.ColorOK).Bold(true), sentLines, cw)...)
	rows = append(rows, labelled("never", lipgloss.NewStyle().Foreground(theme.ColorFail).Bold(true), neverLines, cw)...)
	rows = append(rows, "")
	rows = append(rows, kv("see it", theme.Accent.Render(app.Name+" telemetry show")))
	rows = append(rows, kv("change", "config set-telemetry on|off  ·  DO_NOT_TRACK=1 always wins"))
	rows = append(rows, theme.Dim.Render(m.hint), m.buttons(cw)) // the row above the buttons is empty until a hint
	return box(title+app.Name+"?", rows, boxW)
}

func (m *Modal) buttons(cw int) string {
	no, gap := theme.Badge.Render("[ n  no thanks ]"), "  "
	if lipgloss.ColorProfile() == termenv.Ascii { // no colour: the badge looks like the other button
		no, gap = "> "+no+" <", "    "
	}
	line := no + gap + theme.Dim.Render("[ y  yes, send counts ]")
	pad := max(cw-ansi.StringWidth(line), 0)
	return strings.Repeat(" ", pad) + line
}

// labelled renders "label  text", wrapping under the text. lines is the
// design's own wrapping, kept when the width allows it.
func labelled(label string, st lipgloss.Style, lines []string, cw int) []string {
	const gap = 7
	text := strings.Join(lines, " ")
	if cw-gap >= maxLen(lines) {
		return indent(label, st, lines, gap)
	}
	return indent(label, st, frame.Wrap(text, max(cw-gap, 1)), gap)
}

func indent(label string, st lipgloss.Style, lines []string, gap int) []string {
	out := make([]string, 0, len(lines))
	for i, l := range lines {
		head := strings.Repeat(" ", gap)
		if i == 0 {
			head = st.Render(label) + strings.Repeat(" ", gap-len(label))
		}
		out = append(out, head+l)
	}
	return out
}

// kv renders a dim label and its value on one row; the box truncates it when
// the terminal is narrow.
func kv(label, value string) string {
	return theme.Dim.Render(label) + strings.Repeat(" ", 7-len(label)) + value
}

func maxLen(lines []string) int {
	n := 0
	for _, l := range lines {
		n = max(n, ansi.StringWidth(l))
	}
	return n
}

// box draws rows in a frame whose top edge carries the title.
func box(title string, rows []string, boxW int) string {
	b := theme.Border
	inner := boxW - 2
	head := "─ " + title + " "
	head = ansi.Truncate(head, inner, "")
	lines := []string{b.Render("┌" + head + strings.Repeat("─", max(inner-ansi.StringWidth(head), 0)) + "┐")}
	for _, r := range rows {
		fit := ansi.Truncate(r, inner-2, "…")
		pad := max(inner-2-ansi.StringWidth(fit), 0)
		lines = append(lines, b.Render("│")+" "+fit+strings.Repeat(" ", pad)+" "+b.Render("│"))
	}
	lines = append(lines, b.Render("└"+strings.Repeat("─", inner)+"┘"))
	return strings.Join(lines, "\n")
}

// Overlay puts the modal, centred, over the rows of body (width cells wide).
// It clips to the body's height.
func (m *Modal) Overlay(body []string, width int) []string {
	lines := strings.Split(m.View(width), "\n")
	top := max((len(body)-len(lines))/2, 0)
	for i, l := range lines {
		if top+i >= len(body) {
			break
		}
		pad := max((width-ansi.StringWidth(l))/2, 0)
		body[top+i] = strings.Repeat(" ", pad) + l
	}
	return body
}
