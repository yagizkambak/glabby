package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/trace"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// tailMsg carries an incremental trace chunk for the split mini-log tail.
type tailMsg struct {
	Key   poller.Key
	JobID int
	Chunk []byte
	State model.JobState
	// From and Next are the offsets before and after Chunk; see joblog.TraceMsg.
	From, Next int64
	// Capped: the server cannot deliver past the 64 MiB read limit.
	Capped bool
}

// The tail cache keeps one trace document per visited job. It is bounded by
// count and by total document bytes; the least recently used entries go first
// and the selected job's entry never does.
var (
	tailMaxEntries       = 16
	tailMaxCost    int64 = 128 << 20
)

type tailEntry struct {
	used     uint64 // v.tailClock when last used
	doc      *trace.Doc
	state    model.JobState
	hasState bool
	terminal bool
	err      error
	// truncated is set on the UI goroutine once doc hit its cap; stopped
	// mirrors it for the poll goroutine.
	truncated bool
	stopped   atomic.Bool
}

func tailKey(project string, jobID int) poller.Key {
	return poller.Key(fmt.Sprintf("tail:%s:%d", project, jobID))
}

func (v *View) ensureTailEntry(jobID int) *tailEntry {
	if v.tailCache == nil {
		v.tailCache = map[int]*tailEntry{}
	}
	e, ok := v.tailCache[jobID]
	if !ok {
		e = &tailEntry{doc: &trace.Doc{}}
		v.tailCache[jobID] = e
	}
	v.tailClock++
	e.used = v.tailClock
	v.evictTail(jobID)
	return e
}

// evictTail drops least recently used entries until the cache fits both
// bounds (count and tailCost). The entry of keep and the selected job's entry are never dropped.
func (v *View) evictTail(keep int) {
	selected := 0
	if c, ok := v.current(); ok && c.kind == kindJob {
		selected = c.job.ID
	}
	for v.tailOverBound() {
		victim, oldest := 0, uint64(0)
		for id, e := range v.tailCache {
			if id != keep && id != selected && id != v.tailJobID && (victim == 0 || e.used < oldest) {
				victim, oldest = id, e.used
			}
		}
		if victim == 0 {
			return
		}
		delete(v.tailCache, victim)
	}
}

// tailLineCost is the estimated memory of one parsed line beyond its bytes.
const tailLineCost = 100

// tailCost is the estimated memory of an entry: its bytes plus the per-line overhead.
func tailCost(e *tailEntry) int64 {
	return e.doc.Bytes() + tailLineCost*int64(len(e.doc.Lines()))
}

func (v *View) tailOverBound() bool {
	var total int64
	for _, e := range v.tailCache {
		total += tailCost(e)
	}
	return len(v.tailCache) > tailMaxEntries || total > tailMaxCost
}

func (v *View) toggleTail() tea.Cmd {
	if v.tailOpen {
		v.tailOpen = false
		v.tailJob = nil
		v.tailJobID = 0
		return nil
	}
	c, ok := v.current()
	if !ok || c.kind != kindJob {
		return ui.Toast("select a job for log tail")
	}
	if c.job.Bridge {
		return ui.Toast("bridge jobs have no log")
	}
	if c.job.ID <= 0 {
		return ui.Toast("job has no log")
	}
	v.tailOpen = true
	v.syncTailSub()
	return nil
}

// syncTailSub keeps v.tailJob aligned with the selected job while tailOpen is
// true. It reuses the existing poller.Job closure while the selected job ID is
// unchanged, and omits the subscription when the job is already cached terminal.
func (v *View) syncTailSub() {
	if !v.tailOpen {
		v.tailJob = nil
		v.tailJobID = 0
		return
	}
	c, ok := v.current()
	if !ok || c.kind != kindJob || c.job.Bridge || c.job.ID <= 0 {
		v.tailJob = nil
		v.tailJobID = 0
		return
	}
	id := c.job.ID
	if e := v.tailCache[id]; e != nil && (e.terminal || e.truncated) {
		v.tailJob = nil
		v.tailJobID = 0
		return
	}
	if v.tailJob != nil && v.tailJobID == id {
		return
	}

	entry := v.ensureTailEntry(id)
	offset := &atomic.Int64{}
	offset.Store(entry.doc.Bytes())
	v.tailOffset = offset
	key, project, client := tailKey(v.project, id), v.project, v.deps.Client
	job := poller.Job{
		Key:      key,
		Interval: v.deps.Context.Poll(),
		Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
			if entry.stopped.Load() {
				return nil, true, nil
			}
			st, err := client.GetJob(ctx, project, id)
			if err != nil {
				return nil, false, err
			}
			from := offset.Load()
			data, next, capped, err := readTrace(ctx, client, project, id, from)
			if err != nil {
				return nil, false, err
			}
			done := tailComplete(st, data)
			return tailMsg{Key: key, JobID: id, Chunk: data, State: st, From: from, Next: next, Capped: capped}, done, nil
		},
	}
	v.tailJob = &job
	v.tailJobID = id
}

// tailComplete: a terminal job with nothing new has no more log.
func tailComplete(st model.JobState, data []byte) bool {
	return st.Status.Terminal() && len(data) == 0
}

// readTrace reads the trace from from; capped means the server cannot deliver
// more than the 64 MiB read limit, and data is what could be read.
func readTrace(ctx context.Context, c gitlab.Client, project string, id int, from int64) (data []byte, next int64, capped bool, err error) {
	data, next, err = c.JobTrace(ctx, project, id, from)
	if errors.Is(err, gitlab.ErrTraceCapped) {
		return data, next, true, nil
	}
	return data, next, false, err
}

func (v *View) handleTailMsg(m tailMsg) {
	if !v.tailOpen || v.tailJob == nil || m.Key != v.tailJob.Key {
		return
	}
	if v.tailOffset != nil {
		if m.From != v.tailOffset.Load() {
			return // stale or duplicate chunk; the next poll refetches
		}
		if m.Next > m.From {
			v.tailOffset.Store(m.Next)
		}
	}
	e := v.ensureTailEntry(m.JobID)
	e.state, e.hasState, e.err = m.State, true, nil
	e.doc.Append(m.Chunk)
	v.evictTail(m.JobID)
	if m.Capped && m.State.Status.Terminal() {
		e.doc.Stop()
	}
	if e.doc.Truncated() {
		e.truncated, e.terminal = true, m.State.Status.Terminal()
		e.stopped.Store(true)
		v.syncTailSub()
		return
	}
	if m.State.Status.Terminal() && len(m.Chunk) == 0 {
		e.doc.Close()
		e.terminal = true
		v.syncTailSub()
	}
}

func (v *View) handleTailErr(m poller.ErrMsg) {
	if !v.tailOpen || v.tailJob == nil || m.Key != v.tailJob.Key {
		return
	}
	e := v.ensureTailEntry(v.tailJobID)
	e.err = m.Err
}

// cachedTailLines returns up to maxLines of the most recent already-cached log
// lines for jobID. It never starts a fetch or modifies subscriptions.
func (v *View) cachedTailLines(jobID, maxLines, width int) []string {
	if jobID <= 0 || maxLines <= 0 || width <= 0 || v.tailCache == nil {
		return nil
	}
	e := v.tailCache[jobID]
	if e == nil {
		return nil
	}
	lines := e.doc.Lines()
	if len(lines) == 0 {
		return nil
	}
	start := max(len(lines)-maxLines, 0)
	out := make([]string, 0, len(lines)-start)
	for i := start; i < len(lines); i++ {
		out = append(out, ansi.Truncate(textfmt.SanitizeRow(lines[i].Text, width), width, "…")+"\x1b[0m")
	}
	return out
}

// renderTail renders the toggleable split mini-log tail panel of exact height maxH.
func (v *View) renderTail(width, maxH int) []string {
	if maxH <= 0 || width <= 0 {
		return nil
	}
	if maxH < 3 || width < 4 {
		return blankLines(width, maxH)
	}
	bodyRows := maxH - 2
	title, body := v.tailContent(bodyRows, boxInnerWidth(width))
	out := make([]string, 0, maxH)
	out = append(out, renderBoxTop(theme.Accent.Render(title), width, theme.Border))
	for i := range bodyRows {
		line := ""
		if i < len(body) {
			line = body[i]
		}
		out = append(out, boxRow(line, width))
	}
	return append(out, boxBottom(width))
}

// tailContent is the title and the body lines for the selected cell.
func (v *View) tailContent(bodyRows, inner int) (title string, body []string) {
	c, ok := v.current()
	switch {
	case !ok || c.kind != kindJob:
		return "log tail", []string{theme.Dim.Render("select a job to tail its log")}
	case c.job.Bridge:
		return "log tail · " + c.job.Name, []string{theme.Dim.Render("bridge jobs do not have a log")}
	case c.job.ID <= 0:
		return "log tail · " + c.job.Name, []string{theme.Dim.Render("job has no log")}
	}
	e := v.tailCache[c.job.ID]
	return tailTitle(c.job, e), tailBody(e, bodyRows, inner)
}

// tailTitle names the job and says whether its tail is live or cached, and
// shows the last fetch error.
func tailTitle(j model.Job, e *tailEntry) string {
	title := fmt.Sprintf("log tail · %s #%d", j.Name, j.ID)
	switch {
	case e != nil && e.terminal:
		title += " [cached]"
	case e == nil || !e.truncated:
		title += " ● live"
	}
	if e != nil && e.err != nil {
		title += " ⚠ " + ui.ErrText(e.err)
	}
	return title
}

// tailBody is the numbered last bodyRows lines of the entry, or a status line.
func tailBody(e *tailEntry, bodyRows, inner int) []string {
	switch {
	case e == nil:
		return []string{theme.Dim.Render("loading log tail…")}
	case len(e.doc.Lines()) == 0 && e.err != nil:
		return []string{theme.Warn.Render("⚠ " + ui.ErrText(e.err))}
	case len(e.doc.Lines()) == 0 && e.terminal:
		return []string{theme.Dim.Render("no output")}
	case len(e.doc.Lines()) == 0:
		return []string{theme.Dim.Render("loading log tail…")}
	}
	lines := e.doc.Lines()
	gw := len(strconv.Itoa(len(lines)))
	textW := max(inner-gw-1, 1)
	var body []string
	for i := max(len(lines)-bodyRows, 0); i < len(lines); i++ {
		num := theme.Dim.Render(fmt.Sprintf("%*d ", gw, i+1))
		body = append(body, num+ansi.Truncate(textfmt.SanitizeRow(lines[i].Text, textW), textW, "…")+"\x1b[0m")
	}
	return body
}
