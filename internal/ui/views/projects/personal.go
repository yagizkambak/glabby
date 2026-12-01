package projects

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// personalKey is the level key of the user's personal namespace. Group paths
// cannot contain "~", so it never collides with a real group.
const personalKey = "~personal"

// userMsg carries the current user; cx is the context it was asked for, so a
// reply that lands after a context switch is dropped.
type userMsg struct {
	cx   string
	user model.User
	err  error
}

func (v *View) fetchUser() tea.Cmd {
	client, cx := v.deps.Client, v.deps.Context.Name
	v.meBusy = true
	return func() tea.Msg {
		ctx, cancel := ctxTimeout()
		defer cancel()
		u, err := client.CurrentUser(ctx)
		return userMsg{cx: cx, user: u, err: err}
	}
}

func (v *View) fetchPersonal(page string) tea.Cmd {
	client, cx, id := v.deps.Client, v.deps.Context.Name, v.me.ID
	return func() tea.Msg {
		ctx, cancel := ctxTimeout()
		defer cancel()
		p, err := client.ListUserProjects(ctx, id, page)
		return projectsMsg{cx: cx, group: personalKey, page: p, err: err}
	}
}

// onUser shows the personal row. A failed lookup leaves the tree as it was;
// "r" at the root asks again.
func (v *View) onUser(m userMsg) {
	if m.cx != v.deps.Context.Name {
		return
	}
	v.meBusy = false
	if m.err != nil || m.user.Username == "" {
		return
	}
	v.me, v.meOK = m.user, true
	// Keep the cursor on the row it was on. Only a fresh picker without
	// recent entries (sel 0) lands on the new personal row, its first row.
	if root := v.levels[""]; root.sel >= len(v.recent) && root.sel > 0 {
		root.sel++
	}
}

// personalLabel is the root row's name, e.g. "alice (personal)".
func (v *View) personalLabel() string { return textsafe.Text(v.me.Username) + " (personal)" }

func (v *View) personalRow() row {
	return row{kind: kindPersonal, name: v.personalLabel(), path: textsafe.Text(v.me.Username)}
}

// retryUser refetches the user after a failed lookup.
func (v *View) retryUser() tea.Cmd {
	if v.meOK || v.meBusy || v.cwd() != "" {
		return nil
	}
	return v.fetchUser()
}

// crumb is the current level's crumb text.
func (v *View) crumb() string {
	if v.cwd() == personalKey {
		return v.personalLabel()
	}
	return strings.Join(strings.Split(v.cwd(), "/"), " › ")
}
