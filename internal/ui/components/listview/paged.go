package listview

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
)

// FetchTimeout bounds one page request.
const FetchTimeout = 30 * time.Second

// Ask is what a list is asking the server for: the view's key (project and
// context), the scope, a view-defined filter (a type, a sort) and the search
// query. It is comparable: an answer is shown only when its Ask equals the
// list's current one.
type Ask struct {
	Key           string
	Scope         model.Scope
	Filter, Query string
}

// PageMsg is the answer to one page request, with what it was asked for. An
// answer for another Ask is dropped; Seq drops one that a reload of the same
// Ask overtook.
type PageMsg[T any] struct {
	Ask  Ask
	Seq  int
	Page model.Page[T]
	Err  error
}

// FetchFunc asks the server for one page: the first when after is "". It runs
// off the update loop, with a copy of the Ask taken when the request started.
type FetchFunc[T any] func(ctx context.Context, a Ask, after string) (model.Page[T], error)

// snapshot is what ToggleScope leaves behind while the group's first answer is
// on its way: a personal namespace answers "not found" and the old list returns.
type snapshot[T any] struct {
	ask   Ask
	pager Pager[T]
	sel   int
	undo  func()
}

// Paged is the controller of a one-shot, paged list that can be filtered,
// searched on the server and switched between a project and its group: the
// pager, the cursor, the search box and the Ask, with the fencing of answers
// that belong to what was asked. A view embeds it by value, sets Ask.Key,
// Ask.Scope, ID and Fetch, and routes its PageMsg to Apply.
type Paged[T any] struct {
	Ask    Ask
	Pager  Pager[T]
	Cur    Cursor
	Search Search
	// ID is the identity of a row, to keep the cursor on it across a reload.
	ID func(T) string
	// Fetch runs off the update loop: it may read only its Ask and immutable
	// dependencies. Mutable view state (a sort, the repository a list belongs
	// to) must travel in the Ask: an id in Key, a sort in Filter.
	Fetch FetchFunc[T]
	// OnScope runs when ToggleScope changes the scope, before the first
	// request of the new one. The undo it returns runs if the list returns
	// to the old scope (a personal namespace has no group); nil is fine.
	OnScope func() (undo func())

	prev *snapshot[T]
}

func (l *Paged[T]) fetch(seq int, after string) tea.Cmd {
	ask, fetch := l.Ask, l.Fetch
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), FetchTimeout)
		defer cancel()
		page, err := fetch(ctx, ask, after)
		return PageMsg[T]{Ask: ask, Seq: seq, Page: page, Err: err}
	}
}

// Load requests the first page and keeps the rows until it arrives.
func (l *Paged[T]) Load() tea.Cmd { return l.fetch(l.Pager.Reset(), "") }

// Restart is Load for a changed scope, filter or query: the old rows would
// not match, so they go first.
func (l *Paged[T]) Restart() tea.Cmd {
	l.Pager.Clear()
	l.Cur.Sel = 0
	return l.Load()
}

// SetFilter changes the filter and asks again from the first page.
func (l *Paged[T]) SetFilter(f string) tea.Cmd {
	l.Ask.Filter = f
	return l.Restart()
}

func (l *Paged[T]) nextPage() tea.Cmd {
	if !l.Pager.Want(l.Cur.Sel) {
		return nil
	}
	seq, after := l.Pager.Next()
	return l.fetch(seq, after)
}

// Selected is the row under the cursor.
func (l *Paged[T]) Selected() (T, bool) {
	if l.Cur.Sel < 0 || l.Cur.Sel >= len(l.Pager.Items) {
		var zero T
		return zero, false
	}
	return l.Pager.Items[l.Cur.Sel], true
}

func (l *Paged[T]) selectedID() string {
	if r, ok := l.Selected(); ok && l.ID != nil {
		return l.ID(r)
	}
	return ""
}

// keepSelection puts the cursor back on row id after a reload, or inside the list.
func (l *Paged[T]) keepSelection(id string) {
	for i, r := range l.Pager.Items {
		if id != "" && l.ID(r) == id {
			l.Cur.Sel = i
			return
		}
	}
	l.Cur.Clamp(len(l.Pager.Items))
}

// Apply stores an answer. applied is false for one that does not match the
// Ask or was overtaken. notInGroup is true when the group's answer was "not
// found": the project list has come back, and the view should say so; cmd
// then asks again if the returned rows are not usable.
func (l *Paged[T]) Apply(m PageMsg[T], now time.Time) (cmd tea.Cmd, applied, notInGroup bool) {
	if m.Ask != l.Ask {
		return nil, false, false
	}
	id := l.selectedID()
	if !l.Pager.Apply(m.Seq, m.Page, m.Err, now) {
		return nil, false, false
	}
	prev := l.prev
	l.prev = nil
	if prev != nil && errors.Is(m.Err, gitlab.ErrNotFound) {
		return l.restore(prev), true, true
	}
	l.keepSelection(id)
	return nil, true, false
}

// restore returns to the scope ToggleScope left. The rows come back only when
// they match the filter and query asked for since; otherwise, and when they
// were not loaded yet, the scope is asked for again.
func (l *Paged[T]) restore(prev *snapshot[T]) tea.Cmd {
	if prev.undo != nil {
		prev.undo()
	}
	changed := prev.ask.Filter != l.Ask.Filter || prev.ask.Query != l.Ask.Query
	l.Ask.Scope = prev.ask.Scope
	if changed {
		return l.Restart()
	}
	l.Cur.Sel = prev.sel
	l.Pager.Restore(prev.pager)
	if !prev.pager.Loaded || prev.pager.Loading {
		return l.Load()
	}
	return nil
}

// ToggleScope switches between project and its group. ok is false, with no
// request, for a project without a parent: the view says so.
func (l *Paged[T]) ToggleScope(project string) (cmd tea.Cmd, ok bool) {
	if l.Ask.Scope.Group {
		l.prev = nil
		if l.OnScope != nil {
			l.OnScope()
		}
		l.Ask.Scope = model.Scope{Path: project}
		return l.Restart(), true
	}
	i := strings.LastIndexByte(project, '/')
	if i <= 0 {
		return nil, false
	}
	snap := &snapshot[T]{ask: l.Ask, pager: l.Pager, sel: l.Cur.Sel}
	if l.OnScope != nil {
		snap.undo = l.OnScope()
	}
	l.prev = snap
	l.Ask.Scope = model.Scope{Path: project[:i], Group: true}
	return l.Restart(), true
}

// Key handles the keys every paged list shares: the search box while it has
// focus, the cursor keys (asking for the next page past the last row), "/",
// esc (drops the query) and r (reload). handled is false for any other key.
func (l *Paged[T]) Key(m tea.KeyMsg, pageStep int) (cmd tea.Cmd, handled bool) {
	if l.Search.Active() {
		return l.searchKey(m), true
	}
	if l.Cur.Move(m.String(), len(l.Pager.Items), pageStep) {
		return l.nextPage(), true
	}
	switch m.String() {
	case "/":
		l.Search.Start()
	case "esc":
		l.Search.Clear()
		return l.applyQuery(), true
	case "r":
		return l.Load(), true
	default:
		return nil, false
	}
	return nil, true
}

func (l *Paged[T]) searchKey(m tea.KeyMsg) tea.Cmd {
	switch l.Search.Key(m) {
	case Applied, Cleared:
		return l.applyQuery()
	case Down:
		l.Cur.Move("j", len(l.Pager.Items), 0)
	case Up:
		l.Cur.Move("k", len(l.Pager.Items), 0)
	}
	return nil
}

// applyQuery searches on the server when the query differs from the loaded one.
func (l *Paged[T]) applyQuery() tea.Cmd {
	q := strings.TrimSpace(l.Search.Query())
	l.Search.Set(q)
	if q == l.Ask.Query {
		return nil
	}
	l.Ask.Query = q
	return l.Restart()
}
