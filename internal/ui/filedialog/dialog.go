// Package filedialog is the dialog that lists downloadable files (a job's
// artifacts, a package's files) and saves one of them. Views embed a Dialog by
// value and route keys and messages to it while it is active.
package filedialog

import (
	"context"
	"errors"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/fsutil"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
)

const (
	listTimeout = 30 * time.Second
	// swallowFor is how long keys are swallowed after the cancel question
	// closed itself: a key typed for the view just then must not reach it.
	swallowFor = 300 * time.Millisecond
)

// Item is one row of the dialog. Note is shown in the last column (a
// SHA-256 prefix); with no Note the column shows the expiry from ExpireAt.
type Item struct {
	Req      download.Request
	Type     string // shown when Source.ShowType
	Note     string
	ExpireAt time.Time // zero: never; an expired file cannot be downloaded
}

// Source says what the dialog offers: preset Items or a List to call once.
// Every text is sanitised where it is drawn.
type Source struct {
	Title, Subject string       // "Download artifact", "package #18455"
	Lead           string       // text before Subject that gives way first: the job name
	Status         model.Status // "" draws none
	NoteHead       string       // "EXPIRES" or "SHA-256"
	ShowType       bool
	Items          []Item // preset, or
	List           func(ctx context.Context) ([]Item, error)
	Loading        string // while List runs; "loading files…" when empty
	Empty          string // toast for a source without files, also when there is no List and no Items
	Select         int    // first selected row; out of range is clamped
}

type mode int

const (
	idle mode = iota
	loading
	listing
	canceling
)

// listMsg carries the result of one list request; seq ties it to an Open.
type listMsg struct {
	seq   int
	items []Item
	err   error
	paths []string // target path per file, "" when it has none
	perrs []error  // why the target could not be computed
}

// Dialog is the file dialog. The zero value is idle.
type Dialog struct {
	deps  ui.Deps
	src   Source
	mode  mode
	stop  context.CancelFunc // cancels the list request of this Open
	dlID  uint64             // the download the cancel question is about
	seq   int
	items []Item
	err   error
	paths []string
	perrs []error
	cur   listview.Cursor
	path  string // where the selected file would go
	warn  string // why the selected file cannot be downloaded
	now   func() time.Time
	// swallowTo ends the window after the cancel question closed itself.
	swallowTo time.Time
}

// Active reports whether the dialog is open and owns the keyboard.
func (d *Dialog) Active() bool {
	d.syncCancel()
	return d.mode != idle || d.clock().Before(d.swallowTo)
}

// Shown reports whether the dialog is on screen. Unlike Active it is false
// during the short window that swallows keys after the cancel question closed
// itself, so the view's own hints and frame come back at once.
func (d *Dialog) Shown() bool {
	d.syncCancel()
	return d.mode != idle
}

// Close ends the dialog, for a view that gets buried while it is open.
func (d *Dialog) Close() { d.close() }

// close ends the dialog and cancels a list request still in flight.
func (d *Dialog) close() {
	d.mode = idle
	if d.stop != nil {
		d.stop()
		d.stop = nil
	}
}

func toast(text string) tea.Cmd {
	return func() tea.Msg { return ui.ToastMsg{Text: textsafe.Text(text)} }
}

// Open starts the dialog for s: the cancel question while a download runs
// (before every other case), the Empty toast for a source without a List and
// without Items, else the list.
func (d *Dialog) Open(deps ui.Deps, s Source) tea.Cmd {
	if deps.Downloads == nil {
		return toast("downloads unavailable")
	}
	if p, busy := deps.Downloads.Progress(); busy { // the cancel question comes first, also without a job
		d.begin(deps, s)
		d.mode, d.dlID = canceling, p.ID
		return nil
	}
	switch {
	case s.List == nil && len(s.Items) == 0:
		return toast(s.Empty)
	}
	d.begin(deps, s)
	d.mode = loading
	ctx, stop := context.WithTimeout(context.Background(), listTimeout)
	d.stop = stop
	if gone := deps.Gone; gone != nil { // a context switch cancels the request
		go func() {
			select {
			case <-gone:
				stop()
			case <-ctx.Done():
			}
		}()
	}
	return d.list(ctx, d.seq)
}

// begin resets the dialog for a new Open of s.
func (d *Dialog) begin(deps ui.Deps, s Source) {
	d.close()
	d.seq++
	d.deps, d.src = deps, s
	d.items, d.err, d.path, d.warn = nil, nil, "", ""
	d.cur = listview.Cursor{Sel: s.Select}
}

// list gets the items (preset ones make no request) and the target path of
// each; an empty list also asks for the toast.
func (d *Dialog) list(ctx context.Context, seq int) tea.Cmd {
	src, mgr, gone := d.src, d.deps.Downloads, d.deps.Gone
	return func() tea.Msg {
		items, err := src.Items, error(nil)
		if src.List != nil {
			items, err = src.List(ctx)
		}
		msg := listMsg{seq: seq, items: items, err: err}
		for _, it := range items { // the only disk access: never in Update or View
			if ctx.Err() != nil { // closed or replaced: no partial list
				return listMsg{seq: seq, err: ctx.Err()}
			}
			p, perr := mgr.Target(it.Req)
			msg.paths, msg.perrs = append(msg.paths, p), append(msg.perrs, perr)
		}
		select {
		case <-gone: // the context changed: its late answer says nothing to the new one
			return listMsg{seq: seq, err: context.Canceled}
		default:
		}
		if err == nil && len(items) == 0 && ctx.Err() == nil {
			return tea.BatchMsg{func() tea.Msg { return msg }, toast(src.Empty)}
		}
		return msg
	}
}

// Update consumes the dialog's own messages and reports whether it did.
func (d *Dialog) Update(msg tea.Msg) bool {
	switch m := msg.(type) {
	case listMsg:
		if m.seq == d.seq && d.mode == loading {
			d.loaded(m)
		}
		return true
	case ui.TickMsg:
		d.syncCancel()
		if d.mode == listing {
			d.refresh()
		}
	}
	return false
}

func (d *Dialog) loaded(m listMsg) {
	if m.err == nil && len(m.items) == 0 {
		d.close()
		return
	}
	d.mode, d.items, d.err, d.paths, d.perrs = listing, m.items, m.err, m.paths, m.perrs
	d.refresh()
}

// syncCancel closes the cancel question once the download is over.
func (d *Dialog) syncCancel() {
	if d.mode != canceling {
		return
	}
	p, busy := download.Progress{}, false
	if d.deps.Downloads != nil {
		p, busy = d.deps.Downloads.Progress()
	}
	if !busy || p.ID != d.dlID {
		d.close()
		d.swallowTo = d.clock().Add(swallowFor)
	}
}

func (d *Dialog) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// refresh recomputes the target path and the warning of the selected file.
func (d *Dialog) refresh() {
	d.path, d.warn = "", ""
	if d.err != nil || len(d.items) == 0 {
		return
	}
	d.cur.Clamp(len(d.items))
	it := d.items[d.cur.Sel]
	if _, _, why := it.status(d.clock()); why != "" {
		d.warn = why
		return
	}
	if it.Req.File.Size > d.deps.Downloads.Limit() {
		d.warn = "larger than download_max_size (" + textfmt.Bytes(d.deps.Downloads.Limit()) + ")"
		return
	}
	switch err := d.perrs[d.cur.Sel]; {
	case err != nil:
		d.warn = ui.ErrText(err)
	default:
		d.path = fsutil.Tilde(d.paths[d.cur.Sel])
	}
}

// status is the note text, whether it is a warning, and why the file cannot
// be downloaded ("" when it can) at time now.
func (it Item) status(now time.Time) (note string, warn bool, why string) {
	switch {
	case it.Note != "":
		return it.Note, false, ""
	case it.ExpireAt.IsZero():
		return "-", false, ""
	case !it.ExpireAt.After(now):
		return "expired", true, "expired: GitLab no longer stores this file"
	}
	return "in " + span(it.ExpireAt.Sub(now)), false, ""
}

// Key handles one key press while the dialog is active.
func (d *Dialog) Key(m tea.KeyMsg) tea.Cmd {
	d.syncCancel()
	k := m.String()
	switch d.mode {
	case canceling:
		switch k {
		case "y", "Y", "enter":
			d.deps.Downloads.CancelID(d.dlID)
			d.close()
		case "n", "N", "esc":
			d.close()
		}
	case listing:
		return d.listKey(k)
	case loading:
		if k == "esc" {
			d.close()
		}
	}
	return nil
}

func (d *Dialog) listKey(k string) tea.Cmd {
	switch k {
	case "esc":
		d.close()
	case "j", "down", "k", "up":
		d.cur.Move(k, len(d.items), 0)
		d.refresh()
	case "enter":
		d.refresh() // the file may have expired since the list was drawn
		if d.warn != "" || d.err != nil || len(d.items) == 0 {
			return nil
		}
		d.close()
		return run(d.deps.Downloads, d.items[d.cur.Sel].Req)
	}
	return nil
}

// run downloads in the returned command, never in Update.
func run(m *download.Manager, r download.Request) tea.Cmd {
	return func() tea.Msg {
		path, err := m.Run(r)
		switch {
		case err == nil:
			return ui.NotifyMsg{Text: "saved " + textsafe.Text(fsutil.Tilde(path)), OK: true}
		case errors.Is(err, download.ErrCanceled):
			return ui.ToastMsg{Text: "download canceled"}
		}
		return ui.NotifyMsg{Text: "download failed: " + ui.ErrText(err)}
	}
}

// Hints replaces the view's hints while the dialog is active.
func (d *Dialog) Hints() []ui.Hint {
	switch d.mode {
	case canceling:
		return []ui.Hint{{Key: "y/enter", Label: "cancel download"}, {Key: "n/esc", Label: "keep"}}
	case listing:
		if d.err != nil {
			break
		}
		return []ui.Hint{{Key: "enter", Label: "download", Disabled: d.noEnter()}, {Key: "j/k", Label: "select"}, {Key: "esc", Label: "close"}}
	}
	return []ui.Hint{{Key: "esc", Label: "close"}}
}

func (d *Dialog) noEnter() bool { return d.warn != "" || d.err != nil || len(d.items) == 0 }

// Busy reports whether a download is running, so `d` offers to cancel it even
// where there is no job to list.
func Busy(deps ui.Deps) bool {
	if deps.Downloads == nil {
		return false
	}
	_, busy := deps.Downloads.Progress()
	return busy
}

// Hint is the view's hints-bar entry for the dialog.
func Hint(deps ui.Deps) ui.Hint {
	if Busy(deps) {
		return ui.Hint{Key: "d", Label: "cancel download", Prio: 2}
	}
	return ui.Hint{Key: "d", Label: "download", Prio: 2}
}
