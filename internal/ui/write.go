package ui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// writeTimeout bounds one write request.
const writeTimeout = 30 * time.Second

// Toast returns a command that shows text as a toast.
func Toast(text string) tea.Cmd { return func() tea.Msg { return ToastMsg{Text: text} } }

// WriteCmd runs call off the update loop under a timeout. A failure becomes an
// error toast. On success the after messages are delivered first, in order,
// and only then the done toast and a refresh, so a refresh never races the
// view's own bookkeeping (for example a cache invalidation in after).
func WriteCmd(done string, call func(context.Context) error, after ...tea.Msg) tea.Cmd {
	return WriteAction("", done, call, after...)
}

// WriteAction is WriteCmd whose success toast also counts the telemetry
// action (see ToastMsg.Action); "" counts nothing.
func WriteAction(action, done string, call func(context.Context) error, after ...tea.Msg) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		if err := call(ctx); err != nil {
			return ToastMsg{Text: ErrText(err)}
		}
		cmds := make([]tea.Cmd, 0, len(after)+1)
		for _, m := range after {
			cmds = append(cmds, func() tea.Msg { return m })
		}
		cmds = append(cmds, tea.Batch(ActionToast(done, action), func() tea.Msg { return RefreshMsg{} }))
		return tea.Sequence(cmds...)()
	}
}
