// Package about is the :about (:ab) module: what the application is, which
// version runs, and which server and account it talks to. One GraphQL request
// when it opens; nothing is polled and nothing leaves the terminal.
package about

import (
	"cmp"
	"context"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/experiments"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// requestTimeout bounds the one request the screen makes.
const requestTimeout = 15 * time.Second

// loadState is where the server request stands.
type loadState int

const (
	loading loadState = iota
	loaded
	failed
)

// Module is the palette entry for the about view.
func Module() ui.Module {
	return ui.Module{
		Name: "about", Alias: "ab", Description: "version, session, links",
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

// serverInfoMsg is the answer to the one request. seq covers a repeated Init
// of the same view; ctx fences off an answer of another context. Reopening the
// screen makes a new view, which the shell's view ownership already fences.
type serverInfoMsg struct {
	seq  int
	ctx  string
	info model.ServerInfo
	err  error
}

// View is the about screen.
type View struct {
	deps ui.Deps
	now  func() time.Time
	// getenv and profile are what the diagnostics read from the machine.
	getenv  func(string) string
	profile func() termenv.Profile
	links   []app.Link
	build   build
	banner  []string

	termW, termH int
	frame        int
	state        loadState
	seq          int
	info         model.ServerInfo
	sel          int
	// next is the melody the hidden key plays next. It is the process-wide one
	// from Deps when there is one, so reopening the screen keeps the order.
	next         *ui.CelebrateKind
	playingUntil time.Time
}

var _ ui.View = (*View)(nil)

func newView(d ui.Deps, now func() time.Time) *View {
	return &View{
		deps: d, now: now, links: app.Links(), build: thisBuild(), banner: app.Banner(),
		getenv: os.Getenv, next: cmp.Or(d.MelodyNext, new(ui.CelebrateKind)),
		profile: lipgloss.ColorProfile,
	}
}

// Init starts the one request.
func (v *View) Init() tea.Cmd {
	v.seq++
	v.state = loading
	c := v.deps.Client
	if c == nil {
		v.state = failed
		return nil
	}
	seq, name := v.seq, v.deps.Context.Name
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		info, err := c.ServerInfo(ctx)
		return serverInfoMsg{seq: seq, ctx: name, info: info, err: err}
	}
}

// Title is the crumb label.
func (v *View) Title() string { return "about" }

// Subscriptions is nil: the screen asks once and never polls.
func (v *View) Subscriptions() []poller.Job { return nil }

// Hints lists the keys for the hints bar. The hidden key is not among them.
func (v *View) Hints() []ui.Hint {
	return []ui.Hint{
		{Key: "j/k", Label: "links", Prio: 3},
		{Key: "enter", Label: "copy link", Prio: 2},
		{Key: "y", Label: "copy diagnostics", Prio: 4},
	}
}

// Update handles the answer, the shell's size and tick, and the keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case serverInfoMsg:
		v.onInfo(m)
	case ui.ResizeMsg:
		v.termW, v.termH = ui.TerminalSize(m)
	case ui.TickMsg:
		v.frame = m.Frame
	case tea.KeyMsg:
		return v, v.onKey(m)
	}
	return v, nil
}

func (v *View) onInfo(m serverInfoMsg) {
	if m.seq != v.seq || m.ctx != v.deps.Context.Name {
		return
	}
	if m.err != nil {
		v.state = failed
		return
	}
	v.state, v.info = loaded, m.info
}

func (v *View) onKey(m tea.KeyMsg) tea.Cmd {
	switch k := m.String(); k {
	case "j", "k", "up", "down":
		cur := listview.Cursor{Sel: v.sel}
		cur.Move(k, len(v.links), 0)
		v.sel = cur.Sel
	case "enter":
		return ui.CopyAction(telemetry.ActionCopyText, v.deps.Clipboard, v.links[v.sel].URL, "copied link")
	case "y":
		return ui.CopyAction(telemetry.ActionCopyText, v.deps.Clipboard, v.diag().text(), "copied diagnostics")
	case "m":
		v.melodyKey()
	}
	return nil
}

// melodyKey plays the next melody of the celebrate experiment. It does
// nothing without the experiment or a player, and while the last melody
// still plays, so the two never overlap and the order never skips. A player
// that answers (0, false) is busy (a celebration of the shell, or another
// opening of this screen): nothing started, so nothing advances or is held.
func (v *View) melodyKey() {
	c := v.deps.Celebrator
	if c == nil || !v.deps.Experiment(experiments.Celebrate) || v.now().Before(v.playingUntil) {
		return
	}
	kind := *v.next
	d, _ := c.Play(kind)
	if d <= 0 {
		return
	}
	v.playingUntil = v.now().Add(d)
	*v.next = ui.CelebrateDecember
	if kind == ui.CelebrateDecember {
		*v.next = ui.CelebrateProduction
	}
}

// diag gathers what the diagnostics read.
func (v *View) diag() diag {
	return diag{
		build: v.build, info: v.visibleInfo(),
		scope: v.deps.TokenScope, source: v.deps.TokenSource,
		width: v.termW, height: v.termH, term: v.getenv("TERM"),
		profile: v.profile(), theme: theme.Current(),
	}
}

// visibleInfo is the server's answer once it has arrived, else nothing.
func (v *View) visibleInfo() model.ServerInfo {
	if v.state != loaded {
		return model.ServerInfo{}
	}
	return v.info
}
