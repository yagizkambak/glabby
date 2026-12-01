package download

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

func never(time.Duration) <-chan time.Time { return nil }

func newMgr(t *testing.T, limit int64) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	m := New(dir, true, limit)
	m.after = never
	return m, dir
}

func req(open func(context.Context, int64) (io.ReadCloser, int64, error)) Request {
	return Request{
		File: ArtifactFile("gitlab.com", "g/shop-api", "package", 7, model.Artifact{Name: "artifacts.zip", Type: "archive"}),
		Open: open,
	}
}

func bodyOf(s string, announced int64) func(context.Context, int64) (io.ReadCloser, int64, error) {
	return func(context.Context, int64) (io.ReadCloser, int64, error) {
		return io.NopCloser(strings.NewReader(s)), announced, nil
	}
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func TestRunWritesAndRenames(t *testing.T) {
	m, dir := newMgr(t, 1<<20)
	r := req(bodyOf("hello", 5))
	p, err := m.Run(r)
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join(dir, "shop-api-package-7.zip") {
		t.Fatalf("path = %s", p)
	}
	if b, _ := os.ReadFile(p); string(b) != "hello" {
		t.Fatalf("content = %q", b)
	}
	if st, _ := os.Stat(p); runtimeUnix() && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode())
	}
	if got := entries(t, dir); len(got) != 1 {
		t.Fatalf("entries = %v", got)
	}
	if !m.Saved(r) {
		t.Fatal("not marked saved")
	}
	if _, active := m.Progress(); active {
		t.Fatal("still active")
	}
}

// failBody delivers data, then blocks until closed or fails with err.
type failBody struct {
	data   io.Reader
	err    error
	closed chan struct{}
	once   sync.Once
}

func (b *failBody) Read(p []byte) (int, error) {
	n, err := b.data.Read(p)
	if n > 0 || !errors.Is(err, io.EOF) {
		return n, err
	}
	if b.err != nil {
		return 0, b.err
	}
	<-b.closed
	return 0, errors.New("closed")
}

func (b *failBody) Close() error { b.once.Do(func() { close(b.closed) }); return nil }

func stuck(data string) func(context.Context, int64) (io.ReadCloser, int64, error) {
	return func(context.Context, int64) (io.ReadCloser, int64, error) {
		return &failBody{data: strings.NewReader(data), closed: make(chan struct{})}, -1, nil
	}
}

type failCase struct {
	name  string
	limit int64
	open  func(context.Context, int64) (io.ReadCloser, int64, error)
	want  error
	run   func(*Manager, chan time.Time, chan time.Time)
}

func failCases() []failCase {
	boom := errors.New("boom")
	return []failCase{
		{name: "short body", limit: 100, open: bodyOf("abc", 5), want: errShorter},
		{name: "long body", limit: 100, open: bodyOf("abcdef", 5), want: errLonger},
		{name: "read error", limit: 100, open: func(context.Context, int64) (io.ReadCloser, int64, error) {
			return &failBody{data: strings.NewReader("ab"), err: boom, closed: make(chan struct{})}, -1, nil
		}, want: boom},
		{name: "over limit announced", limit: 4, open: bodyOf("abcdef", 6), want: ErrTooLarge},
		{name: "over limit unannounced", limit: 4, open: bodyOf("abcdef", -1), want: ErrTooLarge},
		{name: "open error", limit: 100, open: func(context.Context, int64) (io.ReadCloser, int64, error) { return nil, 0, boom }, want: boom},
		{name: "cancel in read", limit: 100, open: stuck("ab"), want: ErrCanceled, run: func(m *Manager, _, _ chan time.Time) {
			waitFor(func() bool { p, ok := m.Progress(); return ok && p.Done == 2 })
			m.Cancel()
		}},
		{name: "cancel in open", limit: 100, open: func(ctx context.Context, _ int64) (io.ReadCloser, int64, error) {
			<-ctx.Done()
			return nil, 0, ctx.Err()
		}, want: ErrCanceled, run: func(m *Manager, _, _ chan time.Time) {
			waitFor(func() bool { _, ok := m.Progress(); return ok })
			m.Cancel()
		}},
		{name: "idle in read", limit: 100, open: stuck("ab"), want: ErrStalled, run: func(m *Manager, tick, _ chan time.Time) {
			waitFor(func() bool { p, _ := m.Progress(); return p.Done == 2 })
			for range 6 { // the first check sees the two bytes, then four without progress
				tick <- time.Time{}
			}
		}},
		{name: "idle in open", limit: 100, open: func(context.Context, int64) (io.ReadCloser, int64, error) {
			select {} // ignores ctx on purpose
		}, want: ErrStalled, run: func(_ *Manager, _, openTick chan time.Time) { openTick <- time.Time{} }},
	}
}

func TestRunFailuresLeaveNothing(t *testing.T) {
	for _, tc := range failCases() {
		t.Run(tc.name, tc.check)
	}
}

func (tc failCase) check(t *testing.T) {
	m, dir := newMgr(t, tc.limit)
	tick, openTick := make(chan time.Time, 8), make(chan time.Time, 8)
	m.after = func(d time.Duration) <-chan time.Time {
		if d == openCap {
			return openTick
		}
		return tick
	}
	if tc.run != nil {
		go tc.run(m, tick, openTick)
	}
	_, err := m.Run(req(tc.open))
	if !errors.Is(err, tc.want) {
		t.Fatalf("err = %v, want %v", err, tc.want)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
	if m.Saved(req(nil)) {
		t.Fatal("marked saved")
	}
}

func waitFor(cond func() bool) {
	for i := 0; i < 5000 && !cond(); i++ {
		time.Sleep(time.Millisecond)
	}
}

func TestRunRefusesSecond(t *testing.T) {
	m, _ := newMgr(t, 100)
	started := make(chan struct{})
	release := make(chan struct{})
	inner := bodyOf("", 0)
	open := func(ctx context.Context, n int64) (io.ReadCloser, int64, error) {
		close(started)
		<-release
		return inner(ctx, n)
	}
	errc := make(chan error, 1)
	go func() { _, err := m.Run(req(open)); errc <- err }()
	<-started
	if _, err := m.Run(req(bodyOf("x", 1))); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	close(release)
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestRunDoesNotOverwrite(t *testing.T) {
	m, dir := newMgr(t, 100)
	open := func(context.Context, int64) (io.ReadCloser, int64, error) {
		if err := os.WriteFile(filepath.Join(dir, "shop-api-package-7.zip"), []byte("mine"), 0o600); err != nil {
			t.Error(err)
		}
		return io.NopCloser(strings.NewReader("new")), 3, nil
	}
	p, err := m.Run(req(open))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "shop-api-package-7-1.zip" {
		t.Fatalf("path = %s", p)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "shop-api-package-7.zip")); !bytes.Equal(b, []byte("mine")) {
		t.Fatalf("overwritten: %q", b)
	}
}

func TestCloseCancelsAndCleans(t *testing.T) {
	m, dir := newMgr(t, 100)
	errc := make(chan error, 1)
	go func() { _, err := m.Run(req(stuck("ab"))); errc <- err }()
	waitFor(func() bool { p, ok := m.Progress(); return ok && p.Done == 2 })
	m.Close()
	if err := <-errc; !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
	m.Close() // idle: no-op
}

func TestProgressRace(t *testing.T) {
	m, _ := newMgr(t, 1<<20)
	data := strings.Repeat("x", 200<<10)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				m.Progress()
				m.Saved(req(nil))
			}
		}
	}()
	if _, err := m.Run(req(bodyOf(data, int64(len(data))))); err != nil {
		t.Fatal(err)
	}
	close(stop)
	wg.Wait()
}

func TestRunProgressValues(t *testing.T) {
	m, _ := newMgr(t, 100)
	gate := make(chan struct{})
	inner := bodyOf("abc", 3)
	open := func(ctx context.Context, n int64) (io.ReadCloser, int64, error) {
		<-gate
		return inner(ctx, n)
	}
	errc := make(chan error, 1)
	go func() { _, err := m.Run(req(open)); errc <- err }()
	waitFor(func() bool { p, ok := m.Progress(); return ok && p.Name != "" })
	p, ok := m.Progress()
	if !ok || p.Name != "artifacts.zip" || p.Total != -1 {
		t.Fatalf("progress = %+v %v", p, ok)
	}
	close(gate)
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestRunUsesListedSize(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want error
	}{"short": {"abc", errShorter}, "long": {strings.Repeat("x", 60), errLonger}} {
		t.Run(name, func(t *testing.T) {
			m, dir := newMgr(t, 1000)
			r := req(bodyOf(tc.body, -1))
			r.File.Size = 50
			if _, err := m.Run(r); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v", err)
			}
			if got := entries(t, dir); len(got) != 0 {
				t.Fatalf("left %v", got)
			}
		})
	}
}

// eofBody blocks in Read until closed, then reports a clean EOF.
type eofBody struct {
	closed chan struct{}
	once   sync.Once
}

func (b *eofBody) Read([]byte) (int, error) { <-b.closed; return 0, io.EOF }
func (b *eofBody) Close() error             { b.once.Do(func() { close(b.closed) }); return nil }

func TestRunCanceledEOFNotSaved(t *testing.T) {
	m, dir := newMgr(t, 100)
	open := func(context.Context, int64) (io.ReadCloser, int64, error) {
		return &eofBody{closed: make(chan struct{})}, -1, nil
	}
	go func() {
		waitFor(func() bool { _, ok := m.Progress(); return ok })
		time.Sleep(20 * time.Millisecond)
		m.Cancel()
	}()
	if _, err := m.Run(req(open)); !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

type funcBody struct {
	read   func([]byte) (int, error)
	closed bool
}

func (b *funcBody) Read(p []byte) (int, error) { return b.read(p) }
func (b *funcBody) Close() error               { b.closed = true; return nil }

func openOf(b io.ReadCloser, err error) func(context.Context, int64) (io.ReadCloser, int64, error) {
	return func(context.Context, int64) (io.ReadCloser, int64, error) { return b, -1, err }
}

func TestRunNoProgress(t *testing.T) {
	m, dir := newMgr(t, 100)
	b := &funcBody{read: func([]byte) (int, error) { return 0, nil }}
	if _, err := m.Run(req(openOf(b, nil))); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestRunPanicLeavesNothing(t *testing.T) {
	m, dir := newMgr(t, 100)
	b := &funcBody{read: func([]byte) (int, error) { panic("boom") }}
	func() {
		defer func() { _ = recover() }()
		_, _ = m.Run(req(openOf(b, nil)))
	}()
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestRunBadOpenResults(t *testing.T) {
	m, _ := newMgr(t, 100)
	if _, err := m.Run(req(openOf(nil, nil))); err == nil {
		t.Fatal("nil body accepted")
	}
	b := &funcBody{read: func([]byte) (int, error) { return 0, io.EOF }}
	if _, err := m.Run(req(openOf(b, errors.New("x")))); err == nil || !b.closed {
		t.Fatalf("err = %v closed = %v", err, b.closed)
	}
}

func TestRunAfterClose(t *testing.T) {
	m, _ := newMgr(t, 100)
	m.Close()
	if _, err := m.Run(req(bodyOf("x", 1))); !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestSlowSyncIsNotAStall(t *testing.T) {
	m, dir := newMgr(t, 100)
	tick := make(chan time.Time, 8)
	m.after = func(d time.Duration) <-chan time.Time {
		if d == stallCheck {
			return tick
		}
		return nil
	}
	m.sync = func(f *os.File) error {
		for range 8 {
			tick <- time.Time{}
		}
		waitForN(func() bool { return len(tick) <= 3 }, 100) // a live watcher takes them
		return f.Sync()
	}
	p, err := m.Run(req(bodyOf("hello", 5)))
	if err != nil {
		t.Fatal(err)
	}
	if got := entries(t, dir); len(got) != 1 || got[0] != filepath.Base(p) {
		t.Fatalf("entries = %v", got)
	}
}

func TestStallerDoesNothingAfterStop(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	stall, stop, quit := staller(cancel)
	stop()
	stop() // idempotent
	stall()
	if ctx.Err() != nil {
		t.Fatalf("canceled after stop: %v", context.Cause(ctx))
	}
	select {
	case <-quit:
	default:
		t.Fatal("stop must close quit")
	}
}

func TestStallerCancels(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	stall, _, _ := staller(cancel)
	stall()
	if !errors.Is(context.Cause(ctx), ErrStalled) {
		t.Fatalf("cause = %v", context.Cause(ctx))
	}
}

func TestCancelDuringSyncDiscards(t *testing.T) {
	m, dir := newMgr(t, 100)
	m.sync = func(f *os.File) error { m.Cancel(); return f.Sync() }
	if _, err := m.Run(req(bodyOf("hello", 5))); !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func waitForN(cond func() bool, ms int) {
	for i := 0; i < ms && !cond(); i++ {
		time.Sleep(time.Millisecond)
	}
}

// TestSlowButAliveStreamNeverStalls drives one stall check per Read; a byte
// arrives on every other Read, so the misses are never consecutive for long.
func TestSlowButAliveStreamNeverStalls(t *testing.T) {
	m, dir := newMgr(t, 1000)
	tick := make(chan time.Time)
	var calls atomic.Int64
	m.after = func(d time.Duration) <-chan time.Time {
		if d != stallCheck {
			return nil
		}
		calls.Add(1)
		return tick
	}
	reads := 0
	b := &funcBody{read: func(p []byte) (int, error) {
		reads++
		if reads > 24 {
			return 0, io.EOF
		}
		tick <- time.Time{}
		waitForN(func() bool { return calls.Load() >= int64(reads)+1 }, 2000) // the check has finished
		if reads%2 == 0 {
			p[0] = 'x'
			return 1, nil
		}
		return 0, nil
	}}
	if _, err := m.Run(req(openOf(b, nil))); err != nil {
		t.Fatal(err)
	}
	if got := entries(t, dir); len(got) != 1 {
		t.Fatalf("entries = %v", got)
	}
}

func TestCopyBodyStopsWhenCanceled(t *testing.T) {
	m, _ := newMgr(t, 1000)
	reads := 0
	b := &funcBody{read: func(p []byte) (int, error) {
		reads++
		if reads == 1 {
			m.Cancel()
		}
		if reads > 50 {
			return 0, io.EOF
		}
		p[0] = 'x'
		return 1, nil
	}}
	if _, err := m.Run(req(openOf(b, nil))); !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v", err)
	}
	if reads > 2 {
		t.Fatalf("kept reading after cancel: %d reads", reads)
	}
}

func TestRenameFailureKeepsCauseAndLeavesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an open file cannot be removed")
	}
	m, dir := newMgr(t, 100)
	m.sync = func(f *os.File) error { return os.Remove(f.Name()) } // the .part vanishes: rename fails
	_, err := m.Run(req(bodyOf("hello", 5)))
	// A vanished .part is a changed file (it used to surface as the rename error).
	if !errors.Is(err, errChanged) || strings.Contains(err.Error(), dir) {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestProgressIDIsPerDownload(t *testing.T) {
	m, _ := newMgr(t, 1<<20)
	var ids []uint64
	for range 2 {
		open := func(ctx context.Context, n int64) (io.ReadCloser, int64, error) {
			p, ok := m.Progress()
			if !ok {
				t.Error("not active inside Open")
			}
			ids = append(ids, p.ID)
			return bodyOf("abc", 3)(ctx, n)
		}
		if _, err := m.Run(req(open)); err != nil {
			t.Fatal(err)
		}
	}
	if len(ids) != 2 || ids[0] == 0 || ids[1] <= ids[0] {
		t.Fatalf("ids = %v", ids)
	}
}

func TestCancelIDOnlyCancelsThatDownload(t *testing.T) {
	m, dir := newMgr(t, 100)
	errc := make(chan error, 1)
	go func() { _, err := m.Run(req(stuck("abc"))); errc <- err }()
	waitFor(func() bool { p, ok := m.Progress(); return ok && p.Done == 3 })
	p, _ := m.Progress()
	m.CancelID(p.ID + 1)
	m.CancelID(0)
	select {
	case err := <-errc:
		t.Fatalf("another id canceled the download: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	m.CancelID(p.ID)
	if err := <-errc; !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}
