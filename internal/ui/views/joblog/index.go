package joblog

import (
	"sort"

	"gitlab.com/yagizkambak/glabby/internal/trace"
)

// index maps display rows to trace lines. It is extended incrementally: only
// lines before the last one are final (the last may still be a partial line).
type index struct {
	n     int     // lines processed so far
	vis   []int   // visible line indexes among the first n lines (ascending)
	owner []int32 // innermost section header of each processed line, -1 outside
	stack []int   // header line indexes of the sections open after n lines

	heads []int // header line indexes among the first n lines (ascending)
	tops  []int // the depth-0 headers among heads (ascending)

	// lastStep and lastOther are 1-based positions in tops of the last
	// step_script section and of the last section that is neither step_script
	// nor one of the sections after it (after_script, failed uploads, cleanup);
	// 0 when there is none. They give the section a failed job broke in
	// without a scan.
	lastStep, lastOther int

	autoDone  int // lines already considered for collapsed=true
	tailVis   bool
	tailOwner int
}

// classify decides visibility and owner of line i given the open sections.
func (v *View) classify(i int, l trace.Line, stack []int) (visible bool, owner int, out []int) {
	d := min(max(l.Depth, 0), len(stack))
	stack = stack[:d]
	visible = true
	for _, h := range stack {
		if v.folded[h] {
			visible = false
			break
		}
	}
	owner = -1
	if d > 0 {
		owner = stack[d-1]
	}
	if l.Header {
		owner = i
		stack = append(stack, i)
	}
	return visible, owner, stack
}

// sync extends the index over lines added since the last call.
func (v *View) sync() {
	lines := v.doc.Lines()
	ix := &v.idx
	for ; ix.n < len(lines)-1; ix.n++ {
		i, l := ix.n, lines[ix.n]
		if l.Header && l.Collapsed && i >= ix.autoDone {
			v.folded[i] = true
		}
		ix.autoDone = max(ix.autoDone, i+1)
		vis, owner, st := v.classify(i, l, ix.stack)
		ix.stack = st
		ix.owner = append(ix.owner, int32(owner)) //nolint:gosec // line indexes stay below trace.MaxLines
		if l.Header {
			ix.heads = append(ix.heads, i)
			ix.addTop(i, l)
		}
		if vis {
			ix.vis = append(ix.vis, i)
		}
	}
	// The tail exists only at index n: a shown pending line can disappear once
	// committed, leaving fewer lines than before.
	ix.tailVis = false
	if len(lines) > ix.n {
		ix.tailVis, ix.tailOwner, _ = v.classify(ix.n, lines[ix.n], append([]int(nil), ix.stack...))
	}
	v.cursor = min(max(v.cursor, 0), max(v.rows()-1, 0))
	v.top = min(max(v.top, 0), max(v.rows()-1, 0))
}

// addTop records header line i in tops when it is a depth-0 section.
func (ix *index) addTop(i int, l trace.Line) {
	if l.Depth != 0 {
		return
	}
	ix.tops = append(ix.tops, i)
	switch l.Section {
	case "step_script":
		ix.lastStep = len(ix.tops)
	case "after_script", "upload_artifacts_on_failure", "cleanup_file_variables":
	default:
		ix.lastOther = len(ix.tops)
	}
}

// rebuild recomputes the index after a fold change.
func (v *View) rebuild() {
	done := v.idx.autoDone
	v.idx = index{autoDone: done}
	v.sync()
}

func (v *View) rows() int {
	n := len(v.idx.vis)
	if v.idx.tailVis {
		n++
	}
	return n
}

// lineAt is the trace line shown on a display row.
func (v *View) lineAt(row int) int {
	if row < len(v.idx.vis) {
		return v.idx.vis[row]
	}
	return v.idx.n
}

// rowNear is the display row of line i, or of the closest visible line before it.
func (v *View) rowNear(i int) int {
	p := sort.SearchInts(v.idx.vis, i)
	if p < len(v.idx.vis) && v.idx.vis[p] == i {
		return p
	}
	if p == len(v.idx.vis) && i == v.idx.n && v.idx.tailVis {
		return p
	}
	return max(p-1, 0)
}

func (v *View) ownerOf(i int) int {
	if i < len(v.idx.owner) {
		return int(v.idx.owner[i])
	}
	return v.idx.tailOwner
}
