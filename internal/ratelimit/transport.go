// Package ratelimit provides an http.RoundTripper that tracks GitLab rate-limit
// headers, throttles outgoing requests and retries on HTTP 429.
package ratelimit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Stats is a point-in-time copy of the observed rate-limit state.
type Stats struct {
	Observed            bool
	Limit, Remaining    int
	Reset               time.Time
	Requests, Throttled int64
	LastStatus          int
}

// Transport wraps Base with a token bucket, header tracking and 429 retries.
type Transport struct {
	Base       http.RoundTripper
	Limiter    *rate.Limiter // nil -> rate.NewLimiter(5, 10)
	MaxRetries int           // 0 -> 2
	Sleep      func(context.Context, time.Duration) error
	Now        func() time.Time
	History    *History // nil -> nothing is recorded
	MaxBody    int64    // 0 -> MaxBodyBytes; larger bodies fail the read
	// Host is the GitLab host (URL host, with port). A response from another
	// host neither updates the stats and history nor is retried on 429. Empty
	// treats every host as GitLab.
	Host string

	once  sync.Once
	mu    sync.Mutex
	stats Stats
	level float64 // last recorded multiplier, 0 until the first observation
}

// maxRetryDelay caps any single 429 wait.
const maxRetryDelay = 60 * time.Second

// maxDrainBody caps how much of a 429 body is read before the connection is
// reused, so an endless body from a hostile server cannot stall a retry.
const maxDrainBody = 64 << 10

// MaxBodyBytes caps how many (decompressed) bytes any response body may yield.
// It is the GraphQL cap of internal/gitlab and plenty for a REST list; traces
// and downloads raise it per request with WithMaxBody.
const MaxBodyBytes = 16 << 20

// ErrBodyTooLarge is returned by a response body read past the cap. It carries
// no body content.
var ErrBodyTooLarge = errors.New("gitlab: response body exceeds the response size limit")

type maxBodyKey struct{}

// WithMaxBody raises or lowers the response body cap to n for requests made
// with the returned context, including their redirects.
func WithMaxBody(ctx context.Context, n int64) context.Context {
	return context.WithValue(ctx, maxBodyKey{}, n)
}

// bodyCap is the cap for a request: the context's, else the transport's.
func (t *Transport) bodyCap(ctx context.Context) int64 {
	if n, ok := ctx.Value(maxBodyKey{}).(int64); ok && n > 0 {
		return n
	}
	return t.MaxBody
}

// foreign reports whether req goes to a host other than the GitLab host.
func (t *Transport) foreign(req *http.Request) bool {
	if t.Host == "" {
		return false
	}
	k := HostKey(req.URL.Scheme, req.URL.Host)
	return k == "" || k != HostKey(req.URL.Scheme, t.Host)
}

// cappedBody fails reads once more than left bytes have been delivered.
type cappedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *cappedBody) Read(p []byte) (int, error) {
	if b.left < 0 {
		return 0, ErrBodyTooLarge
	}
	if len(p) == 0 {
		return 0, nil
	}
	if b.left < int64(len(p)) { // left+1 could overflow
		p = p[:b.left+1]
	}
	n, err := b.rc.Read(p)
	if int64(n) > b.left {
		n = int(b.left)
		b.left = -1
		return n, ErrBodyTooLarge
	}
	b.left -= int64(n)
	return n, err
}

func (b *cappedBody) Close() error { return b.rc.Close() }

func (t *Transport) init() {
	t.once.Do(func() {
		if t.Base == nil {
			t.Base = http.DefaultTransport
		}
		if t.Limiter == nil {
			t.Limiter = rate.NewLimiter(5, 10)
		}
		if t.MaxRetries == 0 {
			t.MaxRetries = 2
		}
		if t.Sleep == nil {
			t.Sleep = sleep
		}
		if t.Now == nil {
			t.Now = time.Now
		}
		if t.MaxBody <= 0 {
			t.MaxBody = MaxBodyBytes
		}
	})
}

func sleep(ctx context.Context, d time.Duration) error {
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-tm.C:
		return nil
	}
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.init()
	ctx := req.Context()
	for attempt := 0; ; attempt++ {
		if err := t.Limiter.Wait(ctx); err != nil {
			return nil, err
		}
		r, err := requestForAttempt(req, attempt)
		if err != nil {
			return nil, err
		}
		resp, err := t.Base.RoundTrip(r)
		if err != nil {
			return nil, err
		}
		if t.observe(req, resp) || resp.StatusCode != http.StatusTooManyRequests {
			return resp, nil
		}
		t.mu.Lock()
		t.stats.Throttled++
		t.mu.Unlock()
		wait, retry := t.retryWait(ctx, resp, attempt)
		if !retry {
			return resp, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBody))
		_ = resp.Body.Close()
		if err := t.Sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// observe caps resp's body and records it. It reports true for a response of
// a foreign host, which is neither recorded nor retried.
func (t *Transport) observe(req *http.Request, resp *http.Response) (foreign bool) {
	if resp.Body != nil {
		resp.Body = &cappedBody{rc: resp.Body, left: t.bodyCap(req.Context())}
	}
	if t.foreign(req) {
		return true
	}
	t.record(resp)
	return false
}

// requestForAttempt returns req for the first attempt and a clone with a fresh
// body for a retry. A retry of a request with a body needs GetBody.
func requestForAttempt(req *http.Request, attempt int) (*http.Request, error) {
	if attempt == 0 || req.Body == nil || req.Body == http.NoBody {
		return req, nil
	}
	if req.GetBody == nil {
		return nil, errors.New("ratelimit: cannot retry request without GetBody")
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	r := req.Clone(req.Context())
	r.Body = body
	return r, nil
}

// retryWait decides whether a 429 response is retried and how long to wait:
// not when the retries are used up or the wait would pass the context deadline.
func (t *Transport) retryWait(ctx context.Context, resp *http.Response, attempt int) (time.Duration, bool) {
	if attempt >= t.MaxRetries {
		return 0, false
	}
	wait := min(t.retryDelay(resp), maxRetryDelay)
	if dl, ok := ctx.Deadline(); ok && dl.Before(t.Now().Add(wait)) {
		return 0, false
	}
	return wait, true
}

func (t *Transport) retryDelay(resp *http.Response) time.Duration {
	if v := resp.Header.Get("Retry-After"); v != "" {
		if d, ok := t.parseRetryAfter(v); ok {
			return d
		}
	}
	if v := resp.Header.Get("RateLimit-Reset"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			if d := time.Unix(n, 0).Sub(t.Now()); d > 0 {
				return d
			}
		}
	}
	return time.Second
}

// parseRetryAfter reads delta-seconds or an HTTP date, clamped to
// [0, maxRetryDelay]. The clamp comes before any multiplication, so a huge
// value cannot overflow a Duration into a negative wait.
func (t *Transport) parseRetryAfter(v string) (time.Duration, bool) {
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n < 0 {
			return 0, false
		}
		return time.Duration(min(n, int64(maxRetryDelay/time.Second))) * time.Second, true
	}
	if at, err := http.ParseTime(v); err == nil {
		return min(max(at.Sub(t.Now()), 0), maxRetryDelay), true
	}
	return 0, false
}

func (t *Transport) record(resp *http.Response) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer t.recordHistoryLocked(resp)
	t.stats.Requests++
	t.stats.LastStatus = resp.StatusCode
	lim, e1 := strconv.Atoi(resp.Header.Get("RateLimit-Limit"))
	rem, e2 := strconv.Atoi(resp.Header.Get("RateLimit-Remaining"))
	if e1 != nil || e2 != nil {
		return
	}
	t.stats.Observed = true
	t.stats.Limit = lim
	t.stats.Remaining = rem
	if reset, err := strconv.ParseInt(resp.Header.Get("RateLimit-Reset"), 10, 64); err == nil {
		t.stats.Reset = time.Unix(reset, 0)
	}
}

// recordHistoryLocked feeds History with the request, any 429/5xx and a
// multiplier level change ("slow" above 1, "normal" back at 1). The caller
// holds t.mu, so events keep the order of the stats updates; lock order is
// t.mu, then History's mutex.
func (t *Transport) recordHistoryLocked(resp *http.Response) {
	h := t.History
	if h == nil {
		return
	}
	h.RecordRequest()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		h.RecordEvent("429", "too many requests")
	case resp.StatusCode >= 500:
		h.RecordEvent("5xx", strconv.Itoa(resp.StatusCode)+" "+http.StatusText(resp.StatusCode))
	}
	lvl := MultiplierAt(t.stats, t.Now())
	prev := t.level
	t.level = lvl
	switch {
	case lvl > 1 && lvl != prev:
		h.RecordEvent("slow", "polling ×"+strconv.FormatFloat(lvl, 'f', -1, 64))
	case lvl == 1 && prev > 1:
		h.RecordEvent("normal", "polling ×1")
	}
}

// Snapshot returns a copy of the current stats. Once the window's Reset time
// has passed, the observed numbers are stale and reported as unobserved.
func (t *Transport) Snapshot() Stats {
	t.init()
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.stats
	if s.Observed && !s.Reset.IsZero() && s.Reset.Before(t.Now()) {
		s.Observed = false
	}
	return s
}

// Multiplier returns the poll-interval multiplier for the given stats: 1 when
// unobserved or plenty of budget remains, up to 8 when nearly exhausted.
func Multiplier(s Stats) float64 { return MultiplierAt(s, time.Now()) }

// MultiplierAt is Multiplier with an explicit clock: stats whose Reset time is
// already in the past are treated as unobserved.
func MultiplierAt(s Stats, now time.Time) float64 {
	if !s.Observed || s.Limit <= 0 || (!s.Reset.IsZero() && s.Reset.Before(now)) {
		return 1
	}
	ratio := float64(s.Remaining) / float64(s.Limit)
	switch {
	case ratio > 0.5:
		return 1
	case ratio > 0.2:
		return 2
	case ratio > 0.05:
		return 4
	default:
		return 8
	}
}
