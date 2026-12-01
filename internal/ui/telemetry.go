package ui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/ui/clipboard"
)

// ActionToast is Toast that also counts the telemetry action (a constant from
// internal/telemetry/names.go) when it is shown. Use it only for a success.
func ActionToast(text, action string) tea.Cmd {
	return func() tea.Msg { return ToastMsg{Text: text, Action: action} }
}

// CopyAction is CopyCmd that also counts the telemetry action when the copy
// worked; a failure or a missing clipboard counts nothing.
func CopyAction(action string, w clipboard.Writer, text, done string) tea.Cmd {
	return func() tea.Msg {
		msg := CopyCmd(w, text, done)()
		if t, ok := msg.(ToastMsg); ok && t.Text == done && w != nil {
			t.Action = action
			return t
		}
		return msg
	}
}

func (s *Shell) countAction(name string) {
	if s.deps.Telemetry != nil && name != "" {
		s.deps.Telemetry.Action(name)
	}
}

// screenKeys maps the Go package of a view to the public screen name that is
// counted: the module's ui.Module.Name (merge_requests, ratelimit, theme), or
// the package for the screens opened from another one. A view from any other
// package is not counted, so no name can come from user or GitLab data.
var screenKeys = map[string]string{
	"pipelines": "pipelines", "jobs": "jobs", "schedules": "schedules", "projects": "projects",
	"contexts": "contexts", "mergerequests": "merge_requests", "environments": "environments",
	"packages": "packages", "registry": "registry", "runners": "runners", "themes": "theme",
	"ratelimitview": "ratelimit", "about": "about",
	"pipeline": "pipeline", "joblog": "joblog", "newpipeline": "new_pipeline",
}

// ScreenNames is every name countScreen can produce; the telemetry counter
// accepts only these.
func ScreenNames() []string {
	out := make([]string, 0, len(screenKeys))
	for _, n := range screenKeys {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// countScreen counts the view on top of the stack under its public name.
func (s *Shell) countScreen() {
	if s.deps.Telemetry == nil || s.top() == nil {
		return
	}
	pkg, _, _ := strings.Cut(strings.TrimPrefix(fmt.Sprintf("%T", s.top()), "*"), ".")
	if name, ok := screenKeys[pkg]; ok {
		s.deps.Telemetry.Screen(name)
	}
}
