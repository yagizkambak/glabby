package download

import (
	"context"
	"errors"
	"io"
	"sync"
)

// staller returns stall, which cancels with ErrStalled, and stop, after which
// stall does nothing: a tick that is ready together with stop must not cancel.
func staller(cancel context.CancelCauseFunc) (stall, stop func(), quit <-chan struct{}) {
	ch := make(chan struct{})
	var mu sync.Mutex
	stopped := false
	stall = func() {
		mu.Lock()
		defer mu.Unlock()
		if !stopped {
			cancel(ErrStalled)
		}
	}
	stop = func() {
		mu.Lock()
		defer mu.Unlock()
		if !stopped {
			stopped = true
			close(ch)
		}
	}
	return stall, stop, ch
}

// watch cancels with ErrStalled after stallChecks checks without a new byte.
func (m *Manager) watch(ctx context.Context, cancel context.CancelCauseFunc) (stop func()) {
	stall, stop, quit := staller(cancel)
	go func() {
		last, misses := m.done.Load(), 0
		for {
			select {
			case <-m.after(stallCheck):
				if cur := m.done.Load(); cur != last {
					last, misses = cur, 0
				} else if misses++; misses >= stallChecks {
					stall()
					return
				}
			case <-quit:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return stop
}

// guardOpen cancels with ErrStalled when Open takes longer than openCap.
func (m *Manager) guardOpen(ctx context.Context, cancel context.CancelCauseFunc) (stop func()) {
	stall, stop, quit := staller(cancel)
	go func() {
		select {
		case <-m.after(openCap):
			stall()
		case <-quit:
		case <-ctx.Done():
		}
	}()
	return stop
}

type opened struct {
	body  io.ReadCloser
	total int64
	err   error
}

// open calls r.Open in a goroutine so cancel and the idle timer also cover it.
func open(ctx context.Context, r Request, limit int64) (io.ReadCloser, int64, error) {
	ch := make(chan opened, 1)
	go func() {
		b, t, err := r.Open(ctx, limit)
		ch <- opened{b, t, err}
	}()
	select {
	case o := <-ch:
		return checkOpened(o)
	case <-ctx.Done():
		go func() {
			if o := <-ch; o.body != nil {
				_ = o.body.Close()
			}
		}()
		return nil, 0, context.Cause(ctx)
	}
}

// checkOpened rejects an inconsistent Open result and closes a body that came with an error.
func checkOpened(o opened) (io.ReadCloser, int64, error) {
	switch {
	case o.err != nil:
		if o.body != nil {
			_ = o.body.Close()
		}
		return nil, 0, o.err
	case o.body == nil:
		return nil, 0, errors.New("no response body")
	}
	return o.body, o.total, nil
}
