package poller

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type afterReq struct {
	d  time.Duration
	ch chan time.Time
}

type harness struct {
	p    *Poller
	msgs chan tea.Msg
	reqs chan afterReq
}

func newHarness(mult float64) *harness {
	h := &harness{msgs: make(chan tea.Msg, 64), reqs: make(chan afterReq, 64)}
	h.p = New(
		func(m tea.Msg) { h.msgs <- m },
		func() float64 { return mult },
		func(d time.Duration) <-chan time.Time {
			ch := make(chan time.Time, 1)
			h.reqs <- afterReq{d, ch}
			return ch
		},
	)
	return h
}

func (h *harness) msg(t *testing.T) tea.Msg {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-h.msgs:
			if _, ok := m.(ActivityMsg); ok {
				continue
			}
			return m
		case <-deadline:
			t.Fatal("timed out waiting for msg")
			return nil
		}
	}
}

func (h *harness) req(t *testing.T) afterReq {
	t.Helper()
	select {
	case r := <-h.reqs:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for after call")
		return afterReq{}
	}
}

func TestPollerFetchesImmediately(t *testing.T) {
	h := newHarness(1)
	defer h.p.Stop()
	h.p.Set([]Job{{Key: "a", Interval: time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		return "hello", false, nil
	}}})
	if m := h.msg(t); m != "hello" {
		t.Fatalf("msg = %v", m)
	}
}

func TestPollerRepeatsWithMultiplier(t *testing.T) {
	h := newHarness(2)
	defer h.p.Stop()
	var n atomic.Int32
	h.p.Set([]Job{{Key: "a", Interval: 5 * time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		return int(n.Add(1)), false, nil
	}}})
	if m := h.msg(t); m != 1 {
		t.Fatalf("msg = %v", m)
	}
	r := h.req(t)
	if r.d != 10*time.Second {
		t.Fatalf("delay = %v", r.d)
	}
	r.ch <- time.Now()
	if m := h.msg(t); m != 2 {
		t.Fatalf("msg = %v", m)
	}
}

func TestPollerDoneStops(t *testing.T) {
	h := newHarness(1)
	h.p.Set([]Job{{Key: "a", Interval: time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		return "final", true, nil
	}}})
	if m := h.msg(t); m != "final" {
		t.Fatalf("msg = %v", m)
	}
	h.p.Stop()
	select {
	case r := <-h.reqs:
		t.Fatalf("unexpected after call %v", r.d)
	default:
	}
}

func TestPollerSetCancelsRemoved(t *testing.T) {
	h := newHarness(1)
	var mu sync.Mutex
	counts := map[Key]int{}
	job := func(k Key) Job {
		return Job{Key: k, Interval: time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
			mu.Lock()
			counts[k]++
			mu.Unlock()
			return k, false, nil
		}}
	}
	h.p.Set([]Job{job("a"), job("b")})
	h.msg(t)
	h.msg(t)
	r1, r2 := h.req(t), h.req(t)
	h.p.Set([]Job{job("b")})
	r1.ch <- time.Now()
	r2.ch <- time.Now()
	h.p.Stop()
	mu.Lock()
	defer mu.Unlock()
	if counts["a"] != 1 {
		t.Fatalf("a fetched %d times", counts["a"])
	}
	if counts["b"] < 1 {
		t.Fatalf("b fetched %d times", counts["b"])
	}
}

func TestPollerErrorBackoff(t *testing.T) {
	h := newHarness(1)
	defer h.p.Stop()
	var n atomic.Int32
	boom := errors.New("boom")
	h.p.Set([]Job{{Key: "a", Interval: 5 * time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		if n.Add(1) <= 5 {
			return nil, false, boom
		}
		return "ok", false, nil
	}}})
	want := []time.Duration{10, 20, 40, 60, 60}
	for i, w := range want {
		em, ok := h.msg(t).(ErrMsg)
		if !ok || em.Key != "a" || !errors.Is(em.Err, boom) {
			t.Fatalf("round %d: bad ErrMsg %v", i, em)
		}
		r := h.req(t)
		if r.d != w*time.Second {
			t.Fatalf("round %d: delay %v want %v", i, r.d, w*time.Second)
		}
		r.ch <- time.Now()
	}
	if m := h.msg(t); m != "ok" {
		t.Fatalf("msg = %v", m)
	}
	if r := h.req(t); r.d != 5*time.Second {
		t.Fatalf("reset delay = %v", r.d)
	}
}

func TestPollerStopNoErrMsgOnCancel(t *testing.T) {
	h := newHarness(1)
	started := make(chan struct{})
	h.p.Set([]Job{{Key: "a", Interval: time.Second, Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
		close(started)
		<-ctx.Done()
		return nil, false, ctx.Err()
	}}})
	<-started
	h.p.Stop()
	for {
		select {
		case m := <-h.msgs:
			if _, ok := m.(ActivityMsg); ok {
				continue
			}
			t.Fatalf("unexpected msg %v", m)
		default:
			goto drained
		}
	}
drained:
	h.p.Set([]Job{{Key: "b", Interval: time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		t.Error("fetch after Stop")
		return nil, false, nil
	}}})
}

func TestPollerBackoffNeverBelowBase(t *testing.T) {
	h := newHarness(8)
	defer h.p.Stop()
	h.p.Set([]Job{{Key: "a", Interval: 10 * time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		return nil, false, errors.New("boom")
	}}})
	h.msg(t)
	if r := h.req(t); r.d < 80*time.Second {
		t.Fatalf("delay %v below base 80s", r.d)
	}
}

func TestPollerSkipsNonPositiveInterval(t *testing.T) {
	h := newHarness(1)
	h.p.Set([]Job{{Key: "a", Interval: 0, Fetch: func(context.Context) (tea.Msg, bool, error) {
		t.Error("fetched job with zero interval")
		return nil, false, nil
	}}})
	h.p.Stop()
}

func TestPollerKeptKeyKeepsSchedule(t *testing.T) {
	h := newHarness(1)
	defer h.p.Stop()
	mk := func(iv time.Duration) Job {
		return Job{Key: "b", Interval: iv, Fetch: func(context.Context) (tea.Msg, bool, error) {
			return "x", false, nil
		}}
	}
	h.p.Set([]Job{mk(5 * time.Second)})
	h.msg(t)
	r := h.req(t)
	h.p.Set([]Job{mk(20 * time.Second)})
	select {
	case m := <-h.msgs:
		t.Fatalf("immediate fetch %v", m)
	case r2 := <-h.reqs:
		t.Fatalf("new after request %v", r2.d)
	case <-time.After(50 * time.Millisecond):
	}
	r.ch <- time.Now()
	h.msg(t)
	if r3 := h.req(t); r3.d != 20*time.Second {
		t.Fatalf("delay = %v", r3.d)
	}
}

func TestPollerFetchTimeout(t *testing.T) {
	old := fetchTimeout
	fetchTimeout = 20 * time.Millisecond
	t.Cleanup(func() { fetchTimeout = old })
	h := newHarness(1)
	defer h.p.Stop()
	h.p.Set([]Job{{Key: "a", Interval: time.Second, Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
		<-ctx.Done()
		return nil, false, ctx.Err()
	}}})
	em, ok := h.msg(t).(ErrMsg)
	if !ok || !errors.Is(em.Err, context.DeadlineExceeded) {
		t.Fatalf("msg = %#v", em)
	}
	if r := h.req(t); r.d != 2*time.Second {
		t.Fatalf("backoff delay = %v, want 2s", r.d)
	}
}

func TestPollerRecoversFetchPanic(t *testing.T) {
	h := newHarness(1)
	defer h.p.Stop()
	var n atomic.Int32
	h.p.Set([]Job{{Key: "a", Interval: 5 * time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		if n.Add(1) == 1 {
			panic("boom")
		}
		return "ok", false, nil
	}}})
	em, ok := h.msg(t).(ErrMsg)
	if !ok || em.Key != "a" || !strings.Contains(em.Err.Error(), "fetch panicked") {
		t.Fatalf("msg = %#v", em)
	}
	r := h.req(t)
	if r.d != 10*time.Second {
		t.Fatalf("delay after panic = %v, want backoff 10s", r.d)
	}
	r.ch <- time.Now()
	if m := h.msg(t); m != "ok" {
		t.Fatalf("msg = %v", m)
	}
}

func TestPollerSendsActivity(t *testing.T) {
	h := newHarness(1)
	defer h.p.Stop()

	var calls atomic.Int32
	boom := errors.New("boom")
	h.p.Set([]Job{{Key: "a", Interval: time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		if calls.Add(1) == 1 {
			return "ok", false, nil
		}
		return nil, false, boom
	}}})

	// Round 1 (success): Busy:true -> Busy:false -> payload (or payload then Busy:false).
	round1 := h.round(t, "round 1 activity+payload", func(m tea.Msg) bool { return m == "ok" })
	if round1[0] != (ActivityMsg{Key: "a", Busy: true}) || round1[1] != (ActivityMsg{Key: "a", Busy: false}) {
		t.Fatalf("round 1 activity = %+v, want [Busy:true, Busy:false]", round1)
	}

	// Trigger round 2 (error): must still send Busy:true -> Busy:false so shell is never stuck.
	r := h.req(t)
	r.ch <- time.Now()

	round2 := h.round(t, "round 2 activity+err", func(m tea.Msg) bool {
		v, ok := m.(ErrMsg)
		return ok && errors.Is(v.Err, boom)
	})
	if round2[0] != (ActivityMsg{Key: "a", Busy: true}) || round2[1] != (ActivityMsg{Key: "a", Busy: false}) {
		t.Fatalf("round 2 activity = %+v, want [Busy:true, Busy:false]", round2)
	}
}

// round reads messages until it has seen at least two ActivityMsgs and one
// message for which isPayload is true, and returns the activity messages.
func (h *harness) round(t *testing.T, what string, isPayload func(tea.Msg) bool) []ActivityMsg {
	t.Helper()
	var activity []ActivityMsg
	gotPayload := false
	for len(activity) < 2 || !gotPayload {
		select {
		case m := <-h.msgs:
			if a, ok := m.(ActivityMsg); ok {
				activity = append(activity, a)
			} else if isPayload(m) {
				gotPayload = true
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s; got activity=%+v payload=%v", what, activity, gotPayload)
		}
	}
	return activity
}

func TestPollerSnapshot(t *testing.T) {
	h := newHarness(2)
	defer h.p.Stop()
	now := time.Unix(1000, 0)
	var nowMu sync.Mutex
	h.p.now = func() time.Time { nowMu.Lock(); defer nowMu.Unlock(); return now }
	var n atomic.Int32
	h.p.Set([]Job{
		{Key: "b", Interval: 10 * time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
			if n.Add(1) == 1 {
				return nil, false, errors.New("boom")
			}
			return "ok", false, nil
		}},
		{Key: "a", Interval: 5 * time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
			return "a", false, nil
		}},
	})
	// Wait for both first fetches and their backoff timers.
	for range 2 {
		h.req(t)
	}
	snap := h.p.Snapshot() // races with run() under -race if unguarded
	if len(snap) != 2 || snap[0].Key != "a" || snap[1].Key != "b" {
		t.Fatalf("snapshot = %+v", snap)
	}
	a, b := snap[0], snap[1]
	if a.Base != 5*time.Second || a.Effective != 10*time.Second {
		t.Fatalf("a intervals = %v / %v", a.Base, a.Effective)
	}
	if !a.LastRun.Equal(now) || a.CallsPerMin != 1 || a.Errors != 0 || !a.Active || a.Busy {
		t.Fatalf("a = %+v", a)
	}
	if b.Errors != 1 || b.CallsPerMin != 1 {
		t.Fatalf("b = %+v", b)
	}
	// A view with no subscriptions of its own must still see the stats.
	h.p.Set(nil)
	snap = h.p.Snapshot()
	if len(snap) != 2 || snap[0].Active || snap[1].Active || snap[1].Errors != 1 {
		t.Fatalf("after Set(nil) = %+v", snap)
	}
	if snap[0].CallsPerMin != 0 {
		t.Fatalf("retired calls = %d", snap[0].CallsPerMin)
	}
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	if got := h.p.Snapshot(); len(got) != 0 {
		t.Fatalf("retired entries not expired: %+v", got)
	}
}

func TestPollerSnapshotRestoresAndFences(t *testing.T) {
	h := newHarness(1)
	defer h.p.Stop()
	fetch := func(context.Context) (tea.Msg, bool, error) { return "x", false, nil }
	h.p.Set([]Job{{Key: "ctx#1:a", Interval: time.Second, Fetch: fetch}})
	h.msg(t)
	h.req(t)
	h.p.Set(nil)
	if s := h.p.Snapshot(); len(s) != 1 || s[0].Active {
		t.Fatalf("retired = %+v", s)
	}
	h.p.Set([]Job{{Key: "ctx#1:a", Interval: time.Second, Fetch: fetch}})
	if s := h.p.Snapshot(); len(s) != 1 || !s[0].Active || s[0].LastRun.IsZero() {
		t.Fatalf("restored = %+v", s)
	}
	h.p.Set(nil)
	h.p.Set([]Job{{Key: "ctx#2:b", Interval: time.Second, Fetch: fetch}})
	for _, i := range h.p.Snapshot() {
		if i.Key == "ctx#1:a" {
			t.Fatalf("old generation kept: %+v", i)
		}
	}
}

func TestPollerSnapshotDoneNotActive(t *testing.T) {
	h := newHarness(1)
	defer h.p.Stop()
	h.p.Set([]Job{{Key: "a", Interval: time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		return "end", true, nil
	}}})
	h.msg(t)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s := h.p.Snapshot(); len(s) == 1 && !s[0].Active {
			return
		}
		runtime.Gosched()
	}
	t.Fatal("done job still active")
}

func TestPollerSnapshotEffectiveIncludesBackoff(t *testing.T) {
	h := newHarness(2)
	defer h.p.Stop()
	h.p.Set([]Job{{Key: "a", Interval: 5 * time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		return nil, false, errors.New("boom")
	}}})
	h.msg(t) // ErrMsg
	r := h.req(t)
	if r.d != 20*time.Second {
		t.Fatalf("delay = %v", r.d)
	}
	if got := h.p.Snapshot()[0].Effective; got != 2*5*time.Second*2 {
		t.Fatalf("effective = %v", got)
	}
}

func TestPollerSnapshotConcurrent(t *testing.T) {
	h := newHarness(1)
	defer h.p.Stop()
	h.p.Set([]Job{{Key: "a", Interval: time.Second, Fetch: func(context.Context) (tea.Msg, bool, error) {
		return "x", false, nil
	}}})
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
				h.p.Snapshot()
			}
		}
	}()
	for range 5 {
		h.msg(t)
		h.req(t).ch <- time.Now()
	}
	close(stop)
	wg.Wait()
}
