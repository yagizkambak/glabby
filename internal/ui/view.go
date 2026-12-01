// Package ui is the k9s-style shell that hosts module views.
package ui

import (
	"context"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/state"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui/clipboard"
)

// Hint is one key/label pair in the hints bar. When the bar is wider than the
// terminal the shell drops whole hints, lowest Prio first.
type Hint struct {
	Key, Label string
	Disabled   bool
	Prio       int // default 0; higher is kept longer
}

var searchHints = []Hint{{Key: "enter", Label: "apply"}, {Key: "esc", Label: "clear"}}

// SearchHints is the hints-bar set while a list's search box has focus.
func SearchHints() []Hint { return append([]Hint(nil), searchHints...) }

var confirmHints = []Hint{{Key: "y/enter", Label: "confirm"}, {Key: "n/esc", Label: "cancel"}}

// ConfirmHints is the hints-bar set shown while a confirm dialog is open. The
// slice is shared; callers must not modify it.
func ConfirmHints() []Hint { return confirmHints }

// View is a screen hosted by the shell. Views never do I/O in Update/View;
// they must ignore poller results whose key is not in Subscriptions().
// Views should be pointers: the shell routes command results by view identity
// and falls back to the top view for value types.
type View interface {
	Init() tea.Cmd
	Update(tea.Msg) (View, tea.Cmd)
	View(width, height int) string
	Title() string
	Hints() []Hint
	Subscriptions() []poller.Job
}

// Deps is what modules need to build their views.
type Deps struct {
	Client   gitlab.Client
	Context  config.Context
	Project  string
	CanWrite bool
	// ConfigPath is the contexts file (the picker saves a default project there).
	ConfigPath string
	// Recent remembers the last projects per context.
	Recent state.Recent
	// Notice carries an optional non-fatal warning from connecting (e.g. token scopes unavailable).
	Notice string
	// History is the process-wide request history (nil in tests that do not need it).
	History *ratelimit.History
	// PollerSnapshot reports the poller's subscriptions; nil until the poller exists.
	PollerSnapshot func() []poller.JobInfo
	// Clipboard receives copies (nil disables copying).
	Clipboard clipboard.Writer
	// Downloads runs artifact downloads (nil disables them).
	Downloads *download.Manager
	// Experiments is the set of enabled Labs features (nil: none).
	Experiments map[string]bool
	// Celebrator plays celebration melodies; nil means visual only.
	Celebrator Celebrator
	// TokenSource names where the token came from ("keyring", "GITLAB_TOKEN" or
	// "glab"), TokenScope what it may do ("api", "read_api" or ""). Both are a
	// closed set; the token itself never reaches Deps.
	TokenSource, TokenScope string
	// DebugLog is the path of the debug log, "" when it is off.
	DebugLog string
	// MelodyNext is the melody the about screen plays next; it lives as long
	// as the process, so reopening the screen does not restart the order.
	MelodyNext *CelebrateKind
	// Gone is closed when a context switch replaces these deps; requests made
	// with them stop and their late answers are dropped. Nil: never.
	Gone <-chan struct{}
	// Celebrated records the December celebration per day; nil disables that trigger.
	Celebrated *state.Celebrated
	// Telemetry counts screen opens and actions; nil (or a disabled counter) records nothing.
	Telemetry telemetry.Recorder
}

// Experiment reports whether the named Labs feature is on.
func (d Deps) Experiment(name string) bool { return d.Experiments[name] }

// Connector resolves a context into ready-to-use dependencies (token, client,
// scopes). Project is set to cx.Project; the shell keeps ConfigPath and Recent.
type Connector func(ctx context.Context, cx config.Context) (Deps, error)

// Module is a palette entry that creates a root view.
type Module struct {
	Name, Alias, Description string
	NeedsProject             bool
	New                      func(Deps) View
}

// Command is a palette entry that runs an action instead of opening a module.
type Command struct {
	Name, Alias, Description string
	Run                      func(*Shell) tea.Cmd
}

// SwitchProjectMsg asks the shell to make Project current: it updates the
// deps, records the project as recent and replaces the stack with the start module.
type SwitchProjectMsg struct{ Project string }

// SwitchContextMsg asks the shell to switch the active session to the named
// context from ConfigPath.
type SwitchContextMsg struct{ Name string }

// ToastMsg shows a short notice bottom-right.
type ToastMsg struct {
	Text string
	// Action is a telemetry action to count when the toast is shown ("" counts nothing).
	Action string
}

// ReadOnlyToast returns a command that displays the canonical read-only token notice.
func ReadOnlyToast() tea.Cmd {
	return func() tea.Msg { return ToastMsg{Text: "read-only token (needs api scope)"} }
}

// ResizeMsg carries the terminal size the shell gives its views.
type ResizeMsg struct{ Width, Height int }

// NotifyMsg asks the shell for a toast (and bell); OK picks the colour.
type NotifyMsg struct {
	Text string
	OK   bool
}

// FinishNotice builds the notification for a watched resource ("pipeline #4",
// "job unit") reaching terminal status s: success is OK, everything else is not.
func FinishNotice(what string, s model.Status) NotifyMsg {
	if s == model.StatusSuccess {
		return NotifyMsg{Text: "✓ " + what + " passed", OK: true}
	}
	return NotifyMsg{Text: "✕ " + what + " " + string(s)}
}

// PushMsg pushes a child view; views return a Cmd producing it.
type PushMsg struct{ View View }

// BackMsg asks the shell to leave the current view: pop it, or at the root
// fall back to the start module. Compare PopMsg: a no-op at the root.
type BackMsg struct{}

// RefreshMsg asks the shell to restart/trigger the top view's current subscriptions immediately.
type RefreshMsg struct{}

// ReplaceMsg replaces the top view on the stack (or pushes if the stack is empty).
type ReplaceMsg struct{ View View }

// PopMsg pops the top view from the stack when more than one view is present;
// no-op at the root (BackMsg falls back to the start module instead).
type PopMsg struct{}

// RaiseMsg asks the shell to pop back to the topmost view that subscribes to
// Key (a fenced key as the poller reports it); the shell toasts when none does.
type RaiseMsg struct{ Key poller.Key }

// TickMsg is the 100ms spinner tick; Frame increases monotonically.
type TickMsg struct{ Frame int }

// Subscriber receives the active view's poll jobs.
type Subscriber interface{ Set([]poller.Job) }

// InputCapturer is implemented by views with a focused text input; while it
// returns true the shell forwards every key except ctrl+c.
type InputCapturer interface{ CapturingInput() bool }

// Summarizer is optionally implemented by views to fill the right side of the crumb line.
type Summarizer interface{ Summary(width int) string }

// Overlay centers box over base within width×height without exceeding either dimension.
func Overlay(base, box string, width, height int) string {
	if box == "" || width <= 0 || height <= 0 {
		return base
	}
	baseLines := strings.Split(base, "\n")
	for len(baseLines) < height {
		baseLines = append(baseLines, "")
	}
	if len(baseLines) > height {
		baseLines = baseLines[:height]
	}
	boxLines := strings.Split(box, "\n")
	if len(boxLines) > height {
		boxLines = boxLines[:height]
	}
	startRow := max((height-len(boxLines))/2, 0)
	for i, bl := range boxLines {
		w := ansi.StringWidth(bl)
		leftPad := max((width-w)/2, 0)
		line := strings.Repeat(" ", leftPad) + bl
		if ansi.StringWidth(line) > width {
			line = ansi.Truncate(line, width, "")
		}
		baseLines[startRow+i] = line
	}
	return strings.Join(baseLines, "\n")
}
