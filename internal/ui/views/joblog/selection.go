package joblog

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/trace"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

// Default copy limits: a selection is clipped to this many lines and bytes.
// The trace parser splits lines at 64 KiB, so the byte cap only bites across
// lines. The View holds them as fields so tests can exercise the single-line cut.
const (
	defaultCopyMaxLines = 1000
	defaultCopyMaxBytes = 256 << 10
)

func (v *View) toggleSelect() {
	if v.selecting {
		v.selecting = false
		return
	}
	if v.rows() == 0 {
		return
	}
	v.selecting, v.anchor = true, v.lineAt(v.cursor)
}

// span is the trace line range [lo, hi] a copy covers: the cursor line, or the
// selection including the hidden lines of folded sections inside it.
func (v *View) span() (lo, hi int) {
	lo = v.lineAt(v.cursor)
	hi = lo
	if v.selecting {
		lo, hi = min(v.anchor, lo), max(v.anchor, lo)
	}
	return lo, hi
}

func (v *View) inSelection(li int) bool {
	if !v.selecting {
		return false
	}
	lo, hi := v.span()
	return li >= lo && li <= hi
}

// copy builds the text synchronously (Doc.Lines is only valid until the next
// Append) and returns a cmd that performs the clipboard write.
func (v *View) copy() tea.Cmd {
	if v.rows() == 0 {
		return nil
	}
	lo, hi := v.span()
	lines := v.doc.Lines()
	hi = v.withFoldedBody(lines, min(hi, len(lines)-1))
	c := clip{maxLines: v.copyMaxLines, maxBytes: v.copyMaxBytes}
	for i := lo; i <= hi; i++ {
		if !c.add(textsafe.Clip(ansi.Strip(lines[i].Text))) {
			break
		}
	}
	v.selecting = false
	text := c.b.String()
	toast := fmt.Sprintf("copied %d line%s", c.n, plural(c.n))
	if c.capped {
		toast = fmt.Sprintf("copied first %d line%s", c.n, plural(c.n))
	}
	return ui.CopyAction(telemetry.ActionCopyText, v.deps.Clipboard, text, toast)
}

// withFoldedBody extends hi over the hidden lines of a folded header that ends
// a selection.
func (v *View) withFoldedBody(lines []trace.Line, hi int) int {
	if !v.selecting || hi >= v.idx.n || !lines[hi].Header || !v.folded[hi] {
		return hi
	}
	for hi+1 < v.idx.n && !v.visibleLine(hi+1) {
		hi++
	}
	return hi
}

// visibleLine reports whether trace line li is shown (not inside a fold).
func (v *View) visibleLine(li int) bool {
	p := sort.SearchInts(v.idx.vis, li)
	return p < len(v.idx.vis) && v.idx.vis[p] == li
}

// clip collects lines for the clipboard under the line and byte caps.
type clip struct {
	b                  strings.Builder
	n                  int
	capped             bool
	maxLines, maxBytes int
}

// add appends one line and reports whether more lines may follow.
func (c *clip) add(text string) bool {
	if c.n >= c.maxLines || (c.n > 0 && c.b.Len()+1+len(text) > c.maxBytes) {
		c.capped = true
		return false
	}
	if c.n > 0 {
		c.b.WriteByte('\n')
	}
	if len(text) > c.maxBytes {
		cut := c.maxBytes
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text, c.capped = text[:cut], true
	}
	c.b.WriteString(text)
	c.n++
	return !c.capped
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
