package about

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/telemetry"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func lines(s string) []string { return strings.Split(s, "\n") }

func TestAboutModule(t *testing.T) {
	m := Module()
	if m.Name != "about" || m.Alias != "ab" || m.Description != "version, session, links" || m.NeedsProject {
		t.Fatalf("%+v", m)
	}
	v := m.New(ui.Deps{})
	if v.Title() != "about" || v.Subscriptions() != nil {
		t.Fatalf("title %q, subscriptions %v", v.Title(), v.Subscriptions())
	}
}

func TestAboutOneRequest(t *testing.T) {
	h := newHarness(t, withLabs(&player{dur: time.Second})).open()
	for _, k := range []string{"j", "k", "down", "up", "enter", "y", "m", "r", "R", "ctrl+r", "esc", "q", "/"} {
		h.Press(k)
	}
	for i := range 100 {
		h.Deliver(ui.TickMsg{Frame: i})
	}
	h.Deliver(ui.ResizeMsg{Width: 80, Height: 19})
	if got := h.fake.CallNames(); len(got) != 1 || got[0] != "ServerInfo" {
		t.Fatalf("calls %v", got)
	}
}

// row is the first screen line holding key as a session or box row.
func row(t *testing.T, h *harness, width int, key string) string {
	t.Helper()
	for _, l := range lines(h.Screen(width, 25)) {
		if strings.Contains(l, "│ "+key) {
			return l
		}
	}
	t.Fatalf("no %s row", key)
	return ""
}

func serverRow(t *testing.T, h *harness) string { return row(t, h, 118, "server") }

func TestAboutStates(t *testing.T) {
	t.Run("loading then version", stateLoading)
	t.Run("failure shows a dash and no toast", stateFailure)
	t.Run("null metadata", stateNullMetadata)
	t.Run("community", stateCommunity)
	t.Run("no client", stateNoClient)
}

func stateLoading(t *testing.T) {
	h := newHarness(t)
	h.Deliver(ui.ResizeMsg{Width: 118, Height: 25})
	pending := uitest.Msgs(h.v.Init())
	if r := serverRow(t, h); !strings.Contains(r, "gitlab.com  ◐ loading") {
		t.Fatalf("loading: %q", r)
	}
	h.Deliver(ui.TickMsg{Frame: 1})
	if r := serverRow(t, h); !strings.Contains(r, "◓ loading") {
		t.Fatalf("spinner does not turn: %q", r)
	}
	h.Deliver(pending...)
	if r := serverRow(t, h); !strings.Contains(r, "gitlab.com  19.7.0-pre Enterprise") || strings.Contains(r, "loading") {
		t.Fatalf("loaded: %q", r)
	}
	if !strings.Contains(h.Screen(118, 25), "user        @someone") {
		t.Fatal("user missing")
	}
}

func stateFailure(t *testing.T) {
	h := newHarness(t)
	h.fake.ServerInfoFn = func(context.Context) (model.ServerInfo, error) {
		return goodInfo(), errors.New("boom secret-detail")
	}
	h.open()
	out := h.Screen(118, 25)
	if r := serverRow(t, h); !strings.Contains(r, "gitlab.com  -") || strings.Contains(out, "boom") || strings.Contains(out, "19.7") {
		t.Fatalf("failed: %q", r)
	}
	if !strings.Contains(out, "user        -") || len(h.Toasts) != 0 || len(h.Notes) != 0 {
		t.Fatalf("user or toast: %v %v", h.Toasts, h.Notes)
	}
	if !strings.Contains(out, "gitlab - · token api") {
		t.Fatalf("diagnostics:\n%s", out)
	}
}

func stateNullMetadata(t *testing.T) {
	h := newHarness(t)
	h.fake.ServerInfoFn = func(context.Context) (model.ServerInfo, error) { return model.ServerInfo{Username: "someone"}, nil }
	h.open()
	if r := serverRow(t, h); !strings.Contains(r, "gitlab.com  -") || !strings.Contains(h.Screen(118, 25), "@someone") {
		t.Fatalf("%q", r)
	}
}

func stateCommunity(t *testing.T) {
	h := newHarness(t)
	h.fake.ServerInfoFn = func(context.Context) (model.ServerInfo, error) {
		return model.ServerInfo{Version: "17.3.1", Username: "someone"}, nil
	}
	h.open()
	if r := serverRow(t, h); !strings.Contains(r, "17.3.1 Community") || strings.Contains(r, "Enterprise") {
		t.Fatalf("%q", r)
	}
}

func stateNoClient(t *testing.T) {
	h := newHarness(t, func(d *ui.Deps) { d.Client = nil }).open()
	if r := serverRow(t, h); !strings.Contains(r, "gitlab.com  -") {
		t.Fatalf("%q", r)
	}
}

func TestAboutTokenRows(t *testing.T) {
	for _, src := range []string{"keyring", "GITLAB_TOKEN", "glab", "", "evil\x1b[31m"} {
		for _, scope := range []string{"api", "read_api", "", "admin"} {
			for _, write := range []bool{true, false} {
				for _, w := range []int{80, 100, 118, 200} {
					checkTokenRow(t, w, src, scope, write)
				}
			}
		}
	}
}

func checkTokenRow(t *testing.T, width int, src, scope string, write bool) {
	t.Helper()
	h := newHarness(t, func(d *ui.Deps) { d.TokenSource, d.TokenScope, d.CanWrite = src, scope, write }).open()
	wantSrc := src
	if wantSrc == "" || strings.Contains(wantSrc, "evil") {
		wantSrc = "-"
	}
	note := map[bool]string{true: "read and write", false: "read only"}[write]
	wantScope := map[string]string{"api": "api", "read_api": "read_api"}[scope]
	if wantScope == "" {
		wantScope = "scopes unknown"
	}
	got := row(t, h, width, "token")
	// The source and the scope always show whole; the note only where it fits.
	if !regexp.MustCompile(`token {7}`+regexp.QuoteMeta(wantSrc)+` +`+wantScope).MatchString(got) || strings.Contains(got, "…") {
		t.Errorf("%d columns, %q %q write=%v: %q", width, src, scope, write, got)
	}
	if width != 100 && !strings.Contains(got, wantScope+"  "+note) && !strings.Contains(got, wantScope+" "+note) {
		t.Errorf("%d columns: note lost: %q", width, got)
	}
}

func TestAboutDiagnosticsExact(t *testing.T) {
	d := diag{
		build: build{version: "0.5.0-preview", commit: "abc1234", goVersion: "go1.27.4", goos: "linux", goarch: "amd64"}, info: model.ServerInfo{Version: "19.7.0-pre", Enterprise: true},
		scope: "read_api", source: "glab", width: 118, height: 30, term: "xterm-256color", profile: termenv.Ascii, theme: "charcoal-orange",
	}
	got := d.text()
	want := app.Name + " 0.5.0-preview (abc1234) go1.27.4 linux/amd64\ngitlab 19.7.0-pre enterprise · token read_api · glab\nterminal 118x30 xterm-256color ascii · theme charcoal-orange"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// The commit is left out when the version already holds it after a "+".
	d.version = "0.5.0+abc1234"
	if first := lines(d.text())[0]; first != app.Name+" 0.5.0+abc1234 go1.27.4 linux/amd64" {
		t.Errorf("first line %q", first)
	}
	// Unknown server: no edition. Unknown token: "unknown".
	d.info, d.scope, d.source, d.commit = model.ServerInfo{}, "", "", ""
	if got := lines(d.text()); got[1] != "gitlab - · token unknown · unknown" || got[0] != app.Name+" 0.5.0+abc1234 go1.27.4 linux/amd64" {
		t.Errorf("unknown: %q", got)
	}
	d.info = model.ServerInfo{Version: "17.3.1"}
	if got := lines(d.text())[1]; !strings.HasPrefix(got, "gitlab 17.3.1 community · ") {
		t.Errorf("community: %q", got)
	}
}

func TestAboutDiagnosticsViaKey(t *testing.T) {
	h := newHarness(t).open()
	h.Press("y")
	d := h.v.diag()
	lns := lines(d.text())
	if len(h.clip.Got) != 1 || h.LastToast() != "copied diagnostics" || h.LastAction() != telemetry.ActionCopyText || len(lns) != 3 {
		t.Fatalf("copied %q toast %q", h.clip.Got, h.LastToast())
	}
	if lns[0] != app.Name+" 0.5.0-preview (abc1234) go1.27.4 linux/amd64" || lns[1] != "gitlab 19.7.0-pre enterprise · token api · keyring" ||
		lns[2] != "terminal 118x30 xterm-256color truecolor · theme "+theme.Default {
		t.Fatalf("lines %q", lns)
	}
	if h.clip.Got[0] != d.text() {
		t.Fatalf("clipboard %q", h.clip.Got[0])
	}
	// The screen shows exactly what was copied.
	scr := h.Screen(118, 25)
	for _, l := range lns {
		if !strings.Contains(scr, l) {
			t.Errorf("screen lacks %q", l)
		}
	}
	// y works when the diagnostics box is not drawn.
	h.Deliver(ui.ResizeMsg{Width: 80, Height: 19})
	h.Press("y")
	if len(h.clip.Got) != 2 || strings.Contains(h.Screen(80, 19), "diagnostics") {
		t.Fatalf("copied %d, screen:\n%s", len(h.clip.Got), h.Screen(80, 19))
	}
}

func TestAboutDiagnosticsLeakNothing(t *testing.T) {
	secrets := []string{
		"secretctx", "secret.host.example", "secretgroup", "secretproj", "secretuser", "secretperson", "secretterm",
		"secretver", "secretsrc", "secretscope", "secretdl",
	}
	h := newHarness(t, func(d *ui.Deps) {
		d.Context = config.Context{Name: "secretctx", Host: "https://secret.host.example/secretgroup", Project: "secretgroup/secretproj"}
		d.Project = "secretgroup/secretproj"
		d.ConfigPath = "/home/secretuser/.config/x/config.yaml"
		d.DebugLog = "/home/secretuser/state/debug.log"
		d.TokenSource, d.TokenScope = "secretsrc", "secretscope"
		d.Downloads = download.New("/home/secretuser/secretdl", true, 1<<20)
	})
	version := "1.2.3\x1b]52;c;c2VjcmV0\x07 secretver"
	h.fake.ServerInfoFn = func(context.Context) (model.ServerInfo, error) {
		return model.ServerInfo{Version: version, Enterprise: true, Username: "secretperson"}, nil
	}
	leakVersions(t, h, &version)
	version = "1.2.3\x1b]52;c;c2VjcmV0\x07 secretver"
	for _, term := range []string{"xterm\x1b]0;secretterm\x07", "secretterm secretterm", strings.Repeat("secretterm", 4), "-x\nsecretterm", ""} {
		h.env["TERM"] = term
		h.open()
		h.Press("y")
		got := h.clip.Got[len(h.clip.Got)-1]
		for _, s := range secrets {
			if strings.Contains(got, s) {
				t.Errorf("TERM %q: copied text holds %q:\n%s", term, s, got)
			}
		}
		if strings.ContainsAny(got, "\x1b\x07\r\t") || len(lines(got)) != 3 || !strings.Contains(got, " - ") {
			t.Errorf("TERM %q: %q", term, got)
		}
	}
	// A plain TERM passes, since the user would show it anyway.
	h.env["TERM"] = "screen-256color"
	h.Press("y")
	if got := h.clip.Got[len(h.clip.Got)-1]; !strings.Contains(got, " screen-256color truecolor") {
		t.Errorf("TERM dropped: %q", got)
	}
	if themeName("secretproj") != "-" || themeName(theme.Default) != theme.Default {
		t.Error("theme allow-list")
	}
}

func TestAboutCopyFullLink(t *testing.T) {
	for _, w := range []int{80, 118} {
		h := newHarness(t).open()
		h.Deliver(ui.ResizeMsg{Width: w, Height: 25})
		for i, l := range app.Links() {
			h.Press("enter")
			if got := h.clip.Got[len(h.clip.Got)-1]; got != l.URL || h.LastToast() != "copied link" || h.LastAction() != telemetry.ActionCopyText {
				t.Errorf("%d columns, link %d: copied %q toast %q", w, i, got, h.LastToast())
			}
			h.Press("j")
		}
		// The end of the list stays on the last link; k and arrows move too.
		h.Press("down", "up", "up", "up", "up", "k")
		h.Press("enter")
		if got := h.clip.Got[len(h.clip.Got)-1]; got != app.Links()[0].URL {
			t.Errorf("%d columns: first link copied as %q", w, got)
		}
	}
	h := newHarness(t).open()
	h.Press("j")
	if scr := h.Screen(80, 25); !strings.Contains(scr, "▌ issues     https://gitlab.com/yagizkambak/glabby/-/issues") || strings.Contains(scr, "▌ source") {
		t.Fatalf("selection or shortening:\n%s", scr)
	}
}

func TestAboutNoClipboard(t *testing.T) {
	h := newHarness(t, func(d *ui.Deps) { d.Clipboard = nil }).open()
	h.Press("y")
	if h.LastToast() != "clipboard unavailable" {
		t.Fatalf("toast %q", h.LastToast())
	}
}

func TestAboutHiddenKey(t *testing.T) {
	t.Run("without the experiment", hiddenKeyOff)
	t.Run("without a celebrator", hiddenKeyNoPlayer)
	t.Run("alternates and holds while playing", hiddenKeyAlternates)
	t.Run("a busy player advances nothing", hiddenKeyBusy)
	t.Run("reopening keeps the order", hiddenKeyReopen)
	t.Run("not in the hints or on screen", hiddenKeyInvisible)
}

func hiddenKeyOff(t *testing.T) {
	p := &player{dur: time.Second}
	h := newHarness(t, withLabs(p), func(d *ui.Deps) { d.Experiments = nil }).open()
	h.Press("m")
	if len(p.played()) != 0 || len(h.Toasts) != 0 {
		t.Fatalf("played %v toasts %v", p.played(), h.Toasts)
	}
}

func hiddenKeyNoPlayer(t *testing.T) {
	h := newHarness(t, withLabs(nil), func(d *ui.Deps) { d.Celebrator = nil }).open()
	h.Press("m", "m")
	if len(h.Toasts) != 0 {
		t.Fatal(h.Toasts)
	}
}

func hiddenKeyAlternates(t *testing.T) {
	p := &player{dur: 3 * time.Second}
	h := newHarness(t, withLabs(p)).open()
	h.Press("m")
	h.Press("m") // still playing
	h.tick(3*time.Second - time.Nanosecond)
	h.Press("m")
	if got := p.played(); len(got) != 1 || got[0] != ui.CelebrateProduction {
		t.Fatalf("played %v", got)
	}
	h.tick(time.Nanosecond)
	h.Press("m")
	h.Press("m")
	h.tick(3 * time.Second)
	h.Press("m")
	want := []ui.CelebrateKind{ui.CelebrateProduction, ui.CelebrateDecember, ui.CelebrateProduction}
	if got := p.played(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("played %v, want %v", got, want)
	}
	if len(h.Toasts) != 0 || len(h.Notes) != 0 {
		t.Fatalf("toasts %v notes %v", h.Toasts, h.Notes)
	}
}

func hiddenKeyBusy(t *testing.T) {
	p := &player{dur: 3 * time.Second, busy: true}
	h := newHarness(t, withLabs(p)).open()
	h.Press("m", "m")
	p.busy = false
	h.Press("m") // nothing was held for a melody that never started
	h.tick(3 * time.Second)
	h.Press("m")
	if got := p.played(); fmt.Sprint(got) != fmt.Sprint([]ui.CelebrateKind{ui.CelebrateProduction, ui.CelebrateDecember}) {
		t.Fatalf("played %v", got)
	}
}

func hiddenKeyReopen(t *testing.T) {
	p := &player{dur: 3 * time.Second}
	next := new(ui.CelebrateKind)
	open := func() *harness {
		return newHarness(t, withLabs(p), func(d *ui.Deps) { d.MelodyNext = next }).open()
	}
	open().Press("m")
	again := open() // reopened while the first melody still plays
	p.busy = true
	again.Press("m")
	p.busy = false
	again.Press("m")
	if got := p.played(); fmt.Sprint(got) != fmt.Sprint([]ui.CelebrateKind{ui.CelebrateProduction, ui.CelebrateDecember}) {
		t.Fatalf("played %v", got)
	}
}

func hiddenKeyInvisible(t *testing.T) {
	h := newHarness(t, withLabs(&player{dur: time.Second})).open()
	for _, hint := range h.v.Hints() {
		if hint.Key == "m" || strings.Contains(hint.Label, "melod") {
			t.Errorf("hint %+v", hint)
		}
	}
	for _, w := range []int{80, 118} {
		if scr := h.Screen(w, 25); strings.Contains(scr, "melod") || strings.Contains(scr, " m ") {
			t.Errorf("screen mentions the key:\n%s", scr)
		}
	}
}

func TestAboutLateAnswer(t *testing.T) {
	old := newHarness(t)
	old.fake.ServerInfoFn = func(context.Context) (model.ServerInfo, error) {
		return model.ServerInfo{Version: "1.0.0", Username: "olduser"}, nil
	}
	stale := uitest.Msgs(old.v.Init())
	if len(stale) != 1 {
		t.Fatal(stale)
	}
	cur := newHarness(t, func(d *ui.Deps) { d.Context = config.Context{Name: "other", Host: "gitlab.example.com"} })
	cur.Deliver(ui.ResizeMsg{Width: 118, Height: 25})
	fresh := uitest.Msgs(cur.v.Init())
	cur.Deliver(stale...)
	if scr := cur.Screen(118, 25); strings.Contains(scr, "olduser") || strings.Contains(scr, "1.0.0") || !strings.Contains(scr, "loading") {
		t.Fatalf("a late answer of another context landed:\n%s", scr)
	}
	cur.Deliver(fresh...)
	if scr := cur.Screen(118, 25); !strings.Contains(scr, "@someone") || strings.Contains(scr, "olduser") {
		t.Fatalf("own answer lost:\n%s", scr)
	}

	// Same context, but opened again: only the latest request counts.
	h := newHarness(t)
	first := uitest.Msgs(h.v.Init())
	h.fake.ServerInfoFn = func(context.Context) (model.ServerInfo, error) {
		return model.ServerInfo{Version: "2.0.0", Username: "second"}, nil
	}
	second := uitest.Msgs(h.v.Init())
	h.Deliver(second...)
	h.Deliver(first...)
	if scr := h.Screen(118, 25); !strings.Contains(scr, "@second") || strings.Contains(scr, "someone") {
		t.Fatalf("an older answer replaced the newer one:\n%s", scr)
	}
}

func TestAboutNoProject(t *testing.T) {
	h := newHarness(t, func(d *ui.Deps) { d.Project = ""; d.Context.Project = "" }).open()
	scr := h.Screen(118, 25)
	for _, want := range []string{"application", "session", "links", "diagnostics", "@someone"} {
		if !strings.Contains(scr, want) {
			t.Errorf("screen lacks %q", want)
		}
	}
	if got := h.fake.CallNames(); len(got) != 1 {
		t.Fatalf("calls %v", got)
	}
}

func TestAboutHostileServerText(t *testing.T) {
	h := newHarness(t)
	h.fake.ServerInfoFn = func(context.Context) (model.ServerInfo, error) {
		return model.ServerInfo{
			Version:  "9\x1b[2J\x1b]52;c;QQ==\x07" + strings.Repeat("9", 10<<10),
			Username: "x\x1b[2J\x1b]52;c;QQ==\x07\u202e" + strings.Repeat("u", 10<<10),
		}, nil
	}
	h.open()
	for _, w := range []int{80, 118, 200} {
		raw := h.v.View(w, 25)
		if strings.Contains(raw, "\x07") || strings.Contains(raw, "\x1b]") || strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\u202e") {
			t.Errorf("%d columns: control text on screen", w)
		}
		uitest.AssertFits(t, raw, w, 25)
	}
	h.Press("y")
	if got := h.clip.Got[0]; len(got) > 400 || strings.Contains(got, "\x1b") {
		t.Errorf("copied %d bytes: %q", len(got), got)
	}
}

func TestAboutRendersAtWidths(t *testing.T) {
	h := newHarness(t, func(d *ui.Deps) {
		d.ConfigPath = "/home/someone/" + strings.Repeat("deep/", 30) + "config.yaml"
		d.DebugLog = "/very/" + strings.Repeat("long/", 30) + "debug.log"
	}).open()
	for _, w := range []int{80, 100, 118, 200} {
		for _, hgt := range []int{1, 3, 10, 19, 25, 40} {
			uitest.AssertFits(t, h.v.View(w, hgt), w, hgt)
		}
	}
	uitest.CheckScreen(t, h.v.View)
	if err := theme.Apply("ocean-depths"); err != nil {
		t.Fatal(err)
	}
	uitest.CheckScreen(t, h.v.View)
	if scr := h.Screen(118, 25); !strings.Contains(scr, "theme ocean-depths") {
		t.Errorf("theme not shown:\n%s", scr)
	}
}

// shown reports which of words are drawn in scr: a box by its title, "theme" by its line.
func shown(scr string, words ...string) []bool {
	out := make([]bool, len(words))
	for i, w := range words {
		out[i] = strings.Contains(scr, "─ "+w+" ") || (w == "theme" && strings.Contains(scr, "Accent Accent2"))
	}
	return out
}

func TestAboutLayoutDropOrder(t *testing.T) {
	h := newHarness(t).open()
	order := []string{"application", "session", "links", "diagnostics", "files", "theme"}
	for _, tc := range []struct{ height, count int }{
		{1, 0}, {5, 0}, {6, 0}, {7, 1}, {13, 2}, {19, 3}, {25, 4}, {30, 4}, {31, 5}, {33, 5}, {35, 6}, {40, 6},
	} {
		scr := h.Screen(80, tc.height)
		want := make([]bool, len(order))
		for i := range tc.count {
			want[i] = true
		}
		if got := shown(scr, order...); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("80x%d: shown %v, want %v\n%s", tc.height, got, want, scr)
		}
		if len(lines(scr)) > tc.height || strings.Count(scr, "┌") != strings.Count(scr, "└") {
			t.Errorf("80x%d: %d lines or a partial box:\n%s", tc.height, len(lines(scr)), scr)
		}
	}
	for _, tc := range []struct {
		height int
		want   []bool // application, files, diagnostics, theme
	}{
		{18, []bool{true, true, false, false}},
		{19, []bool{true, true, true, false}},
		{22, []bool{true, true, true, false}},
		{23, []bool{true, true, true, true}},
		{25, []bool{true, true, true, true}},
	} {
		if got := shown(h.Screen(118, tc.height), "application", "files", "diagnostics", "theme"); fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("118x%d: %v, want %v", tc.height, got, tc.want)
		}
	}
}

func TestAboutLayoutSpendsSpareLines(t *testing.T) {
	h := newHarness(t).open()
	// 80x19: the badge, then three boxes with no blank line at all.
	if ls := lines(h.Screen(80, 19)); len(ls) != 19 || !strings.Contains(ls[0], app.Name) || !strings.HasPrefix(ls[1], "┌─ application") {
		t.Errorf("80x19:\n%s", h.Screen(80, 19))
	}
	// One spare line goes above the badge, two put one below it as well.
	if ls := lines(h.Screen(80, 26)); ls[0] != "" || !strings.Contains(ls[1], app.Name) || !strings.HasPrefix(ls[2], "┌─ application") {
		t.Errorf("80x26:\n%s", h.Screen(80, 26))
	}
	if ls := lines(h.Screen(80, 27)); ls[0] != "" || ls[2] != "" || !strings.HasPrefix(ls[3], "┌─ application") {
		t.Errorf("80x27:\n%s", h.Screen(80, 27))
	}
}

func TestAboutHintsFit80(t *testing.T) {
	h := newHarness(t).open()
	var pairs [][2]string
	for _, hint := range ui.FitHints(h.v.Hints(), 80) {
		pairs = append(pairs, [2]string{hint.Key, hint.Label})
	}
	want := [][2]string{{"j/k", "links"}, {"enter", "copy link"}, {"y", "copy diagnostics"}}
	// The shell adds its own keys after ours; ours must all survive 80 columns.
	if len(pairs) < len(want) || fmt.Sprint(pairs[:len(want)]) != fmt.Sprint(want) || 1+uitest.HintsWidth(pairs) > 80 {
		t.Errorf("hints at 80 columns: %v", pairs)
	}
	hints := h.v.Hints()
	if hints[0].Key != "j/k" || hints[1].Key != "enter" || hints[2].Key != "y" {
		t.Errorf("order %v", hints)
	}
}

func TestAboutGolden(t *testing.T) {
	for _, c := range []struct{ w, h int }{{118, 25}, {80, 19}} {
		h := newHarness(t).open()
		uitest.Golden(t, fmt.Sprintf("testdata/about_%dx%d.golden", c.w, c.h), h.Screen(c.w, c.h))
	}
}

func TestAboutIgnoresOtherMessages(t *testing.T) {
	h := newHarness(t).open()
	before := h.Screen(118, 25)
	h.Deliver(struct{}{}, tea.WindowSizeMsg{Width: 5, Height: 5}, serverInfoMsg{seq: 99, ctx: "work", info: model.ServerInfo{Username: "intruder"}})
	if h.Screen(118, 25) != before {
		t.Fatal("screen changed")
	}
}

func TestAboutShorten(t *testing.T) {
	const url = "https://gitlab.com/some-group/tools/some-project/-/issues"
	const group = "https://gitlab.com/…/some-project/-/issues"
	const bare = "https://gitlab.com/…/-/issues"
	tests := []struct {
		w    int
		want string
	}{
		{100, url},
		{ansi.StringWidth(url), url},
		{ansi.StringWidth(url) - 1, group},
		{ansi.StringWidth(group), group},
		{ansi.StringWidth(group) - 1, bare},
		{ansi.StringWidth(bare), bare},
		{ansi.StringWidth(bare) - 1, ansi.Truncate(group, ansi.StringWidth(bare)-1, "…")},
	}
	for _, tc := range tests {
		if got := shorten(url, tc.w); got != tc.want || ansi.StringWidth(got) > tc.w {
			t.Errorf("width %d: %q, want %q", tc.w, got, tc.want)
		}
	}
	// The source link has no tail to keep: group, then the cut.
	const src = "https://gitlab.com/some-group/tools/some-project"
	if got := shorten(src, 40); got != "https://gitlab.com/…/some-project" {
		t.Errorf("source: %q", got)
	}
	if got := shorten(src, 20); got != "https://gitlab.com/…" || ansi.StringWidth(got) > 20 {
		t.Errorf("source cut: %q", got)
	}
}

func TestAboutLongHostKeepsTail(t *testing.T) {
	host := strings.Repeat("h", 40) + ".example.com"
	for _, w := range []int{80, 100, 118} {
		h := newHarness(t, func(d *ui.Deps) { d.Context.Host = host }).open()
		r := row(t, h, w, "server")
		if !strings.Contains(r, "  19.7.0-pre Enterprise") || !strings.Contains(r, "hhhh") || !strings.Contains(r, "…") {
			t.Errorf("%d columns: %q", w, r)
		}
	}
}

// leakVersions makes the server answer with versions that look like a host, a
// user or a token, and checks that none of them is copied.
func leakVersions(t *testing.T, h *harness, version *string) {
	t.Helper()
	for _, v := range []string{"gitlab.acme-internal.corp", "alice", "glpat-fake-token-0000"} {
		*version = v
		h.open()
		h.Press("y")
		if got := h.clip.Got[len(h.clip.Got)-1]; strings.Contains(got, v) || !strings.Contains(got, "gitlab - · token") {
			t.Errorf("version %q: copied %q", v, got)
		}
	}
}
