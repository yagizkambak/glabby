package packages

import (
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/ui"
)

// typeCycle is the order of the t key, after "all" ("" here).
var typeCycle = []string{"", "npm", "maven", "nuget", "pypi", "generic", "helm", "composer", "conan", "golang", "terraform_module"}

// toggleScope switches between the project and its group. A project without
// a parent has no group and toasts without a request.
func (v *View) toggleScope() tea.Cmd {
	cmd, ok := v.list.ToggleScope(v.deps.Project)
	if !ok {
		return ui.Toast(notInGroupText)
	}
	return cmd
}

// cycleType moves to the next package type: the fixed ones, then any other
// type seen in this scope (an older server rejects types it does not know).
func (v *View) cycleType() tea.Cmd {
	order := slices.Clone(typeCycle)
	var extra []string
	for t := range v.seen {
		if !slices.Contains(typeCycle, t) && validType(t) {
			extra = append(extra, t)
		}
	}
	slices.Sort(extra)
	order = append(order, extra...)
	return v.list.SetFilter(order[(slices.Index(order, v.list.Ask.Filter)+1)%len(order)])
}

// validType keeps what the client accepts as a package type.
func validType(t string) bool {
	if t == "" || len(t) > 32 || t[0] < 'a' || t[0] > 'z' {
		return false
	}
	return strings.Trim(t, "abcdefghijklmnopqrstuvwxyz_") == ""
}
