package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/celebrate"
	"gitlab.com/yagizkambak/glabby/internal/experiments"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// CelebrateKind picks the celebration: its melody and its visual.
type CelebrateKind int

// The celebrations of the celebrate experiment.
const (
	CelebrateProduction CelebrateKind = iota // production deployed: Hallelujah and a glint
	CelebrateDecember                        // first green pipeline of the day, 15-31 Dec: carol and snow
)

// CelebrateMsg asks the shell to celebrate. Views send it only with the
// experiment on; the shell checks again. Name is the environment name for the
// glint; Toast replaces the normal finish toast.
type CelebrateMsg struct {
	Kind  CelebrateKind
	Name  string
	Toast string
}

// GlintMsg tells the top view to run the production glint over Name for Frames ticks.
type GlintMsg struct {
	Name   string
	Frames int
}

// Celebrator plays the melody of a celebration without blocking. It returns
// the melody's length, which sets how long the visual lasts, and whether sound
// was started. Deps.Celebrator is nil when only the visual is wanted.
type Celebrator interface {
	Play(kind CelebrateKind) (time.Duration, bool)
}

const (
	celebrateGap   = 10 * time.Minute // per kind
	decemberFrom   = 15
	snowCells      = 12
	snowPeriod     = 11
	snowFlakeAt    = 0
	snowDotAt      = 5
	snowStep       = 7
	glintHalfWidth = 3
	glintMargin    = 14 // period is len(name) + glintMargin
)

// MelodyFor is the melody of a celebration.
func MelodyFor(kind CelebrateKind) celebrate.Melody {
	if kind == CelebrateDecember {
		return celebrate.Christmas()
	}
	return celebrate.Hallelujah()
}

// celebState is the shell's celebration bookkeeping.
type celebState struct {
	now   func() time.Time
	last  map[CelebrateKind]time.Time
	kind  CelebrateKind
	until int // tick frame the visual ends at
}

func (c *celebState) clock() time.Time {
	if c.now == nil {
		return time.Now()
	}
	return c.now()
}

func (c *celebState) active(frame int) bool { return c.until > frame }

// begin starts a celebration unless one is running or this kind played less
// than celebrateGap ago. It returns how many ticks the visual lasts.
func (c *celebState) begin(kind CelebrateKind, frame int, p Celebrator) (int, bool) {
	now := c.clock()
	if c.active(frame) {
		return 0, false
	}
	if t, ok := c.last[kind]; ok && now.Sub(t) < celebrateGap {
		return 0, false
	}
	var d time.Duration
	if p != nil {
		d, _ = p.Play(kind)
	}
	if d <= 0 {
		d = MelodyFor(kind).Duration()
	}
	if c.last == nil {
		c.last = map[CelebrateKind]time.Time{}
	}
	frames := int((d + tickEvery - 1) / tickEvery)
	c.last[kind], c.kind, c.until = now, kind, frame+frames
	return frames, true
}

// onCelebrate starts the celebration when the limits allow. The December
// toast always shows (it replaces the finish notice, bell included); the
// production toast only when the celebration really starts.
func (s *Shell) onCelebrate(m CelebrateMsg) tea.Cmd {
	if !s.deps.Experiment(experiments.Celebrate) {
		return nil
	}
	if m.Toast != "" && m.Kind == CelebrateDecember {
		s.onNotify(NotifyMsg{Text: m.Toast, OK: true})
	}
	frames, ok := s.celeb.begin(m.Kind, s.frame, s.deps.Celebrator)
	if !ok || m.Kind != CelebrateProduction {
		return nil
	}
	if m.Toast != "" {
		s.onNotify(NotifyMsg{Text: m.Toast, OK: true})
	}
	return s.forward(GlintMsg{Name: m.Name, Frames: frames})
}

// keepLabs carries the Labs wiring and the debug log path (both belong to the
// process, not to a context) over a context switch.
func (s *Shell) keepLabs(d *Deps) {
	d.Experiments, d.Celebrator, d.Celebrated = s.deps.Experiments, s.deps.Celebrator, s.deps.Celebrated
	d.DebugLog, d.MelodyNext = s.deps.DebugLog, s.deps.MelodyNext
}

// withSnow puts the December snow before base inside full (which is base,
// possibly behind the download indicator). The snow is dropped when the bar
// would not fit without cutting the left side: the download indicator wins.
func (s *Shell) withSnow(full, base string, leftW int) string {
	if s.celeb.kind != CelebrateDecember || !s.celeb.active(s.frame) {
		return full
	}
	part := theme.Dim.Render(SnowCells(s.frame))
	if leftW+ansi.StringWidth(part)+ansi.StringWidth(full)+1 > s.width {
		return full
	}
	return strings.TrimSuffix(full, base) + part + base
}

// SnowCells is the December snow strip for tick frame f: cell i is a flake
// when (7i+f) mod 11 is 0, a dot when it is 5, else blank.
func SnowCells(f int) string {
	var b strings.Builder
	for i := range snowCells {
		switch (snowStep*i + f) % snowPeriod {
		case snowFlakeAt:
			b.WriteString("❄")
		case snowDotAt:
			b.WriteString("·")
		default:
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// GlintSpan is the half-open range of name cells (of n) lit at frame f: a band
// of 2*3+1 cells that moves one cell per tick, over a period of n+14; an
// empty range is (0, 0).
func GlintSpan(n, f int) (lo, hi int) {
	c := f%(n+glintMargin) - (glintMargin / 2)
	lo, hi = max(c-glintHalfWidth, 0), min(c+glintHalfWidth+1, n)
	if lo >= hi {
		return 0, 0
	}
	return lo, hi
}

// decemberWindow reports 15-31 December in now's own location.
func decemberWindow(now time.Time) bool {
	return now.Month() == time.December && now.Day() >= decemberFrom
}

// decemberCelebration is the December trigger for pipeline iid passing at
// now; it claims the day, so call it only for a real success.
func (d Deps) decemberCelebration(now time.Time, iid int) (CelebrateMsg, bool) {
	if !d.Experiment(experiments.Celebrate) || !decemberWindow(now) || !d.Celebrated.FirstToday(now) {
		return CelebrateMsg{}, false
	}
	return CelebrateMsg{Kind: CelebrateDecember, Toast: fmt.Sprintf("✓ pipeline #%d passed · merry christmas", iid)}, true
}

// PipelineFinished is the command for a watched pipeline reaching terminal
// status s: it yields the December celebration when it applies, else the
// normal notice. The state file is touched inside the command, never in Update.
func (d Deps) PipelineFinished(now time.Time, iid int, s model.Status) tea.Cmd {
	return func() tea.Msg {
		if s == model.StatusSuccess {
			if m, ok := d.decemberCelebration(now, iid); ok {
				return m
			}
		}
		return FinishNotice(fmt.Sprintf("pipeline #%d", iid), s)
	}
}

// PipelinePassed is the command for a pipeline seen passing in a list: it
// yields the December celebration, or nothing. It is nil outside the window or
// without the experiment; the state file is touched inside the command.
func (d Deps) PipelinePassed(now time.Time, iid int) tea.Cmd {
	if !d.Experiment(experiments.Celebrate) || !decemberWindow(now) || d.Celebrated == nil {
		return nil
	}
	return func() tea.Msg {
		if m, ok := d.decemberCelebration(now, iid); ok {
			return m
		}
		return nil
	}
}

// NewlyPassed returns the IID of the first pipeline in cur that passed since
// prev, where it was seen unfinished.
func NewlyPassed(prev, cur []model.Pipeline) (int, bool) {
	was := make(map[int]model.Status, len(prev))
	for _, p := range prev {
		was[p.ID] = p.Status
	}
	for _, p := range cur {
		if old, seen := was[p.ID]; seen && !old.Terminal() && p.Status == model.StatusSuccess {
			return p.IID, true
		}
	}
	return 0, false
}

// ProductionCelebration is the production trigger for a list reload: an
// environment of tier production whose newest deployment is now a success
// that was not one in prev (same deployment turning to success, or a new one).
// Environments absent from prev have no baseline and never celebrate.
func (d Deps) ProductionCelebration(prev, cur []model.Environment) tea.Cmd {
	if !d.Experiment(experiments.Celebrate) {
		return nil
	}
	before := make(map[string]model.Environment, len(prev))
	for _, e := range prev {
		before[e.Name] = e
	}
	for _, e := range cur {
		old, seen := before[e.Name]
		if !seen || e.Tier != "production" || !deployedSince(old.Last, e.Last) {
			continue
		}
		m := CelebrateMsg{Kind: CelebrateProduction, Name: e.Name, Toast: "✓ production deployed " + textsafe.Value(e.Last.Ref)}
		return func() tea.Msg { return m }
	}
	return nil
}

func deployedSince(old, cur *model.Deployment) bool {
	if cur == nil || cur.Status != "success" {
		return false
	}
	// An older deployment is no news: a shorter answer, or a deleted deployment,
	// can make an earlier success the newest again.
	return old == nil || cur.ID > old.ID || (cur.ID == old.ID && old.Status != "success")
}
