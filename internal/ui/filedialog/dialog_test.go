package filedialog

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

var epoch = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func sampleArts() []model.Artifact {
	return []model.Artifact{
		{Name: "artifacts.zip", Type: "archive", Size: 88_246_477, ExpireAt: epoch.Add(3*24*time.Hour + time.Hour)},
		{Name: "test-results.xml.gz", Type: "junit", Size: 17_613, ExpireAt: epoch.Add(3*24*time.Hour + time.Hour)},
		{Name: "coverage.xml.gz", Type: "cobertura", Size: 41_984, ExpireAt: epoch.Add(-time.Hour)},
	}
}

func target() Target {
	return Target{Project: "x/shop-api", JobName: "package", JobID: 18455, Status: model.StatusSuccess}
}

type env struct {
	deps ui.Deps
	fake *gitlabtest.Fake
	mgr  *download.Manager
	home string
	ctxs chan context.Context // the context of each download `blocked` started
}

// newEnv builds deps with a manager saving into <home>/Downloads.
func newEnv(t *testing.T, arts []model.Artifact, listErr error) env {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	fake := &gitlabtest.Fake{
		ListJobArtifactsFn: func(context.Context, string, int) ([]model.Artifact, error) { return arts, listErr },
		DownloadArtifactFn: func(_ context.Context, _ string, _ int, _ model.Artifact, _ int64) (gitlab.ArtifactStream, error) {
			return gitlab.ArtifactStream{Body: io.NopCloser(strings.NewReader("data")), Size: 4}, nil
		},
	}
	mgr := download.New(filepath.Join(home, "Downloads"), false, 1<<30)
	t.Cleanup(mgr.Close)
	deps := ui.Deps{Client: fake, Context: config.Context{Host: "gitlab.com"}, Project: "x/shop-api", Downloads: mgr}
	return env{deps: deps, fake: fake, mgr: mgr, home: home, ctxs: make(chan context.Context, 8)}
}

// feed runs cmd and gives every message to the dialog; it returns the others.
func feed(d *Dialog, cmd tea.Cmd) []tea.Msg {
	var rest []tea.Msg
	for _, m := range uitest.Msgs(cmd) {
		if !d.Update(m) {
			rest = append(rest, m)
		}
	}
	return rest
}

func opened(t *testing.T, e env) *Dialog {
	t.Helper()
	d := &Dialog{now: func() time.Time { return epoch }}
	if rest := feed(d, d.Open(e.deps, Artifacts(e.deps, target()))); len(rest) != 0 {
		t.Fatalf("unexpected messages %v", rest)
	}
	if !d.Active() {
		t.Fatal("dialog not active after load")
	}
	return d
}

func TestDialogOpenGuards(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	noMgr := e.deps
	noMgr.Downloads = nil
	cases := []struct {
		name string
		deps ui.Deps
		tg   Target
		want string
	}{
		{"nil manager", noMgr, target(), "downloads unavailable"},
		{"bridge", e.deps, Target{JobID: 5, Bridge: true}, "bridge jobs have no artifacts"},
		{"no id", e.deps, Target{}, "no artifacts"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := &Dialog{}
			msgs := uitest.Msgs(d.Open(c.deps, Artifacts(c.deps, c.tg)))
			if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: c.want}) || d.Active() || d.View(100) != "" {
				t.Fatalf("msgs=%v active=%v", msgs, d.Active())
			}
		})
	}
	if n := len(e.fake.CallNames()); n != 0 {
		t.Fatalf("guards made %d requests", n)
	}
}

func TestDialogEmptyListCloses(t *testing.T) {
	e := newEnv(t, nil, nil)
	d := &Dialog{}
	rest := feed(d, d.Open(e.deps, Artifacts(e.deps, target())))
	if d.Active() || len(rest) != 1 || rest[0] != (ui.ToastMsg{Text: "no artifacts"}) {
		t.Fatalf("active=%v rest=%v", d.Active(), rest)
	}
}

func TestDialogListError(t *testing.T) {
	e := newEnv(t, nil, errors.New("boom\x1b[31m"))
	d := opened(t, e)
	raw := d.View(100)
	out := uitest.Strip(raw)
	if !strings.Contains(out, "⚠ boom") || strings.Contains(raw, "\x1b") {
		t.Fatalf("error not shown:\n%s", out)
	}
	if cmd := d.Key(uitest.Key("enter")); cmd != nil || !d.Active() {
		t.Fatal("enter must do nothing on an error")
	}
	d.Key(uitest.Key("esc"))
	if d.Active() {
		t.Fatal("esc must close")
	}
}

func TestDialogLoadsAndSelects(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	d := &Dialog{now: func() time.Time { return epoch }}
	cmd := d.Open(e.deps, Artifacts(e.deps, target()))
	if out := uitest.Strip(d.View(100)); !strings.Contains(out, "loading artifacts…") {
		t.Fatalf("no loading state:\n%s", out)
	}
	feed(d, cmd)
	if out := uitest.Strip(d.View(100)); !strings.Contains(out, "▌ artifacts.zip") || !strings.Contains(out, "→ ~/Downloads/shop-api-package-18455.zip") {
		t.Fatalf("first row not selected:\n%s", out)
	}
	d.Key(uitest.Key("j"))
	d.Key(uitest.Key("down"))
	d.Key(uitest.Key("j"))
	out := uitest.Strip(d.View(100))
	if !strings.Contains(out, "▌ coverage.xml.gz") {
		t.Fatalf("selection did not stop at the last row:\n%s", out)
	}
	d.Key(uitest.Key("k"))
	if !strings.Contains(uitest.Strip(d.View(100)), "▌ test-results.xml.gz") {
		t.Fatal("k did not move up")
	}
	for _, k := range []string{"y", "c"} {
		if d.Key(uitest.Key(k)) != nil {
			t.Fatalf("key %q must do nothing", k)
		}
	}
	if h := d.Hints(); len(h) != 3 || h[0].Key != "enter" || h[0].Disabled {
		t.Fatalf("hints %v", h)
	}
}

func TestDialogScrollsPastTenRows(t *testing.T) {
	var arts []model.Artifact
	for i := range 15 {
		arts = append(arts, model.Artifact{Name: "f" + string(rune('a'+i)) + ".txt", Type: "archive", Size: 1})
	}
	e := newEnv(t, arts, nil)
	d := opened(t, e)
	if n := strings.Count(d.View(100), "\n") + 1; n > maxRows+9 {
		t.Fatalf("%d lines", n)
	}
	for range 14 {
		d.Key(uitest.Key("j"))
	}
	out := uitest.Strip(d.View(100))
	if !strings.Contains(out, "▌ fo.txt") || strings.Contains(out, "fa.txt") {
		t.Fatalf("list did not scroll:\n%s", out)
	}
}

func TestDialogWarningsDisableEnter(t *testing.T) {
	small := download.New(filepath.Join(t.TempDir(), "Downloads"), false, 1000)
	missing := download.New(filepath.Join(t.TempDir(), "gone"), true, 1<<30)
	cases := []struct {
		name string
		mgr  *download.Manager
		sel  int
		want string
	}{
		{"expired", nil, 2, "⚠ expired: GitLab no longer stores this file"},
		{"too large", small, 0, "⚠ larger than download_max_size (1000 B)"},
		{"missing dir", missing, 1, "⚠ download_dir does not exist: /"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { checkWarning(t, c.mgr, c.sel, c.want) })
	}
}

func checkWarning(t *testing.T, mgr *download.Manager, sel int, want string) {
	t.Helper()
	e := newEnv(t, sampleArts(), nil)
	if mgr != nil {
		e.deps.Downloads = mgr
	}
	d := opened(t, e)
	for range sel {
		d.Key(uitest.Key("j"))
	}
	out := uitest.Strip(d.View(100))
	if !strings.Contains(out, want) || strings.Contains(out, "→") {
		t.Fatalf("no warning:\n%s", out)
	}
	if cmd := d.Key(uitest.Key("enter")); cmd != nil || !d.Active() {
		t.Fatal("enter must be disabled")
	}
	if !d.Hints()[0].Disabled {
		t.Fatal("hint not disabled")
	}
}

func TestDialogEnterDownloads(t *testing.T) {
	cases := []struct {
		name  string
		fn    func(*gitlabtest.Fake)
		want  ui.NotifyMsg
		toast string
	}{
		{"saved", nil, ui.NotifyMsg{Text: "saved ~/Downloads/shop-api-package-18455.zip", OK: true}, ""},
		{"failed", func(f *gitlabtest.Fake) {
			f.DownloadArtifactFn = func(context.Context, string, int, model.Artifact, int64) (gitlab.ArtifactStream, error) {
				return gitlab.ArtifactStream{}, errors.New("server said no")
			}
		}, ui.NotifyMsg{Text: "download failed: server said no"}, ""},
		{"canceled", func(f *gitlabtest.Fake) {
			f.DownloadArtifactFn = func(context.Context, string, int, model.Artifact, int64) (gitlab.ArtifactStream, error) {
				return gitlab.ArtifactStream{}, download.ErrCanceled
			}
		}, ui.NotifyMsg{}, "download canceled"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, sampleArts(), nil)
			if c.fn != nil {
				c.fn(e.fake)
			}
			d := opened(t, e)
			cmd := d.Key(uitest.Key("enter"))
			if d.Active() || cmd == nil {
				t.Fatalf("active=%v cmd=%v", d.Active(), cmd)
			}
			got := uitest.Msgs(cmd)
			want := tea.Msg(c.want)
			if c.toast != "" {
				want = ui.ToastMsg{Text: c.toast}
			}
			if len(got) != 1 || got[0] != want {
				t.Fatalf("got %v want %v", got, want)
			}
		})
	}
}

func TestDialogShowsSavedAfterDownload(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	d := opened(t, e)
	uitest.Msgs(d.Key(uitest.Key("enter")))
	d2 := opened(t, e)
	if out := uitest.Strip(d2.View(100)); !strings.Contains(out, "✓ saved") {
		t.Fatalf("no saved mark:\n%s", out)
	}
}

// blocked starts a download that stays open until release is closed.
func blocked(t *testing.T, e env, total int64) (release func()) {
	t.Helper()
	pr, pw := io.Pipe()
	e.fake.DownloadArtifactFn = func(ctx context.Context, _ string, _ int, _ model.Artifact, _ int64) (gitlab.ArtifactStream, error) {
		e.ctxs <- ctx
		return gitlab.ArtifactStream{Body: pr, Size: total}, nil
	}
	var wg sync.WaitGroup
	wg.Add(1)
	d := opened(t, e)
	cmd := d.Key(uitest.Key("enter"))
	go func() { defer wg.Done(); uitest.Msgs(cmd) }()
	go func() { _, _ = pw.Write(make([]byte, 35_000)) }()
	waitFor(t, func() bool {
		p, ok := e.mgr.Progress()
		return ok && p.Done == 35_000
	})
	t.Cleanup(func() { _ = pw.Close(); e.mgr.Cancel(); wg.Wait() })
	return func() { e.mgr.Cancel(); wg.Wait() }
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); runtime.Gosched() {
		if ok() {
			return
		}
	}
	t.Fatal("timeout")
}

func TestDialogCancelFlow(t *testing.T) {
	e := newEnv(t, []model.Artifact{{Name: "artifacts.zip", Type: "archive"}}, nil)
	release := blocked(t, e, -1)
	if h := Hint(e.deps); h != (ui.Hint{Key: "d", Label: "cancel download", Prio: 2}) {
		t.Fatalf("hint %v", h)
	}
	d := &Dialog{}
	if cmd := d.Open(e.deps, Artifacts(e.deps, target())); cmd != nil || !d.Active() {
		t.Fatal("running download must open the cancel dialog")
	}
	out := uitest.Strip(d.View(118))
	for _, want := range []string{"Cancel download?", "artifacts.zip · 34.2 KiB", "The partial file is removed.", "[y/enter] Cancel download   [n/esc] Keep"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	d.Key(uitest.Key("n"))
	if d.Active() {
		t.Fatal("n must close")
	}
	d.Open(e.deps, Artifacts(e.deps, target()))
	d.Key(uitest.Key("y"))
	waitFor(t, func() bool { _, ok := e.mgr.Progress(); return !ok })
	release()
	if d.Active() {
		t.Fatal("y must close")
	}
	if h := Hint(e.deps); h.Label != "download" {
		t.Fatalf("hint %v", h)
	}
}

func TestDialogCancelClosesWhenDone(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	release := blocked(t, e, 70_000)
	d := &Dialog{}
	d.Open(e.deps, Artifacts(e.deps, target()))
	if out := uitest.Strip(d.View(118)); !strings.Contains(out, "50% of 68.4 KiB") {
		t.Fatalf("no percentage:\n%s", out)
	}
	release()
	waitFor(t, func() bool { _, ok := e.mgr.Progress(); return !ok })
	if d.Update(ui.TickMsg{}); d.mode != idle {
		t.Fatal("tick must close the dialog once the download ended")
	}
	d.Open(e.deps, Artifacts(e.deps, target())) // idle manager: loads the list instead
	if d.mode != loading {
		t.Fatal("expected the list")
	}
}

func TestDialogCancelViewClosesWhenIdle(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	release := blocked(t, e, -1)
	d := &Dialog{}
	d.Open(e.deps, Artifacts(e.deps, target()))
	release()
	waitFor(t, func() bool { _, ok := e.mgr.Progress(); return !ok })
	if d.View(100) != "" || d.mode != idle {
		t.Fatal("view must close the finished cancel dialog")
	}
}

func TestDialogStaleList(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	d := &Dialog{now: func() time.Time { return epoch }}
	first := d.Open(e.deps, Artifacts(e.deps, Target{Project: "x/a", JobName: "old", JobID: 1, Status: model.StatusFailed}))
	second := d.Open(e.deps, Artifacts(e.deps, target()))
	e.fake.ListJobArtifactsFn = func(context.Context, string, int) ([]model.Artifact, error) {
		return []model.Artifact{{Name: "stale.zip", Type: "archive", Size: 1}}, nil
	}
	feed(d, first)
	if out := uitest.Strip(d.View(100)); strings.Contains(out, "stale.zip") || !strings.Contains(out, "loading artifacts…") {
		t.Fatalf("old list accepted:\n%s", out)
	}
	e.fake.ListJobArtifactsFn = func(context.Context, string, int) ([]model.Artifact, error) { return sampleArts(), nil }
	feed(d, second)
	if !strings.Contains(uitest.Strip(d.View(100)), "artifacts.zip") {
		t.Fatal("current list ignored")
	}
}

func TestDialogHostileNames(t *testing.T) {
	arts := []model.Artifact{{Name: "evil\x1b]0;pwn\x07\x1b[2Jname.zip", Type: "ar\x1b[31mchive", Size: 5}}
	e := newEnv(t, arts, nil)
	d := opened(t, e)
	out := d.View(100)
	if strings.Contains(out, "\x1b]") || strings.Contains(out, "\x1b[2J") || strings.Contains(out, "\x07") {
		t.Fatalf("escape sequence leaked: %q", out)
	}
	uitest.AssertFits(t, out, 100, 30)
}

func TestDialogMakesOneRequest(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	d := opened(t, e)
	for _, k := range []string{"j", "k", "down", "up"} {
		d.Key(uitest.Key(k))
		d.View(100)
		d.Update(ui.TickMsg{})
	}
	if n := countCalls(e.fake, "ListJobArtifacts"); n != 1 {
		t.Fatalf("%d list requests", n)
	}
}

func countCalls(f *gitlabtest.Fake, name string) int {
	n := 0
	for _, c := range f.CallNames() {
		if c == name {
			n++
		}
	}
	return n
}

func TestDialogNoDiskAccessAfterLoad(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	dir := filepath.Join(t.TempDir(), "dl")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	e.deps.Downloads = download.New(dir, true, 1<<30)
	d := opened(t, e)
	before := d.View(100)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if after := d.View(100); after != before {
		t.Fatalf("render changed after the directory vanished:\n%s\n%s", before, after)
	}
	for _, k := range []string{"j", "k"} {
		d.Key(uitest.Key(k))
		d.View(100)
	}
	if out := d.View(100); out != before || strings.Contains(out, "⚠") {
		t.Fatalf("navigation re-read the disk:\n%s", out)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("dialog recreated the directory")
	}
}

func TestDialogOtherTargetErrorIsWarning(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	e.deps.Downloads = download.New("relative/dir", true, 1<<30)
	d := opened(t, e)
	if raw := d.View(100); strings.Contains(raw, "\x1b") || !strings.Contains(uitest.Strip(raw), "⚠ download_dir must be an absolute path") {
		t.Fatalf("no warning:\n%s", raw)
	}
}

func TestDialogListHasTimeout(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	var left time.Duration
	e.fake.ListJobArtifactsFn = func(ctx context.Context, _ string, _ int) ([]model.Artifact, error) {
		dl, ok := ctx.Deadline()
		if ok {
			left = time.Until(dl)
		}
		return sampleArts(), nil
	}
	opened(t, e)
	if left <= 25*time.Second || left > listTimeout {
		t.Fatalf("deadline in %v", left)
	}
}

func TestDialogSanitisesDirectoryName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a control character is not a valid file name there")
	}
	e := newEnv(t, sampleArts(), nil)
	dir := filepath.Join(t.TempDir(), "a\x1b[2Jb\nc")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	e.deps.Downloads = download.New(dir, true, 1<<30)
	d := opened(t, e)
	raw := d.View(118)
	if strings.Contains(raw, "\x1b") || len(strings.Split(raw, "\n")) != 12 {
		t.Fatalf("target line not sanitised: %q", raw)
	}
	msgs := uitest.Msgs(d.Key(uitest.Key("enter")))
	n, ok := msgs[0].(ui.NotifyMsg)
	if !ok || !n.OK || strings.ContainsAny(n.Text, "\x1b\n") || !strings.HasPrefix(n.Text, "saved ") {
		t.Fatalf("saved toast %+v", msgs)
	}
}

func TestDialogFailedToastIsSanitised(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	e.fake.DownloadArtifactFn = func(context.Context, string, int, model.Artifact, int64) (gitlab.ArtifactStream, error) {
		return gitlab.ArtifactStream{}, errors.New("bad\x1b[2J\nnews")
	}
	d := opened(t, e)
	n := uitest.Msgs(d.Key(uitest.Key("enter")))[0].(ui.NotifyMsg)
	if strings.ContainsAny(n.Text, "\x1b\n") {
		t.Fatalf("%q", n.Text)
	}
}

func TestDialogCancelsTheListRequest(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	ctxs := make(chan context.Context, 4)
	e.fake.ListJobArtifactsFn = func(ctx context.Context, _ string, _ int) ([]model.Artifact, error) {
		ctxs <- ctx
		<-ctx.Done()
		return nil, nil // an empty list that must not toast
	}
	d := &Dialog{}
	cmd := d.Open(e.deps, Artifacts(e.deps, target()))
	got := make(chan []tea.Msg, 1)
	go func() { got <- uitest.Msgs(cmd) }()
	ctx := <-ctxs
	d.Key(uitest.Key("esc"))
	msgs := <-got
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("esc did not cancel the list request")
	}
	for _, m := range msgs {
		if _, isToast := m.(ui.ToastMsg); isToast {
			t.Fatalf("canceled list toasted: %v", msgs)
		}
	}
	// reopening cancels the previous request too
	cmd = d.Open(e.deps, Artifacts(e.deps, target()))
	go func() { got <- uitest.Msgs(cmd) }()
	ctx = <-ctxs
	d.Open(e.deps, Artifacts(e.deps, target()))
	if msgs = <-got; !errors.Is(ctx.Err(), context.Canceled) || len(msgs) != 1 {
		t.Fatalf("reopen kept the old request: %v", msgs)
	}
	d.Key(uitest.Key("esc"))
}

func TestDialogListStopsOnCancel(t *testing.T) {
	e := newEnv(t, nil, nil)
	d := &Dialog{}
	e.fake.ListJobArtifactsFn = func(context.Context, string, int) ([]model.Artifact, error) {
		d.Key(uitest.Key("esc")) // the list arrives after the dialog was closed
		return sampleArts(), nil
	}
	cmd := d.Open(e.deps, Artifacts(e.deps, target()))
	var got listMsg
	for _, m := range uitest.Msgs(cmd) {
		if lm, ok := m.(listMsg); ok {
			got = lm
		}
	}
	if len(got.items) != 0 || len(got.paths) != 0 || len(got.perrs) != 0 {
		t.Fatalf("partial list after cancel: %+v", got)
	}
}

func TestDialogCancelQuestionIsPinned(t *testing.T) {
	e := newEnv(t, []model.Artifact{{Name: "artifacts.zip", Type: "archive"}}, nil)
	releaseA := blocked(t, e, -1)
	<-e.ctxs
	d := &Dialog{}
	d.Open(e.deps, Artifacts(e.deps, target()))
	releaseA()
	waitFor(t, func() bool { _, ok := e.mgr.Progress(); return !ok })
	releaseB := blocked(t, e, -1)
	defer releaseB()
	ctxB := <-e.ctxs
	if d.Update(ui.TickMsg{}); d.mode != idle {
		t.Fatal("the question stayed open for another download")
	}
	d.mode, d.dlID = canceling, 1 // a question that missed the tick
	d.Key(uitest.Key("y"))
	if ctxB.Err() != nil { // CancelID cancels synchronously
		t.Fatal("y canceled a download the question was not about")
	}
	if _, running := e.mgr.Progress(); !running {
		t.Fatal("y canceled a download the question was not about")
	}
	if d.mode != idle {
		t.Fatal("the question must close when its download is gone")
	}
}

func TestDialogEnterRechecksExpiry(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	now := epoch
	d := &Dialog{now: func() time.Time { return now }}
	feed(d, d.Open(e.deps, Artifacts(e.deps, target())))
	now = epoch.Add(4 * 24 * time.Hour)
	if cmd := d.Key(uitest.Key("enter")); cmd != nil {
		t.Fatal("enter downloaded an expired file")
	}
	if out := uitest.Strip(d.View(100)); !strings.Contains(out, "⚠ expired: GitLab no longer stores this file") {
		t.Fatalf("no warning:\n%s", out)
	}
}

func TestDialogTickRefreshesWarning(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	now := epoch
	d := &Dialog{now: func() time.Time { return now }}
	feed(d, d.Open(e.deps, Artifacts(e.deps, target())))
	now = epoch.Add(4 * 24 * time.Hour)
	d.Update(ui.TickMsg{})
	if !d.Hints()[0].Disabled || !strings.Contains(uitest.Strip(d.View(100)), "⚠ expired") {
		t.Fatal("tick did not refresh the warning")
	}
}

// blockedList is a source whose list request runs until its context ends.
func blockedList(started chan<- struct{}, ctxErr *error) Source {
	return Source{Title: "T", Empty: "no files", List: func(ctx context.Context) ([]Item, error) {
		close(started)
		<-ctx.Done()
		*ctxErr = ctx.Err()
		return nil, nil
	}}
}

func TestDialogSwallowsKeysAfterTheQuestionClosesItself(t *testing.T) {
	e := newEnv(t, []model.Artifact{{Name: "artifacts.zip", Type: "archive"}}, nil)
	now := epoch
	release := blocked(t, e, -1)
	d := &Dialog{now: func() time.Time { return now }}
	d.Open(e.deps, Artifacts(e.deps, target()))
	release()
	waitFor(t, func() bool { _, ok := e.mgr.Progress(); return !ok })
	if d.Update(ui.TickMsg{}); d.mode != idle {
		t.Fatal("the question must close with its download")
	}
	for _, k := range []string{"esc", "enter", "n", "y"} {
		if !d.Active() {
			t.Fatalf("a %q right after the close must still be captured", k)
		}
		if cmd := d.Key(uitest.Key(k)); cmd != nil {
			t.Fatalf("%q produced a command", k)
		}
	}
	now = now.Add(299 * time.Millisecond)
	if !d.Active() {
		t.Fatal("the window ended early")
	}
	if d.Shown() || d.View(80) != "" {
		t.Fatal("the dialog must not be drawn while it only swallows keys")
	}
	now = now.Add(2 * time.Millisecond)
	if d.Active() {
		t.Fatal("the window must end after 300 ms")
	}
}

func TestDialogAnsweredQuestionDoesNotSwallow(t *testing.T) {
	e := newEnv(t, []model.Artifact{{Name: "artifacts.zip", Type: "archive"}}, nil)
	release := blocked(t, e, -1)
	defer release()
	d := &Dialog{now: func() time.Time { return epoch }}
	d.Open(e.deps, Artifacts(e.deps, target()))
	d.Key(uitest.Key("n"))
	if d.Active() {
		t.Fatal("a key typed for the question must not open a swallow window")
	}
}

func TestDialogContextSwitchDropsTheListRequest(t *testing.T) {
	e := newEnv(t, nil, nil)
	gone := make(chan struct{})
	deps := e.deps
	deps.Gone = gone
	started := make(chan struct{})
	var ctxErr error
	d := &Dialog{}
	cmd := d.Open(deps, blockedList(started, &ctxErr))
	var msgs []tea.Msg
	done := make(chan struct{})
	go func() { msgs = uitest.Msgs(cmd); close(done) }()
	<-started
	close(gone)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the request kept running after the switch")
	}
	if ctxErr == nil {
		t.Fatal("the request was not canceled")
	}
	for _, m := range msgs {
		if _, ok := m.(ui.ToastMsg); ok {
			t.Fatalf("a late answer toasted into the new context: %v", msgs)
		}
	}
}

func TestDialogLateEmptyAnswerAfterSwitchToastsNothing(t *testing.T) {
	e := newEnv(t, nil, nil)
	gone := make(chan struct{})
	deps := e.deps
	deps.Gone = gone
	d := &Dialog{}
	src := Source{Title: "T", Empty: "no files", List: func(context.Context) ([]Item, error) {
		close(gone) // the switch lands while the request is answering
		return nil, nil
	}}
	for _, m := range uitest.Msgs(d.Open(deps, src)) {
		if _, ok := m.(ui.ToastMsg); ok {
			t.Fatalf("toast after the switch: %v", m)
		}
	}
}

func TestDialogListErrorOffersOnlyEsc(t *testing.T) {
	e := newEnv(t, nil, errors.New("boom"))
	d := opened(t, e)
	if h := d.Hints(); len(h) != 1 || h[0].Key != "esc" {
		t.Fatalf("hints %v", h)
	}
	if out := uitest.Strip(d.View(100)); strings.Contains(out, "[j/k]") || strings.Contains(out, "[enter]") || !strings.Contains(out, "[esc] Close") {
		t.Fatalf("actions offer keys that do nothing:\n%s", out)
	}
}
