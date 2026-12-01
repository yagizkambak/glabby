package runners

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// runnerState classifies a runner for the STATUS column and the summary.
type runnerState int

const (
	stateIdle runnerState = iota
	stateBusy
	statePaused
	stateOffline
)

func stateOf(r model.Runner) runnerState {
	switch {
	case r.Paused:
		return statePaused
	case r.Status != "online":
		return stateOffline
	case r.Busy:
		return stateBusy
	}
	return stateIdle
}

func (v *View) statusCell(r model.Runner, bg func(lipgloss.Style) lipgloss.Style) string {
	switch stateOf(r) {
	case stateBusy:
		return bg(theme.StatusStyle(model.StatusRunning)).Render(theme.StatusIcon(model.StatusRunning, v.frame) + " busy")
	case statePaused:
		return bg(theme.StatusStyle(model.StatusManual)).Render("⏸ paused")
	case stateOffline:
		return bg(theme.Dim).Render("○ offline")
	}
	return bg(theme.OK).Render("● idle")
}

// Summary implements ui.Summarizer for the shell's crumb line.
func (v *View) Summary(width int) string {
	if width <= 0 || !v.loaded {
		return ""
	}
	var online, paused, offline int
	for _, r := range v.items {
		switch stateOf(r) {
		case statePaused:
			paused++
		case stateOffline:
			offline++
		default:
			online++
		}
	}
	part := func(icon string, n int, label string, st lipgloss.Style) string {
		s := fmt.Sprintf("%s %d %s", icon, n, label)
		if n == 0 {
			return theme.Dim.Render(s)
		}
		return st.Render(s)
	}
	instance := "+ instance runners"
	if v.instanceKnown {
		instance = fmt.Sprintf("+ %d instance runners", v.instanceN)
	}
	out := fmt.Sprintf("%s   %s  %s  %s   %s",
		theme.Dim.Render(fmt.Sprintf("%d project/group", len(v.items))),
		part("●", online, "online", theme.OK),
		part("⏸", paused, "paused", theme.StatusStyle(model.StatusManual)),
		part("○", offline, "offline", theme.Dim),
		theme.Dim.Render(instance),
	)
	return ansi.Truncate(out, width, "")
}

// semver parses "18.6.0", "v18.6.0-rc1" and similar into numeric parts.
func semver(s string) ([]int, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+~"); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return nil, false
	}
	var out []int
	for _, p := range strings.Split(s, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

func compareVersions(a, b []int) int {
	for i := range max(len(a), len(b)) {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// newestVersion returns the highest parseable version among the runners.
func newestVersion(items []model.Runner) []int {
	var newest []int
	for _, r := range items {
		if p, ok := semver(r.Version); ok && (newest == nil || compareVersions(p, newest) > 0) {
			newest = p
		}
	}
	return newest
}

func olderThan(version string, newest []int) bool {
	p, ok := semver(version)
	return ok && newest != nil && compareVersions(p, newest) < 0
}

func typeLabel(t string) string {
	switch t {
	case "project_type":
		return "project"
	case "group_type":
		return "group"
	case "instance_type":
		return "instance"
	}
	return t
}

// jobIcons renders up to n status icons, newest first.
func jobIcons(jobs []model.ProjectJob, n, frame int, bg func(lipgloss.Style) lipgloss.Style) string {
	var parts []string
	for _, j := range jobs {
		if len(parts) == n {
			break
		}
		parts = append(parts, bg(theme.StatusStyle(j.Status)).Render(theme.StatusIcon(j.Status, frame)))
	}
	return strings.Join(parts, "")
}

func (v *View) row(r model.Runner, selected bool, l table.Layout, newest []int) string {
	bg, marker := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())

	tagStyle := theme.Selected
	if selected {
		tagStyle = lipgloss.NewStyle().Foreground(theme.ColorAccent2).Background(theme.ColorSelected)
	}
	chips := make([]string, len(r.Tags))
	for i, t := range r.Tags {
		chips[i] = tagStyle.Render(" " + t + " ")
	}
	tags := strings.Join(chips, plain.Render(" "))
	if tags == "" {
		tags = bg(theme.Dim).Render("-")
	}

	versionStyle := plain
	if olderThan(r.Version, newest) {
		versionStyle = bg(theme.Warn)
	}
	version := r.Version
	if version == "" {
		version, versionStyle = "-", bg(theme.Dim)
	}

	jobs := bg(theme.Dim).Render("-")
	if e, ok := v.cache[r.ID]; ok && !e.loading && e.err == nil && len(e.jobs) > 0 {
		jobs = jobIcons(e.jobs, l.Widths[colJobs], v.frame, bg)
	}

	cells := []string{
		colStatus:    v.statusCell(r, bg),
		colID:        bg(lipgloss.NewStyle().Bold(true)).Render(fmt.Sprintf("#%d", r.ID)),
		colDesc:      plain.Render(r.Description),
		colType:      bg(theme.Dim).Render(typeLabel(r.Type)),
		colTags:      tags,
		colVersion:   versionStyle.Render(version),
		colJobs:      jobs,
		colContacted: bg(theme.Dim).Render(textfmt.AgoSeconds(v.now(), r.ContactedAt, "never")),
	}
	return bg(theme.Accent).Render(marker) + l.RowStyled(cells, colGap, plain)
}
