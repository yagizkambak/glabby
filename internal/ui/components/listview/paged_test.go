package listview_test

import (
	"context"
	"fmt"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

type row struct{ ID string }

type asked struct {
	ask   listview.Ask
	after string
}

// newPaged is a list over a fake fetch that records what it was asked and
// answers with rows r1..rN.
func newPaged(n int, log *[]asked) *listview.Paged[row] {
	l := &listview.Paged[row]{
		Ask: listview.Ask{Key: "k", Scope: model.Scope{Path: "shop/api"}},
		ID:  func(r row) string { return r.ID },
		Fetch: func(_ context.Context, a listview.Ask, after string) (model.Page[row], error) {
			*log = append(*log, asked{a, after})
			return rows(n), nil
		},
	}
	return l
}

func rows(n int, ids ...string) model.Page[row] {
	p := model.Page[row]{Total: n}
	for i := range n {
		p.Items = append(p.Items, row{fmt.Sprintf("r%d", i+1)})
	}
	for _, id := range ids {
		p.Items = append(p.Items, row{id})
	}
	return p
}

// run executes cmd and returns the PageMsgs it produced.
func run(cmd tea.Cmd) []listview.PageMsg[row] {
	var out []listview.PageMsg[row]
	for _, m := range uitest.Msgs(cmd) {
		if pm, ok := m.(listview.PageMsg[row]); ok {
			out = append(out, pm)
		}
	}
	return out
}

func load(t *testing.T, l *listview.Paged[row]) {
	t.Helper()
	for _, m := range run(l.Load()) {
		l.Apply(m, t0)
	}
}

func TestPagedFencesByAskAndSeq(t *testing.T) {
	var log []asked
	l := newPaged(3, &log)
	old := run(l.Load())[0]
	l.Ask.Query = "x" // a query typed since
	if _, applied, _ := l.Apply(old, t0); applied || l.Pager.Loaded {
		t.Fatal("an answer for an old query was applied")
	}
	first := run(l.Restart())[0]
	second := run(l.Load())[0] // a reload of the same ask overtakes the first
	if _, applied, _ := l.Apply(first, t0); applied {
		t.Fatal("an overtaken answer was applied")
	}
	if _, applied, _ := l.Apply(second, t0); !applied || len(l.Pager.Items) != 3 {
		t.Fatalf("the current answer was dropped: %+v", l.Pager)
	}
	if got := log[len(log)-1].ask; got.Query != "x" || got.Key != "k" {
		t.Errorf("fetch got %+v", got)
	}
}

func TestPagedKeepsSelectionOnReload(t *testing.T) {
	var log []asked
	l := newPaged(3, &log)
	load(t, l)
	l.Cur.Sel = 2 // r3
	msg := run(l.Load())[0]
	msg.Page = model.Page[row]{Items: []row{{"r0"}, {"r3"}, {"r4"}}, Total: 3}
	l.Apply(msg, t0)
	if r, _ := l.Selected(); r.ID != "r3" || l.Cur.Sel != 1 {
		t.Errorf("selection moved to %+v at %d", r, l.Cur.Sel)
	}
	msg = run(l.Load())[0]
	msg.Page = model.Page[row]{Items: []row{{"a"}}, Total: 1}
	l.Apply(msg, t0)
	if l.Cur.Sel != 0 {
		t.Errorf("a vanished row must clamp the cursor, got %d", l.Cur.Sel)
	}
}

func TestPagedNextPageWhenMovingPastTheEnd(t *testing.T) {
	var log []asked
	l := newPaged(3, &log)
	msg := run(l.Load())[0]
	msg.Page.Next = "c1"
	l.Apply(msg, t0)
	if cmd, handled := l.Key(uitest.Key("j"), 10); !handled || cmd != nil {
		t.Fatalf("moving inside the list asked for a page (handled %v)", handled)
	}
	cmd, _ := l.Key(uitest.Key("j"), 10)
	if cmd == nil {
		t.Fatal("moving onto the last row must ask for the next page")
	}
	pm := run(cmd)[0]
	if got := log[len(log)-1].after; got != "c1" {
		t.Errorf("after = %q", got)
	}
	if again, _ := l.Key(uitest.Key("j"), 10); again != nil {
		t.Error("a second page request while one is in flight")
	}
	pm.Page = rows(0, "r4")
	l.Apply(pm, t0)
	if len(l.Pager.Items) != 4 {
		t.Errorf("page not appended: %d", len(l.Pager.Items))
	}
}

func TestPagedSearchOpenEscEnter(t *testing.T) {
	var log []asked
	l := newPaged(2, &log)
	load(t, l)
	for _, k := range []string{"/", "u", "i"} {
		if _, handled := l.Key(uitest.Key(k), 10); !handled {
			t.Fatalf("key %q not handled", k)
		}
	}
	if !l.Search.Active() || len(log) != 1 {
		t.Fatalf("typing must not search: active %v requests %d", l.Search.Active(), len(log))
	}
	cmd, _ := l.Key(tea.KeyMsg{Type: tea.KeyEnter}, 10)
	if l.Search.Active() || l.Ask.Query != "ui" || cmd == nil || l.Pager.Loaded {
		t.Fatalf("enter must apply the query and restart: query %q", l.Ask.Query)
	}
	l.Apply(run(cmd)[0], t0)
	if cmd, _ := l.Key(tea.KeyMsg{Type: tea.KeyEnter}, 10); cmd != nil {
		t.Error("enter outside the search box must not search")
	}
	l.Search.Start()
	if cmd, _ := l.Key(tea.KeyMsg{Type: tea.KeyEnter}, 10); cmd != nil {
		t.Error("an unchanged query must not search again")
	}
	cmd, handled := l.Key(tea.KeyMsg{Type: tea.KeyEsc}, 10)
	if !handled || l.Ask.Query != "" || l.Search.Query() != "" || cmd == nil {
		t.Errorf("esc must clear the query and reload: query %q", l.Ask.Query)
	}
	if _, handled := l.Key(uitest.Key("z"), 10); handled {
		t.Error("an unknown key was handled")
	}
}

func TestPagedToggleScopeRestoresOnNotFound(t *testing.T) {
	var log []asked
	l := newPaged(3, &log)
	undone := 0
	l.OnScope = func() func() { return func() { undone++ } }
	load(t, l)
	l.Cur.Sel = 2
	cmd, ok := l.ToggleScope("shop/api")
	if !ok || !l.Ask.Scope.Group || l.Ask.Scope.Path != "shop" {
		t.Fatalf("scope = %+v", l.Ask.Scope)
	}
	msg := run(cmd)[0]
	msg.Err = gitlab.ErrNotFound
	cmd, applied, notInGroup := l.Apply(msg, t0)
	if !applied || !notInGroup || cmd != nil || undone != 1 {
		t.Fatalf("applied %v notInGroup %v cmd %v undone %d", applied, notInGroup, cmd != nil, undone)
	}
	if l.Ask.Scope.Group || l.Cur.Sel != 2 || len(l.Pager.Items) != 3 || !l.Pager.Loaded || l.Pager.Err != nil {
		t.Errorf("the project list must come back as it was: %+v sel %d", l.Pager, l.Cur.Sel)
	}
}

func TestPagedRestoreRequestsAgainWhenPrevWasLoading(t *testing.T) {
	var log []asked
	l := newPaged(3, &log)
	l.Load() // never answered: the project is still loading
	cmd, _ := l.ToggleScope("shop/api")
	msg := run(cmd)[0]
	msg.Err = gitlab.ErrNotFound
	cmd, _, notInGroup := l.Apply(msg, t0)
	if !notInGroup || cmd == nil {
		t.Fatal("rows that were not loaded must be asked for again")
	}
	if got := run(cmd)[0]; got.Ask.Scope.Group || got.Ask.Scope.Path != "shop/api" {
		t.Errorf("asked for %+v", got.Ask)
	}
}

func TestPagedRestoreWithAnotherFilterRestarts(t *testing.T) {
	var log []asked
	l := newPaged(3, &log)
	load(t, l)
	cmd, _ := l.ToggleScope("shop/api")
	l.SetFilter("npm") // the filter changed while the group's answer was on its way
	msg := run(cmd)[0]
	msg.Err = gitlab.ErrNotFound
	if _, applied, _ := l.Apply(msg, t0); applied {
		t.Fatal("the answer for the old filter must be dropped")
	}
	msg = run(l.Load())[0]
	msg.Err = gitlab.ErrNotFound
	cmd, applied, notInGroup := l.Apply(msg, t0)
	if !applied || !notInGroup || cmd == nil || l.Ask.Scope.Group || l.Pager.Loaded {
		t.Fatalf("applied %v notInGroup %v scope %+v loaded %v", applied, notInGroup, l.Ask.Scope, l.Pager.Loaded)
	}
	if got := run(cmd)[0]; got.Ask.Filter != "npm" || got.Ask.Scope.Group {
		t.Errorf("asked for %+v", got.Ask)
	}
}

func TestPagedToggleScopeBackAndNoParent(t *testing.T) {
	var log []asked
	l := newPaged(1, &log)
	if cmd, ok := l.ToggleScope("solo"); ok || cmd != nil || l.Ask.Scope.Group {
		t.Fatal("a project without a group must not toggle")
	}
	undone := 0
	l.OnScope = func() func() { return func() { undone++ } }
	l.ToggleScope("shop/api")
	cmd, ok := l.ToggleScope("shop/api")
	if !ok || l.Ask.Scope.Group || l.Ask.Scope.Path != "shop/api" || cmd == nil {
		t.Fatalf("scope = %+v", l.Ask.Scope)
	}
	// A later not-found must not restore a snapshot the user left on purpose.
	msg := run(cmd)[0]
	msg.Err = gitlab.ErrNotFound
	if _, _, notInGroup := l.Apply(msg, t0); notInGroup || undone != 0 {
		t.Error("restored a dropped snapshot")
	}
}
