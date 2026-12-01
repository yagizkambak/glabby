package listview_test

import (
	"errors"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
)

var t0 = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func page(next string, total int, items ...int) model.Page[int] {
	return model.Page[int]{Items: items, Next: next, Total: total}
}

func TestPagerDropsStale(t *testing.T) {
	var p listview.Pager[int]
	old := p.Reset()
	cur := p.Reset() // a new filter overtakes the first request
	if p.Apply(old, page("", 1, 9), nil, t0) {
		t.Fatal("answer to an overtaken request was applied")
	}
	if p.Loaded || len(p.Items) != 0 || !p.Loading {
		t.Fatalf("stale answer changed the state: %+v", p)
	}
	if !p.Apply(cur, page("", 2, 1, 2), nil, t0) || len(p.Items) != 2 || p.Loading || !p.LoadedAt.Equal(t0) {
		t.Fatalf("current answer not applied: %+v", p)
	}
	// An error of an overtaken request must not mark the list as failed either.
	stale := p.Reset()
	p.Reset()
	if p.Apply(stale, page("", 0), errors.New("boom"), t0) || p.Err != nil {
		t.Fatalf("stale error applied: %v", p.Err)
	}
}

func TestPagerNextPageOnce(t *testing.T) {
	var p listview.Pager[int]
	p.Apply(p.Reset(), page("c1", 3, 1), nil, t0)
	if !p.Want(0) {
		t.Fatal("last row with a next page must want it")
	}
	seq, after := p.Next()
	if after != "c1" || p.Want(0) {
		t.Fatalf("after=%q want=%v: a second request would be sent while one is in flight", after, p.Want(0))
	}
	if !p.Apply(seq, page("c2", 3, 2), nil, t0) || len(p.Items) != 2 || p.Items[1] != 2 {
		t.Fatalf("page not appended: %v", p.Items)
	}
	if p.Want(0) {
		t.Fatal("the cursor is not on the last row")
	}
	if !p.Want(1) {
		t.Fatal("a third page exists")
	}
	p.Apply(func() int { s, _ := p.Next(); return s }(), page("", 3, 3), nil, t0)
	if p.Want(2) {
		t.Fatal("no next page left")
	}
}

func TestPagerErrorKeepsRows(t *testing.T) {
	var p listview.Pager[int]
	p.Apply(p.Reset(), page("c1", 3, 1), nil, t0)
	seq, _ := p.Next()
	p.Apply(seq, page("", 0), errors.New("boom"), t0)
	if len(p.Items) != 1 || p.Err == nil || p.Want(0) {
		t.Fatalf("items=%v err=%v want=%v: rows stay, paging stops until a reload", p.Items, p.Err, p.Want(0))
	}
	p.Apply(p.Reset(), page("", 1, 7), nil, t0)
	if p.Err != nil || len(p.Items) != 1 || p.Items[0] != 7 {
		t.Fatalf("reload did not replace the rows: %+v", p)
	}
}

func TestPagerClearAndRestore(t *testing.T) {
	var p listview.Pager[int]
	p.Apply(p.Reset(), page("c1", 5, 1, 2), nil, t0)
	prev := p
	p.Clear()
	seq := p.Reset()
	if len(p.Items) != 0 || p.Loaded {
		t.Fatalf("Clear kept rows: %+v", p)
	}
	p.Restore(prev)
	if len(p.Items) != 2 || !p.Loaded || p.Loading || !p.Want(1) {
		t.Fatalf("Restore: %+v", p)
	}
	if p.Apply(seq, page("", 1, 9), nil, t0) {
		t.Fatal("the answer to the abandoned request was applied after Restore")
	}
}

func TestPagerTotalNeverBelowRows(t *testing.T) {
	var p listview.Pager[int]
	p.Apply(p.Reset(), page("", 0, 1, 2, 3), nil, t0)
	if p.Total != 3 {
		t.Fatalf("Total = %d", p.Total)
	}
}
