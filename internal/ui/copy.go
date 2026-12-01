package ui

import (
	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/ui/clipboard"
)

// CopyCmd copies text through w and toasts done, or the reason it failed. A
// nil writer (no clipboard in this session) toasts that instead.
func CopyCmd(w clipboard.Writer, text, done string) tea.Cmd {
	return func() tea.Msg {
		if w == nil {
			return ToastMsg{Text: "clipboard unavailable"}
		}
		if err := w.Copy(text); err != nil {
			return ToastMsg{Text: "copy failed: " + ErrText(err)}
		}
		return ToastMsg{Text: done}
	}
}
