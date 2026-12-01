package ui

import (
	"errors"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/consent"
)

const (
	// consentPaintGrace is how long the question must have been on screen
	// before a key can answer it: a key queued or typed before the user could
	// read it is not an answer.
	consentPaintGrace = time.Second
	// consentQuiet is how long the keyboard must have been silent: a held key
	// (auto-repeat, a y left over from a confirm dialog) keeps being swallowed,
	// before the question and for as long after it closes.
	consentQuiet = 300 * time.Millisecond
	// consentAfterClose is how long keys are swallowed after the answer, at
	// least: a held key repeats first after about 500 ms, which is longer than
	// the quiet above, so quiet alone would let the first repeat through.
	consentAfterClose = time.Second
	// consentAfterIgnored is the silence asked for after an ignored y, n or esc:
	// a held key repeats first after 250 to 660 ms, longer than consentQuiet, so
	// one early press that is held would answer by itself.
	consentAfterIgnored = time.Second
)

// ConsentError is a failure of the save hook whose text is fixed and safe to
// show in the toast; any other error shows a generic text.
type ConsentError string

func (e ConsentError) Error() string { return string(e) }

// consentGate is the first-run telemetry question. It waits (pending) until
// the first real screen is up, then holds the keyboard until answered.
type consentGate struct {
	save     func(on bool) error // runs in a tea.Cmd: it locks and writes files
	modal    *consent.Modal      // non-nil while the question is open
	pending  bool
	closing  bool // answered; held keys are still swallowed
	closedAt time.Time
	now      func() time.Time
	painted  time.Time // first frame that showed the question at a usable size
	lastKey  time.Time // the latest key seen while the gate was active
	ignored  time.Time // the latest y, n or esc that came too early to answer
}

// WithConsent makes the shell ask the first-run telemetry question once. save
// stores the answer (config first, then the counter) and runs off the UI
// goroutine. The caller passes it only when the question is due.
func WithConsent(save func(on bool) error) ShellOption {
	return func(s *Shell) {
		if save != nil {
			s.consent = &consentGate{save: save, pending: true, now: time.Now}
		}
	}
}

// armConsent opens the question when it is due: the project picker (no
// project yet), the palette, a focused input or another modal must not be
// interrupted or swallow its keys. Called on every tick.
func (s *Shell) armConsent() {
	g := s.consent
	if g == nil || !g.pending || s.tooSmall() {
		return
	}
	if s.paletteOpen || s.deps.Project == "" || s.top() == nil {
		return
	}
	if c, ok := s.top().(InputCapturer); ok && c.CapturingInput() {
		return
	}
	g.pending, g.modal = false, consent.New()
	g.painted = time.Time{}
}

func (s *Shell) tooSmall() bool { return s.width < minWidth || s.height < minHeight }

// consentActive reports whether keys go to the gate: while the question is
// open and while a held key may still be arriving after it closed.
func (s *Shell) consentActive() bool {
	return s.consent != nil && (s.consent.modal != nil || s.consent.closing)
}

// consentKey decides what a key means while the gate is active. Only a key
// that comes after the question was painted for a second and after 300 ms of
// keyboard silence can answer; every other key is swallowed and restarts the
// silence, and a y, n or esc that came too early asks for a second of it.
// After the answer keys are swallowed for at least a second and until the
// keyboard has been quiet again. Below the minimum size nothing is visible, so
// nothing answers.
func (s *Shell) consentKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.String() == "ctrl+c" {
		return s, tea.Quit
	}
	g := s.consent
	now := g.now()
	// No key yet since the question opened: the paint grace covers that time.
	quiet := g.lastKey.IsZero() || now.Sub(g.lastKey) >= consentQuiet
	g.lastKey = now
	if g.closing {
		// A second since the answer and a quiet keyboard: the held key is
		// gone and this one is for the app.
		if quiet && now.Sub(g.closedAt) >= consentAfterClose {
			g.closing = false
			return s.key(m)
		}
		return s, nil
	}
	if s.tooSmall() {
		g.painted = time.Time{}
		return s, nil
	}
	if g.painted.IsZero() {
		return s, nil // nothing was visible yet: nothing to say
	}
	// A fixed hint for an ignored y, n or esc, cleared by any other key. It is
	// not an answer.
	answerKey := g.modal.Ignored(m)
	settled := g.ignored.IsZero() || now.Sub(g.ignored) >= consentAfterIgnored
	if now.Sub(g.painted) < consentPaintGrace || !quiet || !settled {
		if answerKey {
			g.ignored = now
		}
		return s, nil
	}
	res := g.modal.Update(m)
	if res == consent.None {
		return s, nil
	}
	g.modal, g.closing, g.closedAt = nil, true, now
	return s, consentSaveCmd(g.save, res == consent.Yes)
}

// consentSaveCmd saves the answer off the UI goroutine and toasts the result.
func consentSaveCmd(save func(on bool) error, on bool) tea.Cmd {
	return func() tea.Msg {
		if err := save(on); err != nil {
			var ce ConsentError
			if errors.As(err, &ce) {
				return ToastMsg{Text: ce.Error()}
			}
			return ToastMsg{Text: "could not save the telemetry choice"}
		}
		if on {
			return ToastMsg{Text: "✓ telemetry on · see what is sent: " + app.Name + " telemetry show"}
		}
		return nil
	}
}

// consentOverlay draws the question over the body rows and starts the paint
// grace period at the first frame that shows it.
func (s *Shell) consentOverlay(body []string) {
	g := s.consent
	if g == nil || g.modal == nil {
		return
	}
	if g.painted.IsZero() {
		g.painted = g.now()
	}
	g.modal.Overlay(body, s.width)
}

// consentHidden is called when the terminal is too small to show anything: the
// paint grace starts over once the size returns.
func (s *Shell) consentHidden() {
	if g := s.consent; g != nil {
		g.painted = time.Time{}
		if g.modal != nil {
			g.modal.ClearHint()
		}
	}
}
