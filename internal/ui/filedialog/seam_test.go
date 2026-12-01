package filedialog

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// host is a minimal view that embeds the dialog like the three real views.
type host struct {
	d    Dialog
	deps ui.Deps
}

func (h *host) Init() tea.Cmd { return nil }
func (h *host) Update(m tea.Msg) (ui.View, tea.Cmd) {
	if h.d.Update(m) {
		return h, nil
	}
	if k, ok := m.(tea.KeyMsg); ok {
		if h.d.Active() {
			return h, h.d.Key(k)
		}
		if k.String() == "d" {
			return h, h.d.Open(h.deps, Artifacts(h.deps, target()))
		}
	}
	return h, nil
}
func (h *host) View(w, _ int) string        { return "host\n" + h.d.View(w) }
func (h *host) Title() string               { return "jobs" }
func (h *host) Hints() []ui.Hint            { return []ui.Hint{{Key: "q", Label: "quit"}} }
func (h *host) Subscriptions() []poller.Job { return nil }

type nosub struct{}

func (nosub) Set([]poller.Job) {}

type rig struct {
	s    *ui.Shell
	cur  *host
	dir  string
	mgr  *download.Manager
	all  []*host
	fake *gitlabtest.Fake
}

func key(r string) tea.KeyMsg {
	if r == "enter" {
		return tea.KeyMsg{Type: tea.KeyEnter}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)}
}

// newRig wires a real gitlab.Client (httptest server) -> manager -> dialog -> shell.
func newRig(t *testing.T, arts []model.Artifact, h http.HandlerFunc) *rig {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := gitlab.New(srv.URL, "glpat-x", gitlab.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mgr := download.New(dir, true, 1<<20)
	t.Cleanup(mgr.Close)
	r := &rig{dir: dir, mgr: mgr}
	r.fake = &gitlabtest.Fake{
		ListJobArtifactsFn: func(context.Context, string, int) ([]model.Artifact, error) { return arts, nil },
		DownloadArtifactFn: func(ctx context.Context, p string, id int, a model.Artifact, l int64) (gitlab.ArtifactStream, error) {
			return c.DownloadArtifact(ctx, p, id, a, l)
		},
	}
	deps := ui.Deps{Client: r.fake, Context: config.Context{Name: "w", Host: "gitlab.test"}, Project: "x/shop-api", Downloads: mgr}
	mod := ui.Module{Name: "jobs", NeedsProject: true, New: func(d ui.Deps) ui.View {
		h := &host{deps: d}
		r.cur = h
		r.all = append(r.all, h)
		return h
	}}
	r.s = ui.NewShell(deps, []ui.Module{mod}, "jobs", nosub{})
	r.s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return r
}

// send delivers msg to the shell and follows every command it returns, except
// that a command of a blocking download is handed back through the channel.
func (r *rig) send(msg tea.Msg) {
	_, cmd := r.s.Update(msg)
	for _, m := range uitest.Msgs(cmd) {
		r.send(m)
	}
}

func (r *rig) screen() string { return ansi.Strip(r.s.View()) }

func (r *rig) files(t *testing.T) []string {
	t.Helper()
	es, err := os.ReadDir(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func gz(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return b.Bytes()
}

// runDialog drives d/enter through the current host and returns the final toast text.
func (r *rig) runDialog(t *testing.T) string {
	t.Helper()
	r.send(key("d"))
	if !r.cur.d.Active() {
		t.Fatalf("dialog did not open:\n%s", r.screen())
	}
	// enter returns the download command; run it and feed the result to the shell
	_, cmd := r.s.Update(key("enter"))
	for _, m := range uitest.Msgs(cmd) {
		r.send(m)
	}
	return r.screen()
}

func TestSeamServerToToast(t *testing.T) {
	raw := gz(t, "<testsuites/>")
	cases := []struct {
		name    string
		art     model.Artifact
		h       http.HandlerFunc
		toast   string
		files   int
		content []byte
	}{
		{
			name: "ignored file_type: archive returned as junit",
			art:  model.Artifact{Name: "r.xml.gz", Type: "junit", Size: 20},
			h: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "900")
				_, _ = w.Write(bytes.Repeat([]byte("z"), 900))
			},
			toast: "download failed",
		},
		{
			name: "short body",
			art:  model.Artifact{Name: "a.zip", Type: "archive", Size: 100},
			h: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100")
				_, _ = w.Write([]byte("only ten b"))
				panic(http.ErrAbortHandler)
			},
			toast: "download failed",
		},
		{
			name: "gzip content-encoding keeps the bytes",
			art:  model.Artifact{Name: "r.xml.gz", Type: "junit", Size: int64(len(raw))},
			h: func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Accept-Encoding") != "identity" || r.URL.Query().Get("file_type") != "junit" {
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
				_, _ = w.Write(raw)
			},
			toast: "saved", files: 1, content: raw,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, []model.Artifact{tc.art}, tc.h)
			checkSeam(t, r, r.runDialog(t), tc.toast, tc.files, tc.content)
		})
	}
}

func checkSeam(t *testing.T, r *rig, out, toast string, files int, content []byte) {
	t.Helper()
	if !strings.Contains(out, toast) {
		t.Fatalf("toast %q missing:\n%s", toast, out)
	}
	got := r.files(t)
	if len(got) != files {
		t.Fatalf("files = %v, want %d", got, files)
	}
	if content != nil {
		b, _ := os.ReadFile(filepath.Join(r.dir, got[0]))
		if !bytes.Equal(b, content) {
			t.Fatalf("content changed: %d bytes, want %d", len(b), len(content))
		}
	}
	if strings.Contains(out, "glpat-") {
		t.Fatal("token on screen")
	}
}

// slowServer holds each download open until release is closed.
type slowServer struct {
	started chan struct{}
	release chan struct{} // gate of the first request
	second  chan struct{} // gate of every later request
	n       atomic.Int32
}

func (s *slowServer) handler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Length", "10")
	_, _ = w.Write([]byte("01234"))
	w.(http.Flusher).Flush()
	s.started <- struct{}{}
	if s.n.Add(1) == 1 {
		<-s.release
	} else {
		<-s.second
	}
	_, _ = w.Write([]byte("56789"))
}

func waitMsg(t *testing.T, ch <-chan tea.Msg) tea.Msg {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("download did not finish")
		return nil
	}
}

func waitStarted(t *testing.T, s *slowServer) {
	t.Helper()
	select {
	case <-s.started:
	case <-time.After(10 * time.Second):
		t.Fatal("download did not start")
	}
}

// start presses d and enter on the current host; the download command runs in a goroutine.
func (r *rig) start(t *testing.T) <-chan tea.Msg {
	t.Helper()
	r.send(key("d"))
	if !r.cur.d.Active() {
		t.Fatalf("dialog did not open:\n%s", r.screen())
	}
	_, cmd := r.s.Update(key("enter"))
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	return ch
}

func TestSeamProjectSwitchKeepsDownload(t *testing.T) {
	srv := &slowServer{started: make(chan struct{}, 4), release: make(chan struct{}), second: make(chan struct{})}
	arts := []model.Artifact{{Name: "a.zip", Type: "archive", Size: 10}}
	r := newRig(t, arts, srv.handler)
	done := r.start(t)
	waitStarted(t, srv)
	old := r.cur

	r.send(ui.SwitchProjectMsg{Project: "x/other"})
	if r.cur == old {
		t.Fatal("project switch did not replace the view")
	}
	r.s.Update(ui.TickMsg{})
	if out := r.screen(); !strings.Contains(out, "↓") {
		t.Fatalf("progress lost after the project switch:\n%s", out)
	}
	// a stale list result of the old view must not open anything in the new one
	r.send(key("d"))
	if !r.cur.d.Active() || !strings.Contains(r.screen(), "Cancel download?") {
		t.Fatalf("new view must ask about the running download:\n%s", r.screen())
	}
	r.send(key("n"))

	close(srv.release)
	r.send(waitMsg(t, done))
	if out := r.screen(); !strings.Contains(out, "saved") {
		t.Fatalf("final toast not delivered after the switch:\n%s", out)
	}
	if got := r.files(t); len(got) != 1 || strings.HasSuffix(got[0], ".part") {
		t.Fatalf("files = %v", got)
	}
}

func TestSeamListInFlightProjectSwitch(t *testing.T) {
	r := newRig(t, nil, nil)
	gate := make(chan struct{})
	r.fake.ListJobArtifactsFn = func(ctx context.Context, _ string, _ int) ([]model.Artifact, error) {
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return []model.Artifact{{Name: "a.zip", Type: "archive", Size: 4}}, nil
	}
	_, cmd := r.s.Update(key("d"))
	old := r.cur
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	r.send(ui.SwitchProjectMsg{Project: "x/other"})
	close(gate)
	r.send(waitMsg(t, ch))
	if r.cur == old || r.cur.d.Active() {
		t.Fatalf("a list of the old project opened a dialog in the new one:\n%s", r.screen())
	}
	if strings.Contains(r.screen(), "Download artifact") {
		t.Fatalf("stale dialog drawn:\n%s", r.screen())
	}
}

func TestSeamSecondDownloadNotCanceledByStaleQuestion(t *testing.T) {
	srv := &slowServer{started: make(chan struct{}, 4), release: make(chan struct{}), second: make(chan struct{})}
	arts := []model.Artifact{{Name: "a.zip", Type: "archive", Size: 10}}
	r := newRig(t, arts, srv.handler)
	first := r.start(t)
	waitStarted(t, srv)
	// a second view asks about the first download and keeps the question open
	r.send(ui.SwitchProjectMsg{Project: "x/other"})
	stale := r.cur
	r.send(key("d"))
	if !stale.d.Active() {
		t.Fatalf("cancel question missing:\n%s", r.screen())
	}
	// the first one ends; a third view starts a second download
	close(srv.release)
	r.send(waitMsg(t, first))
	r.send(ui.SwitchProjectMsg{Project: "x/third"})
	second := r.start(t)
	waitStarted(t, srv)
	// the stale question is closed by the first download's end; a key must do nothing to the second
	stale.d.Update(ui.TickMsg{})
	if stale.d.mode != idle {
		t.Fatal("the cancel question outlived its download")
	}
	stale.d.Key(key("y"))
	if _, busy := r.mgr.Progress(); !busy {
		t.Fatal("a stale answer canceled the second download")
	}
	close(srv.second)
	r.send(waitMsg(t, second))
	if got := r.files(t); len(got) != 2 {
		t.Fatalf("files = %v, want both downloads", got)
	}
}
