package consent_test

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/ui/components/consent"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestConsentDefaultsToNo(t *testing.T) {
	// The highlighted answer is no, and enter takes it.
	if got := consent.New().Update(uitest.Key("enter")); got != consent.No {
		t.Fatalf("enter = %v, want No", got)
	}
	if !strings.Contains(ansi.Strip(consent.New().View(80)), "[ n  no thanks ]") {
		t.Fatal("no button missing")
	}
}

func TestConsentKeys(t *testing.T) {
	cases := []struct {
		name string
		key  tea.Msg
		want consent.Result
	}{
		{"y", uitest.Key("y"), consent.Yes},
		{"n", uitest.Key("n"), consent.No},
		{"esc is no", uitest.Key("esc"), consent.No},
		{"enter is no", uitest.Key("enter"), consent.No},
		{"Y is not yes", uitest.Key("Y"), consent.None},
		{"tab does nothing", uitest.Key("tab"), consent.None},
		{"right does nothing", uitest.Key("right"), consent.None},
		{"l does nothing", uitest.Key("l"), consent.None},
		{"space does nothing", uitest.Key("space"), consent.None},
		{"other keys do nothing", uitest.Key("q"), consent.None},
		{"a pasted y does not answer", uitest.Paste("y"), consent.None},
		{"an unbracketed multi-rune y does not answer", uitest.Key("yy"), consent.None},
		{"not a key", tea.WindowSizeMsg{Width: 1}, consent.None},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := consent.New().Update(tc.key); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestConsentWidth(t *testing.T) {
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		lines := strings.Split(consent.New().View(w), "\n")
		for _, l := range lines {
			if got := ansi.StringWidth(l); got != consent.Width {
				t.Fatalf("line is %d wide, want %d: %q", got, consent.Width, ansi.Strip(l))
			}
		}
	})
}

func TestConsentFitsEverySize(t *testing.T) {
	m := consent.New()
	uitest.CheckScreen(t, func(w, h int) string {
		body := make([]string, h)
		return strings.Join(m.Overlay(body, w), "\n")
	})
}

func TestConsentText(t *testing.T) {
	uitest.Golden(t, "testdata/consent.golden", ansi.Strip(consent.New().View(80))+"\n")
}

func TestIgnoredShowsOnlyTheThreeFixedHints(t *testing.T) {
	cases := map[string]string{"y": "wait a second, then press y", "n": "wait a second, then press n", "esc": "wait a second, then press esc"}
	for key, want := range cases {
		m := consent.New()
		m.Ignored(uitest.Key(key))
		if !strings.Contains(ansi.Strip(m.View(80)), want) {
			t.Errorf("no %q after an ignored %s", want, key)
		}
	}
	for _, key := range []string{"q", "enter", "tab", "Y", "yy", "space"} {
		m := consent.New()
		m.Ignored(uitest.Key(key))
		if strings.Contains(ansi.Strip(m.View(80)), "wait a second") {
			t.Errorf("a hint appeared for %q", key)
		}
	}
	m := consent.New()
	m.Ignored(uitest.Paste("y"))
	m.Ignored(tea.WindowSizeMsg{Width: 1})
	if strings.Contains(ansi.Strip(m.View(80)), "wait a second") {
		t.Error("a hint appeared for something that is not a key")
	}
}

func TestIgnoredReplacesTheHintAndIsNotAnAnswer(t *testing.T) {
	m := consent.New()
	m.Ignored(uitest.Key("y"))
	m.Ignored(uitest.Key("n"))
	out := ansi.Strip(m.View(80))
	if strings.Contains(out, "then press y") || !strings.Contains(out, "then press n") {
		t.Fatalf("the hint was not replaced:\n%s", out)
	}
	m.Ignored(uitest.Key("y"))
	m.Ignored(uitest.Key("q")) // another swallowed key clears it
	if strings.Contains(ansi.Strip(m.View(80)), "wait a second") {
		t.Fatal("an unrelated key left the hint")
	}
	m.Ignored(uitest.Key("n"))
	m.ClearHint()
	if strings.Contains(ansi.Strip(m.View(80)), "wait a second") {
		t.Fatal("ClearHint left the hint")
	}
	if got := m.Update(uitest.Key("q")); got != consent.None {
		t.Fatalf("an ignored key turned into an answer: %v", got)
	}
}

// The hint takes the empty row above the buttons: the box does not change
// size, and every other row is the same.
func TestHintKeepsTheBoxTheSame(t *testing.T) {
	for _, w := range []int{80, 118} {
		plain := strings.Split(ansi.Strip(consent.New().View(w)), "\n")
		m := consent.New()
		m.Ignored(uitest.Key("esc"))
		hinted := strings.Split(ansi.Strip(m.View(w)), "\n")
		if len(plain) != len(hinted) {
			t.Fatalf("width %d: %d rows became %d", w, len(plain), len(hinted))
		}
		changed := 0
		for i := range plain {
			if ansi.StringWidth(plain[i]) != ansi.StringWidth(hinted[i]) {
				t.Fatalf("row %d changed width", i)
			}
			if plain[i] != hinted[i] {
				changed++
			}
		}
		if changed != 1 {
			t.Fatalf("width %d: %d rows differ, want only the hint row", w, changed)
		}
	}
}

func TestConsentHintText(t *testing.T) {
	m := consent.New()
	m.Ignored(uitest.Key("y"))
	uitest.Golden(t, "testdata/consent_hint.golden", ansi.Strip(m.View(80))+"\n")
}

func TestConsentWithHintFitsEverySize(t *testing.T) {
	m := consent.New()
	m.Ignored(uitest.Key("esc"))
	uitest.CheckScreen(t, func(w, h int) string {
		body := make([]string, h)
		return strings.Join(m.Overlay(body, w), "\n")
	})
}

func TestConsentWithHintWidth(t *testing.T) {
	m := consent.New()
	m.Ignored(uitest.Key("esc"))
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		for _, l := range strings.Split(m.View(w), "\n") {
			if got := ansi.StringWidth(l); got != consent.Width {
				t.Fatalf("line is %d wide, want %d: %q", got, consent.Width, ansi.Strip(l))
			}
		}
	})
}

// With colours on, no is the highlighted button and yes is the dim one, and
// the sent and never labels are green and red.
func TestConsentColours(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev); _ = theme.Apply("") })
	for _, name := range []string{"", "tech-innovation"} {
		if err := theme.Apply(name); err != nil {
			t.Fatal(err)
		}
		out := consent.New().View(80)
		no, yes := theme.Badge.Render("[ n  no thanks ]"), theme.Dim.Render("[ y  yes, send counts ]")
		if !strings.Contains(out, no) {
			t.Errorf("theme %q: no is not the highlighted button", name)
		}
		if !strings.Contains(out, yes) || strings.Contains(out, theme.Badge.Render("[ y  yes, send counts ]")) {
			t.Errorf("theme %q: yes is highlighted", name)
		}
		sent := lipgloss.NewStyle().Foreground(theme.ColorOK).Bold(true).Render("sent")
		never := lipgloss.NewStyle().Foreground(theme.ColorFail).Bold(true).Render("never")
		if !strings.Contains(out, sent) || !strings.Contains(out, never) {
			t.Errorf("theme %q: the sent/never labels are not OK/Fail coloured", name)
		}
		if sent == never {
			t.Errorf("theme %q: the two label colours are the same", name)
		}
	}
}

// Without colours the default button carries a mark; with any colour profile
// the highlight is enough and the row is unchanged.
func TestConsentDefaultIsMarkedWithoutColours(t *testing.T) {
	prev := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	const marked, plain = "> [ n  no thanks ] <    [ y  yes, send counts ]", "  [ n  no thanks ]  [ y  yes, send counts ]"
	for profile, want := range map[termenv.Profile]string{
		termenv.Ascii: marked, termenv.ANSI: plain, termenv.ANSI256: plain, termenv.TrueColor: plain,
	} {
		lipgloss.SetColorProfile(profile)
		out := ansi.Strip(consent.New().View(80))
		if !strings.Contains(out, want) || strings.Contains(out, "> [ n") != (want == marked) {
			t.Errorf("profile %v:\n%s", profile, out)
		}
	}
}
