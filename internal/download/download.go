// Package download owns the single running file download (job artifacts and
// package files): file naming, checksum, size limits, the .part file and
// cancellation. It imports no UI package.
package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const (
	partExt     = ".part"
	stallCheck  = 15 * time.Second // four checks without a byte: stalled after 60 to 75 s
	stallChecks = 4
	closeWait   = 2 * time.Second
	maxEmpty    = 100
	bufSize     = 32 << 10
	openCap     = 2 * time.Minute
)

var (
	// ErrNoDir means the configured download_dir does not exist.
	ErrNoDir = errors.New("download_dir does not exist")
	// ErrBusy means another download is running.
	ErrBusy = errors.New("a download is already running")
	// ErrCanceled means the download was canceled.
	ErrCanceled = errors.New("download canceled")
	// ErrTooLarge means the file is above the size limit.
	ErrTooLarge = errors.New("file exceeds the size limit")
	// ErrStalled means no byte arrived for the idle timeout.
	ErrStalled = errors.New("download stalled")

	errLonger  = errors.New("body longer than announced")
	errShorter = errors.New("body shorter than announced")
)

// Request is one file to save. Open starts the transfer and returns the
// body and its announced size (-1 unknown); it must honour ctx.
type Request struct {
	File File
	Open func(ctx context.Context, limit int64) (io.ReadCloser, int64, error)
}

// Progress is the running download. Total -1 means unknown.
type Progress struct {
	ID          uint64 // distinct for every download of this manager
	Name        string
	Done, Total int64
}

// Manager runs one download at a time. Methods are safe for concurrent use.
type Manager struct {
	dir        string
	configured bool
	limit      int64
	after      func(time.Duration) <-chan time.Time
	sync       func(*os.File) error
	link       func(root *os.Root, oldname, newname string) error
	remove     func(root *os.Root, name string) error

	active atomic.Bool
	id     atomic.Uint64
	done   atomic.Int64
	total  atomic.Int64
	name   atomic.Pointer[string]

	mu       sync.Mutex
	cancel   context.CancelCauseFunc
	closed   bool
	finished chan struct{}
	saved    map[string]bool
}

// New returns a manager saving into dir (configured: the user set it, so it
// must exist) and refusing files above limit bytes.
func New(dir string, configured bool, limit int64) *Manager {
	return &Manager{dir: dir, configured: configured, limit: limit, after: time.After, sync: (*os.File).Sync, link: (*os.Root).Link, remove: (*os.Root).Remove, saved: map[string]bool{}}
}

// Dir is the folder files are saved into.
func (m *Manager) Dir() string { return m.dir }

// Limit is the largest file in bytes.
func (m *Manager) Limit() int64 { return m.limit }

// Progress returns the running download; false when idle.
func (m *Manager) Progress() (Progress, bool) {
	if !m.active.Load() {
		return Progress{}, false
	}
	p := Progress{ID: m.id.Load(), Done: m.done.Load(), Total: m.total.Load()}
	if n := m.name.Load(); n != nil {
		p.Name = *n
	}
	return p, true
}

// Saved reports whether r was saved in this session.
func (m *Manager) Saved(r Request) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saved[r.File.Key]
}

// Cancel stops the running download, if any.
func (m *Manager) Cancel() {
	m.mu.Lock()
	c := m.cancel
	m.mu.Unlock()
	if c != nil {
		c(ErrCanceled)
	}
}

// CancelID stops the running download when its Progress ID is id; for any
// other id it does nothing.
func (m *Manager) CancelID(id uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil && id == m.id.Load() {
		m.cancel(ErrCanceled)
	}
}

// Close cancels and waits up to 2 s for the .part cleanup.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	c, fin := m.cancel, m.finished
	m.mu.Unlock()
	if c == nil {
		return
	}
	c(ErrCanceled)
	select {
	case <-fin:
	case <-time.After(closeWait):
	}
}

func (m *Manager) begin() (context.Context, context.CancelCauseFunc, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, nil, ErrCanceled
	}
	if m.cancel != nil {
		return nil, nil, ErrBusy
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	m.cancel, m.finished = cancel, make(chan struct{})
	m.id.Add(1)
	m.done.Store(0)
	m.total.Store(-1)
	m.name.Store(nil)
	m.active.Store(true)
	return ctx, cancel, nil
}

func (m *Manager) end() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active.Store(false)
	m.cancel(context.Canceled)
	close(m.finished)
	m.cancel = nil
}

// Run downloads r and blocks until it is saved or failed. On any failure no
// final file and no .part remain.
func (m *Manager) Run(r Request) (string, error) {
	ctx, cancel, err := m.begin()
	if err != nil {
		return "", err
	}
	defer m.end()
	path, err := m.fetch(ctx, cancel, r)
	if err != nil {
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
		return "", err
	}
	m.mu.Lock()
	m.saved[r.File.Key] = true
	m.mu.Unlock()
	return path, nil
}

func (m *Manager) fetch(ctx context.Context, cancel context.CancelCauseFunc, r Request) (string, error) {
	root, tg, err := m.plan(r)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	display := r.File.Display
	m.name.Store(&display)
	stopGuard := m.guardOpen(ctx, cancel)
	body, total, err := open(ctx, r, m.limit)
	stopGuard()
	if err != nil {
		return "", err
	}
	stop := m.watch(ctx, cancel)
	defer stop()
	var once sync.Once
	closeBody := func() { once.Do(func() { _ = body.Close() }) }
	defer closeBody()
	// Cancel and idle timeout unblock a stuck Read by closing the body.
	defer context.AfterFunc(ctx, closeBody)()
	if total < 0 && r.File.Size > 0 {
		total = r.File.Size
	}
	if total > m.limit {
		return "", ErrTooLarge
	}
	m.total.Store(total)
	return m.write(ctx, root, tg, body, total, r.File.SHA256, stop)
}

// write streams body into the .part file and publishes it under its final
// name. The file stays open until it is published, so its inode cannot be
// reused by a file someone swaps in under the .part name; every removal
// checks the identity first (removeOwn).
func (m *Manager) write(ctx context.Context, root *os.Root, tg target, body io.Reader, total int64, wantSum string, stopWatch func()) (path string, err error) {
	part := tg.name() + partExt
	f, err := root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("create file: %w", bare(err))
	}
	fi, err := f.Stat()
	if err != nil { // no identity to check a removal against: leave the empty .part
		_ = f.Close()
		return "", fmt.Errorf("write file: %w", bare(err))
	}
	defer func() { // also runs on a panic in Read; the second removal retries a failed one
		_ = f.Close()
		_ = m.removeOwn(root, part, fi)
	}()
	sum := newSum(wantSum)
	if err = m.copyBody(ctx, sum.tee(f), body, total); err != nil {
		return "", err
	}
	if err = sum.check(); err != nil { // after the size check, before anything is published
		return "", err
	}
	stopWatch() // the body is complete; a slow fsync is not a stalled stream
	if err = m.sync(f); err != nil {
		return "", fmt.Errorf("write file: %w", bare(err))
	}
	if ctx.Err() != nil { // a body that ended because Cancel closed it is not a file
		return "", context.Cause(ctx)
	}
	final, err := m.finish(root, part, f, fi, tg)
	if err != nil {
		return "", err
	}
	// A close error after a successful fsync is reported and the file is
	// unpublished (if it is still ours): a failed Run never leaves a final file.
	if err = f.Close(); err != nil {
		_ = m.removeOwn(root, final, fi)
		return "", fmt.Errorf("write file: %w", bare(err))
	}
	return filepath.Join(root.Name(), final), nil
}

func (m *Manager) copyBody(ctx context.Context, w io.Writer, body io.Reader, total int64) error {
	buf := make([]byte, bufSize)
	empty := 0
	for ctx.Err() == nil {
		n, rerr := body.Read(buf)
		if n > 0 {
			empty = 0
			if err := m.accept(w, buf[:n], total); err != nil {
				return err
			}
		} else if empty++; empty >= maxEmpty && rerr == nil {
			return io.ErrNoProgress
		}
		if errors.Is(rerr, io.EOF) {
			return m.checkTotal(total)
		}
		if rerr != nil {
			return fmt.Errorf("read: %w", rerr)
		}
	}
	return context.Cause(ctx)
}

func (m *Manager) checkTotal(total int64) error {
	if total >= 0 && m.done.Load() != total {
		return errShorter
	}
	return nil
}

// accept checks the limits and writes one chunk.
func (m *Manager) accept(w io.Writer, p []byte, total int64) error {
	next := m.done.Load() + int64(len(p))
	switch {
	case next > m.limit:
		return ErrTooLarge
	case total >= 0 && next > total:
		return errLonger
	}
	if _, err := w.Write(p); err != nil {
		return fmt.Errorf("write file: %w", bare(err))
	}
	m.done.Store(next)
	return nil
}
