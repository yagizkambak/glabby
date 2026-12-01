// Package joblog is the live job log screen: sections, follow mode and search
// over an incrementally parsed trace.
package joblog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/trace"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/filedialog"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const actionTimeout = 30 * time.Second

// TraceMsg carries the bytes appended to a job trace since the last fetch.
type TraceMsg struct {
	Key   poller.Key
	Chunk []byte
	State model.JobState
	// From is the offset Chunk was fetched at and Next the offset after it.
	// The view advances its fetch offset only when From matches it, so a chunk
	// that never arrived is fetched again.
	From, Next int64
	// Capped is set when the server cannot deliver more than the 64 MiB read
	// limit (gitlab.ErrTraceCapped): the log is cut and polling stops.
	Capped bool
}

// View is the log screen.
type View struct {
	deps    ui.Deps
	project string
	jobID   int
	name    string
	job     poller.Job

	doc       trace.Doc
	state     model.JobState
	haveState bool
	deltas    []int64 // sizes of the last sparkCells trace appends
	frame     int
	err       error

	width, height int
	follow        bool
	cursor, top   int
	folded        map[int]bool
	idx           index

	selecting bool // line selection active
	anchor    int  // trace line index where the selection started

	searching bool
	input     string
	query     string
	notice    string
	pending   modal.Pending
	dl        filedialog.Dialog
	// copy caps, set by New; tests lower them.
	copyMaxLines, copyMaxBytes int
	truncated                  bool
	capped                     bool // the server cannot deliver past 64 MiB; the log is cut for good once the job is terminal
	// offset is the trace byte offset the poller fetches from; only Update advances it.
	offset  atomic.Int64
	stopped atomic.Bool
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
)

// New creates the log view of one job. The polling job, including its trace
// offset, is built once here.
func New(d ui.Deps, project string, jobID int, name string) ui.View {
	v := &View{
		deps: d, project: project, jobID: jobID, name: name, width: 80, height: 24, follow: true, folded: map[int]bool{},
		copyMaxLines: defaultCopyMaxLines, copyMaxBytes: defaultCopyMaxBytes,
	}
	key := poller.Key(fmt.Sprintf("trace:%s:%d", project, jobID))
	offset := &v.offset
	stopped := &v.stopped
	v.job = poller.Job{
		Key:      key,
		Interval: d.Context.Poll(),
		Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
			if stopped.Load() {
				return nil, true, nil
			}
			st, err := d.Client.GetJob(ctx, project, jobID)
			if err != nil {
				return nil, false, err
			}
			from := offset.Load()
			data, next, err := d.Client.JobTrace(ctx, project, jobID, from)
			capped := errors.Is(err, gitlab.ErrTraceCapped)
			if err != nil && !capped {
				return nil, false, err
			}
			// The status was read before the trace, so a terminal job with
			// nothing new means the log is complete.
			return TraceMsg{Key: key, Chunk: data, State: st, From: from, Next: next, Capped: capped}, st.Status.Terminal() && len(data) == 0, nil
		},
	}
	return v
}

func (v *View) key() poller.Key { return v.job.Key }

// Init has nothing to do: the poller fetches immediately.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string { return v.name + " › log" }

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	if v.dl.Shown() {
		return v.dl.Hints()
	}
	if v.pending.Active() {
		return []ui.Hint{{Key: "y/enter", Label: "confirm"}, {Key: "n/esc", Label: "cancel"}}
	}
	ro := !v.deps.CanWrite
	return []ui.Hint{
		{Key: "j/k", Label: "scroll"},
		{Key: "g/G", Label: "top/bottom"},
		{Key: "f", Label: "follow"},
		{Key: "space", Label: "fold"},
		{Key: "[ ]", Label: "section"},
		{Key: "z", Label: "fold all"},
		{Key: "/", Label: "search", Prio: 1},
		{Key: "y", Label: "copy"},
		{Key: "v", Label: "select"},
		filedialog.Hint(v.deps),
		{Key: "r", Label: "retry", Disabled: ro, Prio: 1},
		{Key: "c", Label: "cancel", Disabled: ro, Prio: 1},
	}
}

// Subscriptions returns the single polling job, or nil once the trace hit the size cap.
func (v *View) Subscriptions() []poller.Job {
	if v.truncated {
		return nil
	}
	return []poller.Job{v.job}
}

// CapturingInput is true while the artifact dialog or a confirmation modal is
// open, the search prompt is being typed, or a line selection is active.
func (v *View) CapturingInput() bool {
	return v.dl.Active() || v.pending.Active() || v.searching || v.selecting
}

func (v *View) bodyHeight(height int) int {
	h := height - headerRows
	if v.searching || v.query != "" {
		h--
	}
	return max(h, 0)
}

// Update handles poller results, resizes and keys, then keeps the cursor line
// inside the window.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	if v.dl.Update(msg) {
		return v, nil
	}
	var cmd tea.Cmd
	switch m := msg.(type) {
	case TraceMsg:
		cmd = v.onTrace(m)
	case poller.ErrMsg:
		if m.Key == v.key() && !v.truncated { // a stopped poll's late error is stale
			v.err = m.Err
		}
	case buriedMsg:
		v.dl.Close() // a dialog opened while the retry ran must not stay under the new log
	case ui.TickMsg:
		v.frame = m.Frame
	case ui.ResizeMsg:
		v.width, v.height = m.Width, m.Height
	case tea.KeyMsg:
		cmd = v.onKey(m)
	}
	v.scrollIntoView(v.bodyHeight(v.height))
	return v, cmd
}

func (v *View) onKey(m tea.KeyMsg) tea.Cmd {
	switch {
	case v.dl.Active():
		return v.dl.Key(m)
	case v.pending.Active():
		return v.pending.Key(m)
	case v.searching:
		v.typeKey(m)
		return nil
	}
	return v.handleKey(m)
}

// onTrace applies one fetched chunk; a chunk that is not the next one is dropped.
func (v *View) onTrace(m TraceMsg) tea.Cmd {
	if v.truncated || m.Key != v.key() || m.From != v.offset.Load() {
		return nil // truncated, foreign, stale or duplicate; the next poll refetches from the offset
	}
	if m.Next > m.From {
		v.offset.Store(m.Next)
	}
	wasLive := v.haveState && !v.state.Status.Terminal()
	v.state, v.haveState, v.err = m.State, true, nil
	v.deltas = append(v.deltas, int64(len(m.Chunk)))
	if len(v.deltas) > sparkCells {
		v.deltas = v.deltas[len(v.deltas)-sparkCells:]
	}
	var toastCmd, finishCmd tea.Cmd
	wasTruncated := v.doc.Truncated()
	v.doc.Append(m.Chunk)
	toastCmd = v.applyCaps(m, wasTruncated)
	if m.State.Status.Terminal() && len(m.Chunk) == 0 {
		v.doc.Close() // the log is complete: let a final section_end apply
	}
	v.sync()
	if v.follow {
		v.cursor = max(v.rows()-1, 0)
	}
	if wasLive && m.State.Status.Terminal() {
		n := ui.FinishNotice("job "+v.name, m.State.Status)
		finishCmd = func() tea.Msg { return n }
	}
	return combineCmds(toastCmd, finishCmd)
}

// applyCaps stops the document where a size cap cut it and returns the toast
// for a cap seen for the first time. A running job's log may still grow when the
// server cap (64 MiB, Range ignored) is hit, so only a terminal job is cut for good.
func (v *View) applyCaps(m TraceMsg, wasTruncated bool) tea.Cmd {
	text := ""
	if !wasTruncated && v.doc.Truncated() {
		text = "log truncated at 256 MiB"
	}
	if m.Capped && !v.capped {
		v.capped = true
		if text == "" {
			text = "log truncated at 64 MiB"
		}
	}
	if m.Capped && m.State.Status.Terminal() && !v.doc.Truncated() {
		v.doc.Stop()
	}
	if !wasTruncated && v.doc.Truncated() {
		v.truncated = true
		v.follow = false
		v.stopped.Store(true)
	}
	if text == "" {
		return nil
	}
	return ui.Toast(text)
}

func combineCmds(a, b tea.Cmd) tea.Cmd {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	default:
		return tea.Batch(a, b)
	}
}

// scrollIntoView clamps the cursor and moves the window top so the cursor row
// is inside a body of the given height.
func (v *View) scrollIntoView(body int) {
	v.cursor = min(max(v.cursor, 0), max(v.rows()-1, 0))
	v.top = windowTop(v.cursor, v.top, v.rows(), body)
}

// windowTop is the first row of the window that shows cursor, keeping top when
// it already does. It is pure so View can use it without touching state.
func windowTop(cursor, top, rows, body int) int {
	if cursor < top {
		top = cursor
	}
	if cursor >= top+body {
		top = cursor - body + 1
	}
	return min(max(top, 0), max(rows-body, 0))
}

func (v *View) move(delta int) {
	v.cursor = min(max(v.cursor+delta, 0), max(v.rows()-1, 0))
	if delta < 0 {
		v.follow = false
	}
}

func (v *View) goBottom() {
	v.follow = !v.truncated // nothing new arrives once the log is truncated
	v.cursor = max(v.rows()-1, 0)
}

func (v *View) handleKey(m tea.KeyMsg) tea.Cmd {
	half := max(v.bodyHeight(v.height)/2, 1)
	switch m.String() {
	case "j", "down":
		v.move(1)
	case "k", "up":
		v.move(-1)
	case "ctrl+d":
		v.move(half)
	case "ctrl+u":
		v.move(-half)
	case "g", "home":
		v.cursor, v.follow = 0, false
	case "G", "end":
		v.goBottom()
	case "f":
		if v.follow {
			v.follow = false
		} else {
			v.goBottom()
		}
	case " ":
		v.toggleSection()
	case "z":
		v.foldFinished()
	case "[":
		v.jumpSection(-1)
	case "]":
		v.jumpSection(1)
	case "esc":
		v.selecting = false
	case "v":
		v.toggleSelect()
	case "y":
		return v.copy()
	case "d":
		return v.openDownload()
	case "/":
		v.searching, v.input, v.notice = true, "", ""
	case "n":
		v.search(1)
	case "N":
		v.search(-1)
	case "r":
		return v.startRetry()
	case "c":
		return v.startCancel()
	}
	return nil
}

// openDownload opens the artifact dialog for this job. It is a read, so a
// read-only token may use it, and a truncated or finished log does not stop it.
func (v *View) openDownload() tea.Cmd {
	if v.selecting {
		return nil
	}
	name := v.state.Name // v.name may be a title, such as "production #42"
	if name == "" {
		name = v.name
	}
	return v.dl.Open(v.deps, filedialog.Artifacts(v.deps, filedialog.Target{Project: v.project, JobName: name, JobID: v.jobID, Status: v.state.Status}))
}

func (v *View) toggleSection() {
	if v.rows() == 0 {
		return
	}
	h := v.ownerOf(v.lineAt(v.cursor))
	if h < 0 {
		return
	}
	v.folded[h] = !v.folded[h]
	v.rebuild()
	v.cursor = v.rowNear(h)
	v.follow = false
}

func (v *View) foldFinished() {
	if v.rows() == 0 {
		return
	}
	cur := v.lineAt(v.cursor)
	lines := v.doc.Lines()
	terminal := v.haveState && v.state.Status.Terminal()
	for i, l := range lines {
		if l.Header && (l.Duration > 0 || terminal) {
			v.folded[i] = true
		}
	}
	v.rebuild()
	v.cursor = v.rowNear(cur)
	v.follow = false
}

func (v *View) typeKey(m tea.KeyMsg) {
	switch m.Type {
	case tea.KeyEnter:
		v.searching, v.query = false, v.input
		v.search(0)
	case tea.KeyEsc:
		v.searching, v.input = false, ""
	case tea.KeyBackspace:
		if r := []rune(v.input); len(r) > 0 {
			v.input = string(r[:len(r)-1])
		}
	case tea.KeySpace:
		v.input += " "
	case tea.KeyRunes:
		v.input += textsafe.Typed(m.Runes)
	}
}

// search moves the cursor to the next (dir 1), previous (-1) or current-or-next
// (0) visible line containing the query, case-insensitively.
func (v *View) search(dir int) {
	v.notice = ""
	rows := v.rows()
	if v.query == "" || rows == 0 {
		return
	}
	q := strings.ToLower(v.query)
	lines := v.doc.Lines()
	step, start := dir, v.cursor+dir
	if dir == 0 {
		step, start = 1, v.cursor
	}
	for k := range rows {
		r := ((start+step*k)%rows + rows) % rows
		if strings.Contains(strings.ToLower(ansi.Strip(lines[v.lineAt(r)].Text)), q) {
			if r < v.cursor {
				v.follow = false
			}
			v.cursor = r
			return
		}
	}
	v.notice = "no match"
}

// Summary is the follow state shown on the crumb line.
func (v *View) Summary(width int) string {
	s := theme.Dim.Render("○ follow off")
	if v.follow {
		s = theme.OK.Render("● following")
	}
	return ansi.Truncate(s, width, "…")
}
