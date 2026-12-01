package ui

// TerminalSize is the size of the whole terminal behind a ResizeMsg, which
// carries only the body the shell gives its views.
func TerminalSize(m ResizeMsg) (width, height int) {
	return m.Width, m.Height + chromeRows
}
