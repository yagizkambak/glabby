package runners

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Columns of the pushed runner jobs list.
const (
	jcolStatus = iota
	jcolJob
	jcolPipeline
	jcolRef
	jcolDuration
	jcolStarted
)

// jobColumns are listed by priority: STARTED and REF go first on narrow terminals.
func jobColumns() []table.Column {
	return []table.Column{
		jcolStatus:   {Title: "STATUS", Min: 10, Priority: 10},
		jcolJob:      {Title: "JOB", Min: 14, Flex: 3, Priority: 9},
		jcolPipeline: {Title: "PIPELINE", Min: 9, Priority: 8},
		jcolRef:      {Title: "REF", Min: 10, Max: 32, Flex: 1, Priority: 5},
		jcolDuration: {Title: "DURATION", Min: 8, Priority: 6},
		jcolStarted:  {Title: "STARTED", Min: 9, Priority: 4},
	}
}

// runnerJobsMsg carries the jobs listed for one runner.
type runnerJobsMsg struct {
	RunnerID int
	Jobs     []model.ProjectJob
	Err      error
}

// jobsView is the table pushed by enter: recent jobs on one runner.
type jobsView struct {
	deps   ui.Deps
	runner model.Runner
	now    func() time.Time
	jobs   []model.ProjectJob
	loaded bool
	err    error
	cur    listview.Cursor
	frame  int
}

func newJobsView(d ui.Deps, r model.Runner, now func() time.Time) *jobsView {
	return &jobsView{deps: d, runner: r, now: now}
}

var _ ui.View = (*jobsView)(nil)

// Init fetches the jobs once; entering the view is the user's explicit request.
func (j *jobsView) Init() tea.Cmd {
	client, id := j.deps.Client, j.runner.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		jobs, err := client.RunnerJobs(ctx, id, listJobs)
		return runnerJobsMsg{RunnerID: id, Jobs: jobs, Err: err}
	}
}

// Title is the crumb label.
func (j *jobsView) Title() string { return fmt.Sprintf("runner #%d jobs", j.runner.ID) }

// Hints lists the keys for the hints bar.
func (j *jobsView) Hints() []ui.Hint {
	return []ui.Hint{{Key: "j/k", Label: "move"}, {Key: "esc", Label: "back"}}
}

// Subscriptions is empty: the list is fetched once, not polled.
func (j *jobsView) Subscriptions() []poller.Job { return nil }

// Update handles the fetched jobs, ticks and cursor keys.
func (j *jobsView) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case runnerJobsMsg:
		if m.RunnerID == j.runner.ID {
			j.jobs, j.err, j.loaded = m.Jobs, m.Err, true
		}
	case ui.TickMsg:
		j.frame = m.Frame
	case tea.KeyMsg:
		j.cur.Move(m.String(), len(j.jobs), 0)
	}
	return j, nil
}

// View renders the title line, the header and the job rows.
func (j *jobsView) View(width, height int) string {
	cols := jobColumns()
	l := table.Compute(cols, max(width-listview.MarkerWidth, 0), colGap)
	head := theme.Dim.Render(fmt.Sprintf("jobs on runner #%d %s", j.runner.ID, j.runner.Description))
	lines := []string{
		ansi.Truncate(head, width, "…"),
		listview.Header(l, cols, width),
	}
	body := listview.Body(listview.Spec{
		// A failed fetch sets loaded too; listview shows the error only while !Loaded.
		Loaded: j.loaded && j.err == nil, Err: j.err, ErrText: ui.ErrText, What: "jobs",
		Empty: "no jobs on this runner yet", Total: len(j.jobs),
		Rows: max(height-len(lines), 0), Sel: j.cur.Sel, N: len(j.jobs),
		Row: func(i int, sel bool) string { return j.row(j.jobs[i], sel, l) },
	}, width)
	lines = append(lines, body...)
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	return strings.Join(lines, "\n")
}

func (j *jobsView) row(p model.ProjectJob, selected bool, l table.Layout) string {
	bg, marker := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())
	started := "-"
	if !p.StartedAt.IsZero() {
		started = textfmt.AgoSeconds(j.now(), p.StartedAt, "never")
	}
	dur := "-"
	if p.Duration > 0 {
		dur = textfmt.Short(p.Duration)
	}
	ref := textfmt.MRRef(p.Ref)
	cells := []string{
		jcolStatus:   bg(theme.StatusStyle(p.Status)).Render(theme.StatusIcon(p.Status, j.frame) + " " + string(p.Status)),
		jcolJob:      plain.Render(p.Name),
		jcolPipeline: bg(lipgloss.NewStyle().Bold(true)).Render(fmt.Sprintf("#%d", p.PipelineIID)),
		jcolRef:      bg(theme.Accent2).Render(ref),
		jcolDuration: plain.Render(dur),
		jcolStarted:  bg(theme.Dim).Render(started),
	}
	return bg(theme.Accent).Render(marker) + l.RowStyled(cells, colGap, plain)
}
