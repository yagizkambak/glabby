package about

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/experiments"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

var epoch = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

// player is a Celebrator that records what it was asked to play.
type player struct {
	mu    sync.Mutex
	kinds []ui.CelebrateKind
	dur   time.Duration
	busy  bool // answer (0, false) like a player that still plays
}

func (p *player) Play(k ui.CelebrateKind) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy {
		return 0, false
	}
	p.kinds = append(p.kinds, k)
	return p.dur, true
}

func (p *player) played() []ui.CelebrateKind {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ui.CelebrateKind(nil), p.kinds...)
}

// harness drives one view against a fake client.
type harness struct {
	*viewtest.Driver
	t    *testing.T
	v    *View
	fake *gitlabtest.Fake
	clip *viewtest.Clip
	now  time.Time
	env  map[string]string
}

func (h *harness) tick(d time.Duration) { h.now = h.now.Add(d) }

func goodInfo() model.ServerInfo {
	return model.ServerInfo{Version: "19.7.0-pre", Enterprise: true, Username: "someone"}
}

// newHarness builds the view with modify applied to the dependencies. The
// terminal is 118x30 with TERM xterm-256color and true colour.
func newHarness(t *testing.T, modify ...func(*ui.Deps)) *harness {
	t.Helper()
	t.Cleanup(func() { _ = theme.Apply("") })
	h := &harness{t: t, clip: &viewtest.Clip{}, now: epoch, env: map[string]string{"TERM": "xterm-256color"}}
	h.fake = &gitlabtest.Fake{ServerInfoFn: func(context.Context) (model.ServerInfo, error) { return goodInfo(), nil }}
	d := ui.Deps{
		Client: h.fake, Context: config.Context{Name: "work", Host: "GitLab.com"}, Project: "shop/shop-api",
		CanWrite: true, Clipboard: h.clip, TokenSource: "keyring", TokenScope: "api",
		ConfigPath: "/etc/gl/config.yaml", DebugLog: "",
	}
	for _, m := range modify {
		m(&d)
	}
	h.v = newView(d, func() time.Time { return h.now })
	h.v.build = build{version: "0.5.0-preview", commit: "abc1234", goVersion: "go1.27.4", goos: "linux", goarch: "amd64"}
	h.v.getenv = func(k string) string { return h.env[k] }
	h.v.banner = nil // the layout and the goldens do not depend on the app name
	h.v.profile = func() termenv.Profile { return termenv.TrueColor }
	h.Driver = &viewtest.Driver{View: h.v}
	return h
}

// open runs Init, delivers the answer and sizes the terminal 118x30.
func (h *harness) open() *harness {
	h.Open()
	h.Deliver(ui.ResizeMsg{Width: 118, Height: 25})
	return h
}

func withLabs(p *player) func(*ui.Deps) {
	return func(d *ui.Deps) {
		d.Experiments = map[string]bool{experiments.Celebrate: true}
		d.Celebrator = p
	}
}
