// Package pipeline is the pipeline graph screen: stages or needs layers with
// upstream/downstream navigation.
package pipeline

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/form"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/filedialog"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/joblog"
)

const (
	// detailLines is the height of the detail box when stacked under the timeline.
	detailLines = 10
	// minLowerPanelHeight is the minimum terminal height to show the timeline or log tail panel.
	minLowerPanelHeight = 26
	// dockSideBySideWidth is the minimum width for side-by-side timeline and detail panels.
	dockSideBySideWidth = 140
	// dockTimelinePct is the percentage of terminal width given to the timeline in side-by-side mode.
	dockTimelinePct = 56
	// minTimelineHeight is the minimum height for the timeline panel when stacked.
	minTimelineHeight = 6
	// detailKeyWidth is the column width of key labels in the detail box.
	detailKeyWidth = 12
)

// LoadedMsg carries a fresh graph for one subscription key.
type LoadedMsg struct {
	Key   poller.Key
	Graph model.PipelineGraph
}

// View is the graph screen.
type View struct {
	deps     ui.Deps
	project  string
	iid      int
	graphJob poller.Job

	graph   model.PipelineGraph
	loaded  bool
	last    model.Status // status of the previous load
	needs   bool
	col     int
	row     int
	hOff    int // first visible column (updated while rendering)
	vOff    int // first visible row (updated while rendering)
	tlOff   int // first visible timeline row (updated while rendering)
	placed  bool
	frame   int
	err     error
	columns []column

	tailOpen  bool
	tailCache map[int]*tailEntry
	tailClock uint64 // advances on every tail cache use; tailEntry.used copies it
	tailJob   *poller.Job
	tailJobID int
	// tailOffset is the tail's trace offset; only handleTailMsg advances it.
	tailOffset *atomic.Int64

	pending  modal.Pending
	playForm *form.Model
	playJob  model.Job
	dl       filedialog.Dialog
	now      func() time.Time
}

// New creates the graph view of pipeline iid in project.
func New(d ui.Deps, project string, iid int) ui.View {
	v := &View{deps: d, project: project, iid: iid, now: time.Now}
	key, client := v.key(), d.Client
	v.graphJob = poller.Job{
		Key:      key,
		Interval: d.Context.Poll(),
		Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
			g, err := client.GetPipelineGraph(ctx, project, iid)
			if err != nil {
				return nil, false, err
			}
			return LoadedMsg{Key: key, Graph: g}, allTerminal(g), nil
		},
	}
	return v
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
	_ ui.Summarizer    = (*View)(nil)
)

// Summary implements ui.Summarizer for the shell's crumb line.
func (v *View) Summary(width int) string {
	if width <= 0 || !v.loaded {
		return ""
	}
	p := v.graph.Pipeline
	sep := theme.Border.Render(" · ")
	var parts []string
	if p.Ref != "" {
		parts = append(parts, theme.Accent2.Render(p.Ref))
	}
	if p.SHA != "" {
		parts = append(parts, theme.Dim.Render(p.SHA))
	}
	st := theme.StatusStyle(p.Status).Render(theme.StatusIcon(p.Status, v.frame) + " " + statusLabel(p.Status))
	if p.Duration > 0 {
		st += " " + theme.Dim.Render(textfmt.Short(p.Duration))
	}
	parts = append(parts, st)
	return ansi.Truncate(strings.Join(parts, sep), width, "")
}

// CapturingInput reports whether a confirmation modal or play form is open.
func (v *View) CapturingInput() bool {
	return v.pending.Active() || v.playForm != nil || v.dl.Active()
}

func (v *View) key() poller.Key {
	return poller.Key(fmt.Sprintf("graph:%s:%d", v.project, v.iid))
}

// Init has nothing to do: the poller fetches immediately.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string {
	if v.project == v.deps.Project {
		return fmt.Sprintf("#%d", v.iid)
	}
	return fmt.Sprintf("%s #%d", v.project, v.iid)
}

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	if v.dl.Shown() {
		return v.dl.Hints()
	}
	if v.pending.Active() {
		return []ui.Hint{{Key: "y/enter", Label: "confirm"}, {Key: "n/esc", Label: "cancel"}}
	}
	if v.playForm != nil {
		return []ui.Hint{{Key: "ctrl+a", Label: "+var"}, {Key: "ctrl+s", Label: "play"}, {Key: "esc", Label: "cancel"}}
	}
	ro := !v.deps.CanWrite
	return []ui.Hint{
		{Key: "h/j/k/l", Label: "move"},
		{Key: "enter", Label: "open", Prio: 2},
		{Key: "n", Label: "needs view"},
		{Key: "t", Label: "log tail"},
		filedialog.Hint(v.deps),
		{Key: "f", Label: "next failed"},
		{Key: "u", Label: "upstream"},
		{Key: "r/R", Label: "retry", Disabled: ro, Prio: 1},
		{Key: "c/C", Label: "cancel", Disabled: ro, Prio: 1},
		{Key: "p", Label: "play", Disabled: ro},
	}
}

// Subscriptions returns the graph polling job, plus a second job for the mini
// log tail only while tailOpen is true and the selected job is not cached terminal.
func (v *View) Subscriptions() []poller.Job {
	if v.tailOpen && v.tailJob != nil {
		return []poller.Job{v.graphJob, *v.tailJob}
	}
	return []poller.Job{v.graphJob}
}

func allTerminal(g model.PipelineGraph) bool {
	if !g.Pipeline.Status.Terminal() {
		return false
	}
	for _, r := range g.Downstream {
		if !r.Unavailable && !r.Status.Terminal() {
			return false
		}
	}
	return true
}

// clock is the injected time, or the zero time when the view has no clock.
func (v *View) clock() time.Time {
	if v.now == nil {
		return time.Time{}
	}
	return v.now()
}

func (v *View) rebuild() { v.columns = buildColumns(v.graph, v.needs) }

// current returns the selected cell.
func (v *View) current() (cell, bool) {
	if v.col < 0 || v.col >= len(v.columns) || v.row < 0 || v.row >= len(v.columns[v.col].cells) {
		return cell{}, false
	}
	return v.columns[v.col].cells[v.row], true
}

func (v *View) clamp() {
	v.col = min(max(v.col, 0), max(len(v.columns)-1, 0))
	if v.col < len(v.columns) {
		v.row = min(max(v.row, 0), max(len(v.columns[v.col].cells)-1, 0))
	}
}

// locate finds the column/row of the job with the given name.
func (v *View) locate(name string) (int, int, bool) {
	for ci, c := range v.columns {
		if c.kind != kindJob {
			continue
		}
		for ri, ce := range c.cells {
			if ce.job.Name == name {
				return ci, ri, true
			}
		}
	}
	return 0, 0, false
}

func (v *View) firstJobCol() int {
	for i, c := range v.columns {
		if c.kind == kindJob {
			return i
		}
	}
	return 0
}

// Update handles poller results, ticks and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	if v.dl.Update(msg) {
		return v, nil
	}
	switch m := msg.(type) {
	case LoadedMsg:
		if m.Key != v.key() {
			return v, nil
		}
		return v, v.applyGraph(m.Graph)
	case tailMsg:
		v.handleTailMsg(m)
	case poller.ErrMsg:
		if m.Key == v.key() {
			v.err = m.Err
		} else {
			v.handleTailErr(m)
		}
	case ui.TickMsg:
		v.frame = m.Frame
	case tea.KeyMsg:
		return v, v.updateKey(m)
	}
	return v, nil
}

// updateKey sends a key to the open dialog, or to the graph when none is open.
func (v *View) updateKey(m tea.KeyMsg) tea.Cmd {
	switch {
	case v.dl.Active():
		return v.dl.Key(m)
	case v.pending.Active():
		return v.confirmKey(m)
	case v.playForm != nil:
		return v.playFormKey(m)
	}
	return v.handleKey(m)
}

// applyGraph stores a fresh graph, keeps the selection on the same job, and
// returns the finish notification when the pipeline just became terminal.
func (v *View) applyGraph(g model.PipelineGraph) tea.Cmd {
	prev, hadPrev := v.current()
	prevStatus, hadLoad := v.last, v.loaded
	v.graph, v.loaded, v.err = g, true, nil
	v.last = g.Pipeline.Status
	var notify tea.Cmd
	if hadLoad && !prevStatus.Terminal() && v.last.Terminal() {
		notify = v.notifyFinished(v.last)
	}
	v.rebuild()
	switch {
	case !v.placed:
		v.col, v.row, v.placed = v.firstJobCol(), 0, true
	case hadPrev && prev.kind == kindJob:
		if c, r, ok := v.locate(prev.job.Name); ok {
			v.col, v.row = c, r
		}
	}
	v.clamp()
	v.syncTailSub()
	return notify
}

func (v *View) pushRef(r model.PipelineRef) tea.Cmd {
	if r.Unavailable {
		return ui.Toast("no access to " + refLabel(r, false))
	}
	nv := New(v.deps, r.Project, r.IID)
	return func() tea.Msg { return ui.PushMsg{View: nv} }
}

func (v *View) handleKey(m tea.KeyMsg) tea.Cmd {
	switch m.String() {
	case "h", "left":
		v.col--
	case "l", "right":
		v.col++
	case "j", "down":
		v.row++
	case "k", "up":
		v.row--
	case "n":
		cur, ok := v.current()
		v.needs = !v.needs
		v.rebuild()
		v.col, v.row, v.hOff, v.vOff = v.firstJobCol(), 0, 0, 0
		if ok && cur.kind == kindJob {
			if c, r, found := v.locate(cur.job.Name); found {
				v.col, v.row = c, r
			}
		}
	case "f":
		return v.jumpNextFailed()
	case "t":
		return v.toggleTail()
	case "d":
		return v.openDownload()
	case "u":
		if v.graph.Upstream == nil {
			return ui.Toast("no upstream pipeline")
		}
		return v.pushRef(*v.graph.Upstream)
	case "r":
		return v.startRetryJob()
	case "R":
		return v.startRetryPipeline()
	case "c":
		return v.startCancelJob()
	case "C":
		return v.startCancelPipeline()
	case "p":
		return v.startPlayJob()
	case "enter":
		return v.enter()
	}
	v.clamp()
	v.syncTailSub()
	return nil
}

func (v *View) jumpNextFailed() tea.Cmd {
	type pos struct{ col, row int }
	var failed []pos
	for ci, c := range v.columns {
		if c.kind != kindJob {
			continue
		}
		for ri, ce := range c.cells {
			if ce.job.Status == model.StatusFailed {
				failed = append(failed, pos{ci, ri})
			}
		}
	}
	if len(failed) == 0 {
		return ui.Toast("no failed jobs")
	}
	target := failed[0]
	for _, p := range failed {
		if p.col > v.col || (p.col == v.col && p.row > v.row) {
			target = p
			break
		}
	}
	v.col, v.row = target.col, target.row
	v.clamp()
	v.syncTailSub()
	return nil
}

func (v *View) enter() tea.Cmd {
	c, ok := v.current()
	if !ok {
		return nil
	}
	switch {
	case c.kind != kindJob:
		return v.pushRef(c.ref)
	case c.job.Bridge && c.job.Downstream != nil:
		return v.pushRef(*c.job.Downstream)
	case c.job.Bridge:
		return ui.Toast("downstream pipeline not started")
	}
	lv := joblog.New(v.deps, v.project, c.job.ID, c.job.Name)
	return func() tea.Msg { return ui.PushMsg{View: lv} }
}

func (v *View) selectedDeps() depRelations {
	if c, ok := v.current(); ok && c.kind == kindJob {
		return computeDeps(v.graph, c.job.Name)
	}
	return depRelations{}
}

// notifyFinished tells the shell that the watched pipeline reached a terminal status.
func (v *View) notifyFinished(s model.Status) tea.Cmd {
	return v.deps.PipelineFinished(v.now(), v.iid, s)
}
