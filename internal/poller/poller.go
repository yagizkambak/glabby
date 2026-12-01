// Package poller runs one polling goroutine per subscribed key. The UI sets
// the subscriptions of the visible view; everything else is cancelled.
package poller

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const maxBackoff = 60 * time.Second

// fetchTimeout bounds one Fetch so a stalled request becomes an ErrMsg and a
// backoff instead of freezing the subscription. A var so tests can shrink it.
var fetchTimeout = 30 * time.Second

// Key identifies a subscription.
type Key string

// Job describes one polled resource.
type Job struct {
	Key      Key
	Interval time.Duration
	// Fetch returns a message to send; done=true stops polling this key.
	Fetch func(ctx context.Context) (msg tea.Msg, done bool, err error)
}

// ErrMsg is sent when a fetch fails.
type ErrMsg struct {
	Key Key
	Err error
}

// ActivityMsg reports when a subscription starts or finishes a fetch.
type ActivityMsg struct {
	Key  Key
	Busy bool
}

type entry struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	job    Job
	stats  // guarded by mu
}

// stats is what Snapshot reports about a subscription; it survives removal.
type stats struct {
	lastRun time.Time
	calls   []time.Time   // fetch starts within the last minute
	errors  int           // failed fetches
	next    time.Duration // delay last passed to after, 0 before the first schedule
	busy    bool          // a fetch is in flight
	done    bool          // the job asked to stop polling
}

// retiredStats is the stats of a removed subscription.
type retiredStats struct {
	stats
	base time.Duration
	at   time.Time
}

// begin marks a fetch as started and trims the calls window.
func (e *entry) begin(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.busy = true
	e.lastRun = now
	e.calls = append(trimCalls(e.calls, now), now)
}

func (e *entry) end(failed bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.busy = false
	if failed {
		e.errors++
	}
}

func (e *entry) current() Job {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.job
}

func (e *entry) setNext(d time.Duration) {
	e.mu.Lock()
	e.next = d
	e.mu.Unlock()
}

func (e *entry) setDone() {
	e.mu.Lock()
	e.done = true
	e.mu.Unlock()
}

func trimCalls(calls []time.Time, now time.Time) []time.Time {
	cut := now.Add(-time.Minute)
	i := 0
	for i < len(calls) && !calls[i].After(cut) {
		i++
	}
	return calls[i:]
}

// JobInfo describes one subscription for the :ratelimit view.
type JobInfo struct {
	Key         Key
	Base        time.Duration // the job's own interval
	Effective   time.Duration // the delay actually used between fetches, backoff included
	LastRun     time.Time     // zero until the first fetch starts
	CallsPerMin int
	Errors      int  // failed fetches since the subscription started
	Active      bool // the subscription is polling now (false when removed or done)
	Busy        bool // a fetch is in flight
}

const (
	maxRetired = 50
	retiredTTL = 60 * time.Minute
	fencePfx   = "ctx#"
)

// fence returns the "ctx#<gen>:" prefix of a key, or "" when it has none.
func fence(k Key) string {
	s := string(k)
	if !strings.HasPrefix(s, fencePfx) {
		return ""
	}
	if i := strings.IndexByte(s, ':'); i > 0 {
		return s[:i+1]
	}
	return ""
}

// Poller schedules fetches for the active set of jobs.
type Poller struct {
	send       func(tea.Msg)
	multiplier func() float64
	after      func(time.Duration) <-chan time.Time
	now        func() time.Time

	mu      sync.Mutex
	entries map[Key]*entry
	retired map[Key]retiredStats // removed subscriptions, kept for Snapshot
	fence   string               // context-generation prefix of the live keys
	stopped bool
	wg      sync.WaitGroup
}

// New builds a Poller. send must be safe for concurrent use.
func New(send func(tea.Msg), multiplier func() float64, after func(time.Duration) <-chan time.Time) *Poller {
	return &Poller{send: send, multiplier: multiplier, after: after, now: time.Now, entries: map[Key]*entry{}, retired: map[Key]retiredStats{}}
}

// Set replaces the active jobs: absent keys are cancelled, kept keys keep
// their schedule (adopting the new Job), new keys fetch immediately. Jobs with
// Interval <= 0 are skipped (treated as absent).
//
// A message for a removed key may still arrive after Set returns, because
// program.Send can block past the cancellation. Consumers must drop messages
// whose key is not currently subscribed.
func (p *Poller) Set(jobs []Job) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	next := make(map[Key]struct{}, len(jobs))
	for _, j := range jobs {
		if j.Interval > 0 {
			next[j.Key] = struct{}{}
		}
	}
	now := p.now()
	p.adoptFence(jobs)
	for k, e := range p.entries {
		if _, ok := next[k]; !ok {
			e.cancel()
			p.retire(k, e, now)
			delete(p.entries, k)
		}
	}
	for _, j := range jobs {
		if j.Interval <= 0 {
			continue
		}
		if e, ok := p.entries[j.Key]; ok {
			e.mu.Lock()
			e.job = j
			e.mu.Unlock()
			continue
		}
		p.start(j)
	}
}

// adoptFence switches to the context generation of the first active job whose
// key carries a different fence, dropping the retired stats of the old one.
// The caller holds p.mu.
func (p *Poller) adoptFence(jobs []Job) {
	for _, j := range jobs {
		if f := fence(j.Key); j.Interval > 0 && f != "" && f != p.fence {
			// A new context generation: stats of the old one are meaningless.
			p.fence = f
			clear(p.retired)
			return
		}
	}
}

// start registers a new entry for j, resuming its retired stats, and launches
// its goroutine. The caller holds p.mu.
func (p *Poller) start(j Job) {
	ctx, cancel := context.WithCancel(context.Background())
	e := &entry{cancel: cancel, job: j}
	if r, ok := p.retired[j.Key]; ok {
		e.stats = r.stats
		e.busy, e.done = false, false
		delete(p.retired, j.Key)
	}
	p.entries[j.Key] = e
	p.wg.Add(1)
	go p.run(ctx, e)
}

// retire keeps the stats of a removed entry. The caller holds p.mu.
func (p *Poller) retire(k Key, e *entry, now time.Time) {
	e.mu.Lock()
	r := retiredStats{stats: e.stats, base: e.job.Interval, at: now}
	e.mu.Unlock()
	r.busy = false
	p.retired[k] = r
	p.pruneRetired(now)
}

// pruneRetired drops expired entries, then the oldest beyond maxRetired.
func (p *Poller) pruneRetired(now time.Time) {
	for k, r := range p.retired {
		if now.Sub(r.at) > retiredTTL {
			delete(p.retired, k)
		}
	}
	for len(p.retired) > maxRetired {
		var oldest Key
		var at time.Time
		for k, r := range p.retired {
			if at.IsZero() || r.at.Before(at) {
				oldest, at = k, r.at
			}
		}
		delete(p.retired, oldest)
	}
}

// Snapshot returns one JobInfo per live subscription (Active unless its job is
// done) and per recently removed one (Active false), sorted by key. Removed
// entries matter because a view such as :ratelimit has no subscriptions of
// its own, so the shell removes everything while it is on top.
func (p *Poller) Snapshot() []JobInfo {
	m := p.floorMultiplier()
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneRetired(now)
	out := make([]JobInfo, 0, len(p.entries)+len(p.retired))
	for k, e := range p.entries {
		e.mu.Lock()
		out = append(out, info(k, e.job.Interval, e.stats, m, now, !e.done))
		e.mu.Unlock()
	}
	for k, r := range p.retired {
		out = append(out, info(k, r.base, r.stats, m, now, false))
	}
	slices.SortFunc(out, func(a, b JobInfo) int { return strings.Compare(string(a.Key), string(b.Key)) })
	return out
}

func info(k Key, base time.Duration, s stats, m float64, now time.Time, active bool) JobInfo {
	eff := s.next
	if eff <= 0 {
		eff = time.Duration(float64(base) * m)
	}
	calls := 0
	if active {
		calls = len(trimCalls(s.calls, now))
	}
	return JobInfo{
		Key: k, Base: base, Effective: eff, LastRun: s.lastRun, CallsPerMin: calls,
		Errors: s.errors, Active: active, Busy: s.busy && active,
	}
}

// Stop cancels every job and waits for the goroutines to exit. Call it after
// program.Run returns, never from Update (send may block and deadlock).
func (p *Poller) Stop() {
	p.mu.Lock()
	p.stopped = true
	for k, e := range p.entries {
		e.cancel()
		delete(p.entries, k)
	}
	p.mu.Unlock()
	p.wg.Wait()
}

func (p *Poller) run(ctx context.Context, e *entry) {
	defer p.wg.Done()
	errs := 0
	for {
		if ctx.Err() != nil {
			return
		}
		stop, failed := p.fetchOnce(ctx, e)
		if stop {
			return
		}
		if failed {
			errs++
		} else {
			errs = 0
		}
		// Re-read: Set may have adopted a new interval during the fetch.
		delay := p.delay(e.current().Interval, errs)
		e.setNext(delay)
		select {
		case <-ctx.Done():
			return
		case <-p.after(delay):
		}
	}
}

// fetchOnce runs one fetch and sends its activity, error or message. stop
// reports that the loop must end (cancelled, or the job is done); failed that
// the fetch returned an error.
func (p *Poller) fetchOnce(ctx context.Context, e *entry) (stop, failed bool) {
	job := e.current()
	e.begin(p.now())
	p.send(ActivityMsg{Key: job.Key, Busy: true})
	fctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	msg, done, err := safeFetch(fctx, job)
	cancel()
	e.end(err != nil && ctx.Err() == nil)
	p.send(ActivityMsg{Key: job.Key, Busy: false})
	if ctx.Err() != nil {
		return true, false
	}
	if err != nil {
		p.send(ErrMsg{Key: job.Key, Err: err})
		return false, true
	}
	if msg != nil {
		p.send(msg)
	}
	if done {
		e.setDone()
		return true, false
	}
	return false, false
}

// safeFetch calls job.Fetch and turns a panic into an error so one bad fetch
// backs off instead of crashing the process.
func safeFetch(ctx context.Context, job Job) (msg tea.Msg, done bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			msg, done, err = nil, false, fmt.Errorf("fetch panicked: %v", r)
		}
	}()
	return job.Fetch(ctx)
}

// floorMultiplier returns the poll multiplier, at least 1 (NaN counts as 1).
func (p *Poller) floorMultiplier() float64 {
	if m := p.multiplier(); m >= 1 {
		return m
	}
	return 1
}

func (p *Poller) delay(interval time.Duration, errs int) time.Duration {
	m := p.floorMultiplier()
	base := time.Duration(float64(interval) * m)
	limit := max(maxBackoff, base)
	d := base
	for i := 0; i < errs && d < limit; i++ {
		d *= 2
	}
	return min(d, limit)
}
