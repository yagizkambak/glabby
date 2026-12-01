package joblog

import (
	"fmt"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/trace"
)

func TestIndexDeepSections(t *testing.T) {
	const n = 40000
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "\x1b[0Ksection_start:%d:s%d\r\x1b[0Kbody %d\n", i, i, i)
	}
	for i := range n {
		fmt.Fprintf(&b, "\x1b[0Ksection_end:9:nope%d\r\x1b[0K\n", i)
	}
	b.WriteString("tail\n")
	v := feed(newView(), fixedState, b.String())
	if got := len(v.idx.stack); got > trace.MaxSectionDepth {
		t.Fatalf("index stack = %d, want <= %d", got, trace.MaxSectionDepth)
	}
	if got := len(v.idx.heads); got != trace.MaxSectionDepth {
		t.Fatalf("heads = %d, want %d", got, trace.MaxSectionDepth)
	}
	v.foldFinished()
	v.toggleSection()
	if v.rows() == 0 || v.rows() > n+2 {
		t.Fatalf("rows = %d", v.rows())
	}
}

func TestIndexManyHeaders(t *testing.T) {
	const n = 100000
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "\x1b[0Ksection_start:%d:s%d\r\x1b[0Kh\n\x1b[0Ksection_end:%d:s%d\r\x1b[0K\n", i, i, i+1, i)
	}
	b.WriteString("tail\n")
	v := feed(newView(), fixedState, b.String())
	if len(v.idx.heads) != n {
		t.Fatalf("heads = %d, want %d", len(v.idx.heads), n)
	}
	v.foldFinished()
	v.jumpSection(1)
}
