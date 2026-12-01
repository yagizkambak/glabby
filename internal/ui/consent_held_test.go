package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// A held key repeats first after about 500 ms, then every 30 ms. None of it may
// reach the view that opens behind the question.
func TestConsentHeldKeyAfterClosingNeverReachesTheApp(t *testing.T) {
	for _, key := range []string{"n", "y", "esc"} {
		t.Run(key, func(t *testing.T) {
			v := &fakeView{title: "v"}
			r := newRig(t, "g/p", v)
			r.ready()
			r.press(uitest.Key(key)) // the answer, at t=0
			at := time.Duration(0)
			for _, repeat := range []time.Duration{500, 660, 999, 1000} {
				r.clk.advance(repeat*time.Millisecond - at)
				at = repeat * time.Millisecond
				r.press(uitest.Key(key))
				if n := r.viewKeys(); n != 0 {
					t.Fatalf("a repeat at %v reached the view (%d keys)", at, n)
				}
			}
			for range 100 { // 3 s of 30 ms repeats
				r.clk.advance(30 * time.Millisecond)
				r.press(uitest.Key(key))
			}
			if n := r.viewKeys(); n != 0 {
				t.Fatalf("%d repeated keys reached the view", n)
			}
		})
	}
}

// A new key counts once a second has passed since the answer and the keyboard
// has been quiet.
func TestConsentFreshKeyAfterASecondAndQuietReachesTheApp(t *testing.T) {
	r := newRig(t, "g/p", &fakeView{title: "v"})
	r.ready()
	r.press(uitest.Key("n"))
	r.clk.advance(999 * time.Millisecond)
	r.press(uitest.Key("x")) // quiet for 999 ms but still inside the second
	if r.viewKeys() != 0 {
		t.Fatal("a key inside the first second reached the view")
	}
	r.clk.advance(consentQuiet)
	r.press(uitest.Key("x")) // a second has passed and the keyboard was quiet
	if r.viewKeys() != 1 {
		t.Fatalf("a fresh key after 1 s and quiet did not reach the view (%d)", r.viewKeys())
	}
}

func TestConsentOneSecondExactlyWithQuietReaches(t *testing.T) {
	r := newRig(t, "g/p", &fakeView{title: "v"})
	r.ready()
	r.press(uitest.Key("n"))
	r.clk.advance(consentAfterClose)
	r.press(uitest.Key("x"))
	if r.viewKeys() != 1 {
		t.Fatal("a key at exactly 1 s with a quiet keyboard was swallowed")
	}
}

func TestConsentCtrlCStillQuitsWhileClosing(t *testing.T) {
	r := newRig(t, "g/p", &fakeView{title: "v"})
	r.ready()
	r.press(uitest.Key("n"))
	_, cmd := r.s.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("ctrl+c did not quit while the gate was closing")
	}
}

// text is what the shell draws now, without styling.
func (r *consentRig) text() string { return ansi.Strip(r.s.View()) }

func (r *consentRig) hint() string {
	for _, h := range []string{"wait a second, then press y", "wait a second, then press n", "wait a second, then press esc"} {
		if strings.Contains(r.text(), h) {
			return h
		}
	}
	return ""
}

// paintedRig has the question open and drawn, with no time passed.
func paintedRig(t *testing.T) *consentRig {
	t.Helper()
	r := newRig(t, "g/p", &fakeView{title: "v"})
	r.tick()
	r.s.View()
	return r
}

func TestConsentHintTable(t *testing.T) {
	cases := []struct {
		name string
		play func(r *consentRig)
		want string
	}{
		{"early y", func(r *consentRig) { r.clk.advance(400 * time.Millisecond); r.press(uitest.Key("y")) }, "wait a second, then press y"},
		{"early n", func(r *consentRig) { r.clk.advance(400 * time.Millisecond); r.press(uitest.Key("n")) }, "wait a second, then press n"},
		{"early esc", func(r *consentRig) { r.clk.advance(400 * time.Millisecond); r.press(uitest.Key("esc")) }, "wait a second, then press esc"},
		{"other key", func(r *consentRig) { r.clk.advance(400 * time.Millisecond); r.press(uitest.Key("q")) }, ""},
		{"enter", func(r *consentRig) { r.clk.advance(400 * time.Millisecond); r.press(uitest.Key("enter")) }, ""},
		{"replaced", func(r *consentRig) {
			r.clk.advance(400 * time.Millisecond)
			r.press(uitest.Key("y"))
			r.clk.advance(400 * time.Millisecond)
			r.press(uitest.Key("n"))
		}, "wait a second, then press n"},
		{"a later other key clears it", func(r *consentRig) {
			r.clk.advance(400 * time.Millisecond)
			r.press(uitest.Key("y"))
			r.press(uitest.Key("q"))
		}, ""},
		{"an other key after the grace clears it too", func(r *consentRig) {
			r.clk.advance(400 * time.Millisecond)
			r.press(uitest.Key("n"))
			r.clk.advance(consentPaintGrace)
			r.press(uitest.Key("q"))
		}, ""},
		{"y every 250 ms after the grace", func(r *consentRig) {
			r.clk.advance(consentPaintGrace)
			r.press(uitest.Key("q")) // the keyboard is not quiet from here on
			for range 12 {
				r.clk.advance(250 * time.Millisecond)
				r.press(uitest.Key("y"))
			}
		}, "wait a second, then press y"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := paintedRig(t)
			tc.play(r)
			if got := r.hint(); got != tc.want {
				t.Fatalf("hint %q, want %q", got, tc.want)
			}
			if len(r.l.got()) != 0 || !r.isOpen() {
				t.Fatalf("an ignored key answered: %v", r.l.got())
			}
		})
	}
}

func TestConsentHintThenAPauseThenYAnswers(t *testing.T) {
	r := paintedRig(t)
	r.clk.advance(consentPaintGrace)
	r.press(uitest.Key("q"))
	for range 4 {
		r.clk.advance(250 * time.Millisecond)
		r.press(uitest.Key("y"))
	}
	if r.hint() != "wait a second, then press y" {
		t.Fatal("no hint while y is held")
	}
	r.clk.advance(consentAfterIgnored - time.Millisecond)
	r.press(uitest.Key("q")) // any key: the silence that counts is the one after the last y
	r.clk.advance(consentQuiet)
	r.press(uitest.Key("y"))
	if got := r.l.got(); len(got) != 1 || !got[0] {
		t.Fatalf("saves %v, want one yes", got)
	}
}

func TestConsentHeldKeyWithTheHintShowingNeverAnswers(t *testing.T) {
	for _, key := range []string{"y", "n", "esc"} {
		t.Run(key, func(t *testing.T) {
			r := paintedRig(t)
			for range 150 { // 4.5 s of 30 ms repeats, from the first frame
				r.clk.advance(30 * time.Millisecond)
				r.press(uitest.Key(key))
			}
			if len(r.l.got()) != 0 || !r.isOpen() {
				t.Fatalf("a held %s answered: %v", key, r.l.got())
			}
			if !strings.Contains(r.text(), "wait a second, then press "+key) {
				t.Fatal("no hint while the key is held")
			}
		})
	}
}

// heldOnce is one press of key at the given time after the paint, held: the
// first repeat comes after first, the rest every 30 ms.
func heldOnce(t *testing.T, key string, at, first time.Duration) *consentRig {
	t.Helper()
	r := paintedRig(t)
	r.clk.advance(at)
	if at >= consentPaintGrace { // another key keeps the press from answering
		r.press(uitest.Key("q"))
	}
	r.press(uitest.Key(key))
	r.clk.advance(first)
	r.press(uitest.Key(key))
	for range 100 {
		r.clk.advance(30 * time.Millisecond)
		r.press(uitest.Key(key))
	}
	return r
}

// The usual keyboard settings. Wherever the press lands, inside the grace or
// while the keyboard is not quiet, holding it never answers.
func TestConsentOneHeldPressNeverAnswersAfterAnIgnoredKey(t *testing.T) {
	for _, key := range []string{"y", "n", "esc"} {
		for _, first := range []time.Duration{250, 300, 500, 660, 999} {
			for _, at := range []time.Duration{0, 340, 600, 700, 990, 1100} {
				r := heldOnce(t, key, at*time.Millisecond, first*time.Millisecond)
				if len(r.l.got()) != 0 || !r.isOpen() {
					t.Errorf("%s at %d ms, first repeat after %d ms, answered: %v", key, at, first, r.l.got())
				}
			}
		}
	}
}

// The second counts from the latest ignored y, not from the first one: repeats
// that are slower than consentQuiet do not add up to an answer.
func TestConsentSlowRepeatsNeverAnswer(t *testing.T) {
	for _, gap := range []time.Duration{300, 400, 999} {
		r := paintedRig(t)
		for range 12 {
			r.press(uitest.Key("y"))
			r.clk.advance(gap * time.Millisecond)
		}
		if len(r.l.got()) != 0 || !r.isOpen() {
			t.Errorf("a y every %d ms answered: %v", gap, r.l.got())
		}
	}
}

// Another key in between does not shorten the silence after an ignored y.
func TestConsentOtherKeysDoNotShortenTheSilenceAfterAnIgnoredY(t *testing.T) {
	r := paintedRig(t)
	r.clk.advance(900 * time.Millisecond)
	r.press(uitest.Key("y"))
	r.clk.advance(200 * time.Millisecond)
	r.press(uitest.Key("q"))
	r.clk.advance(400 * time.Millisecond) // quiet since q, 600 ms since y
	r.press(uitest.Key("y"))
	if len(r.l.got()) != 0 {
		t.Fatalf("answered %v", r.l.got())
	}
	r.clk.advance(consentAfterIgnored)
	r.press(uitest.Key("y"))
	if got := r.l.got(); len(got) != 1 || !got[0] {
		t.Fatalf("saves %v, want one yes exactly a second after the ignored y", got)
	}
}

// Only y, n and esc ask for the longer silence: a user who pressed another key
// first answers after the normal one.
func TestConsentAnotherKeyAsksForTheNormalSilence(t *testing.T) {
	r := paintedRig(t)
	r.clk.advance(consentPaintGrace - consentQuiet + time.Millisecond)
	r.press(uitest.Key("q")) // inside the grace, so it is swallowed
	r.clk.advance(consentQuiet)
	r.press(uitest.Key("y"))
	if got := r.l.got(); len(got) != 1 || !got[0] {
		t.Fatalf("saves %v, want one yes", got)
	}
}

func TestConsentNoHintBeforeTheFirstPaint(t *testing.T) {
	r := newRig(t, "g/p", &fakeView{title: "v"})
	r.tick() // open, but no frame has shown it yet
	r.press(uitest.Key("y"))
	r.s.View()
	if r.hint() != "" {
		t.Fatal("a hint for a key that came before the question was visible")
	}
}

func TestConsentNoHintWhenTooSmallAndNoneForClosing(t *testing.T) {
	r := paintedRig(t)
	r.s.Update(tea.WindowSizeMsg{Width: 20, Height: 5})
	r.s.View()
	r.press(uitest.Key("y"))
	r.s.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if r.hint() != "" {
		t.Fatal("a hint for a key pressed while nothing was visible")
	}
	// Back at size the question is painted again; an early key now hints.
	r.clk.advance(300 * time.Millisecond)
	r.press(uitest.Key("n"))
	if r.hint() != "wait a second, then press n" {
		t.Fatalf("hint %q after the size returned", r.hint())
	}
	// Answer, then hold: closing shows nothing.
	r.clk.advance(2 * time.Second)
	r.press(uitest.Key("n"))
	r.press(uitest.Key("n"))
	if r.hint() != "" {
		t.Fatal("a hint while closing")
	}
}

// While the question is open the keyboard belongs to it: the bar offers no
// view key, no ":" and no "esc back", and shows no replacement text.
func TestConsentOpenOffersNoHints(t *testing.T) {
	r := newRig(t, "g/p", &fakeView{title: "v"})
	r.s.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	r.tick()
	text := r.text()
	if !strings.Contains(text, "help improve") {
		t.Fatalf("the question is not on screen at 80x20:\n%s", text)
	}
	for _, bad := range []string{"q quit", ":q", "esc back", ": command"} {
		if strings.Contains(text, bad) {
			t.Errorf("the bar offers %q while the question is open:\n%s", bad, text)
		}
	}
	rows := strings.Split(text, "\n")
	if last := strings.TrimSpace(rows[len(rows)-1]); last != "" {
		t.Errorf("the hints row has text: %q", last)
	}
	// Answered and settled: the hints come back.
	r.clk.advance(2 * time.Second)
	r.press(uitest.Key("n"))
	r.clk.advance(2 * time.Second)
	r.press(uitest.Key("x"))
	if text := r.text(); !strings.Contains(text, "q quit") || !strings.Contains(text, "esc back") {
		t.Errorf("hints did not return after the answer:\n%s", text)
	}
}

func TestConsentHiddenClearsTheHint(t *testing.T) {
	r := paintedRig(t)
	r.clk.advance(400 * time.Millisecond)
	r.press(uitest.Key("y"))
	if r.hint() == "" {
		t.Fatal("test setup: no hint")
	}
	r.s.Update(tea.WindowSizeMsg{Width: 20, Height: 5})
	r.s.View()
	r.s.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if r.hint() != "" {
		t.Fatal("a stale hint came back after the terminal was too small")
	}
}

// The terminal was too small for a moment: the question was not on screen, so
// the paint grace starts again at the next frame, even if no frame was drawn
// at the small size and none between the resize and the key.
func TestConsentPaintGraceRestartsAfterATooSmallKey(t *testing.T) {
	r := paintedRig(t)
	r.clk.advance(2 * time.Second)
	r.s.Update(tea.WindowSizeMsg{Width: 20, Height: 5})
	r.press(uitest.Key("q")) // swallowed unseen
	r.s.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	r.clk.advance(2 * time.Second) // no View since the resize
	r.press(uitest.Key("y"))
	if len(r.l.got()) != 0 || !r.isOpen() {
		t.Fatalf("y answered a question that had not been painted again: %v", r.l.got())
	}
}

func TestConsentDoesNotOpenWhileTooSmall(t *testing.T) {
	r := newRig(t, "g/p", &fakeView{title: "v"})
	r.s.Update(tea.WindowSizeMsg{Width: 20, Height: 5})
	r.tick()
	if r.isOpen() {
		t.Fatal("the question opened on a terminal too small to show it")
	}
	r.s.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	r.tick()
	if !r.isOpen() {
		t.Fatal("the question did not open once the terminal was big enough")
	}
}

func TestConsentSaveErrorWithAFixedTextIsShown(t *testing.T) {
	r := newRig(t, "g/p", &fakeView{title: "v"})
	r.l.err = ConsentError("telemetry is off, but the pending counts could not be deleted")
	r.ready()
	r.press(uitest.Key("n"))
	if r.s.toast != "telemetry is off, but the pending counts could not be deleted" {
		t.Fatalf("toast %q", r.s.toast)
	}
}
