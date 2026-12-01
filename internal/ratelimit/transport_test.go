package ratelimit

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

type fakeBase struct {
	responses []fakeResp
	bodies    []string
	calls     int
}

func (f *fakeBase) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		f.bodies = append(f.bodies, string(b))
	}
	i := f.calls
	if i >= len(f.responses) {
		i = len(f.responses) - 1
	}
	f.calls++
	r := f.responses[i].build()
	r.Request = req
	return r, nil
}

// fakeResp describes a canned response; build makes a fresh one per RoundTrip.
type fakeResp struct {
	status int
	h      map[string]string
}

func resp(status int, h map[string]string) fakeResp { return fakeResp{status, h} }

func (f fakeResp) build() *http.Response {
	r := &http.Response{StatusCode: f.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}
	for k, v := range f.h {
		r.Header.Set(k, v)
	}
	return r
}

func newTransport(base http.RoundTripper, slept *[]time.Duration) *Transport {
	return &Transport{
		Base:    base,
		Limiter: rate.NewLimiter(rate.Inf, 1),
		Sleep: func(_ context.Context, d time.Duration) error {
			*slept = append(*slept, d)
			return nil
		},
		Now: func() time.Time { return time.Unix(1764199990, 0) },
	}
}

// do sends one request and returns the response status; the body is closed.
func do(t *testing.T, tr *Transport, method, body string) int {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, "http://example.test/x", rd)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func TestTransportRecordsHeaders(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{resp(200, map[string]string{
		"RateLimit-Limit": "2000", "RateLimit-Remaining": "1873", "RateLimit-Reset": "1764200000",
	})}}
	tr := newTransport(base, &slept)
	do(t, tr, "GET", "")
	got := tr.Snapshot()
	want := Stats{Observed: true, Limit: 2000, Remaining: 1873, Reset: time.Unix(1764200000, 0), Requests: 1, LastStatus: 200}
	if !got.Reset.Equal(want.Reset) {
		t.Fatalf("reset %v", got.Reset)
	}
	got.Reset, want.Reset = time.Time{}, time.Time{}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestTransport429RetryAfter(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"Retry-After": "2"}), resp(200, nil)}}
	tr := newTransport(base, &slept)
	status := do(t, tr, "GET", "")
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if len(slept) != 1 || slept[0] != 2*time.Second {
		t.Fatalf("slept %v", slept)
	}
	s := tr.Snapshot()
	if s.Throttled != 1 || s.Requests != 2 {
		t.Fatalf("stats %+v", s)
	}
}

func TestTransport429GivesUp(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"Retry-After": "1"})}}
	tr := newTransport(base, &slept)
	status := do(t, tr, "GET", "")
	if status != http.StatusTooManyRequests {
		t.Fatalf("status %d", status)
	}
	if base.calls != 3 {
		t.Fatalf("calls %d", base.calls)
	}
	if got := tr.Snapshot().Throttled; got != 3 {
		t.Fatalf("throttled %d", got)
	}
}

func TestTransportReplaysBody(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"Retry-After": "1"}), resp(200, nil)}}
	tr := newTransport(base, &slept)
	do(t, tr, "POST", `{"q":1}`)
	if len(base.bodies) != 2 || base.bodies[0] != `{"q":1}` || base.bodies[1] != `{"q":1}` {
		t.Fatalf("bodies %q", base.bodies)
	}
}

func TestTransport429FallsBackToReset(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"RateLimit-Reset": "1764200000"}), resp(200, nil)}}
	tr := newTransport(base, &slept)
	do(t, tr, "GET", "")
	if len(slept) != 1 || slept[0] != 10*time.Second {
		t.Fatalf("slept %v", slept)
	}
}

func TestMultiplier(t *testing.T) {
	tests := []struct {
		name string
		s    Stats
		want float64
	}{
		{"unobserved", Stats{}, 1},
		{"full", Stats{Observed: true, Limit: 2000, Remaining: 2000}, 1},
		{"half", Stats{Observed: true, Limit: 2000, Remaining: 1000}, 2},
		{"401", Stats{Observed: true, Limit: 2000, Remaining: 401}, 2},
		{"400", Stats{Observed: true, Limit: 2000, Remaining: 400}, 4},
		{"101", Stats{Observed: true, Limit: 2000, Remaining: 101}, 4},
		{"100", Stats{Observed: true, Limit: 2000, Remaining: 100}, 8},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Multiplier(tt.s); got != tt.want {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}

func TestTransport429DelayCapped(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"Retry-After": "3600"}), resp(200, nil)}}
	tr := newTransport(base, &slept)
	do(t, tr, "GET", "")
	if len(slept) != 1 || slept[0] != 60*time.Second {
		t.Fatalf("slept %v", slept)
	}
}

func TestTransport429DeadlineReturnsEarly(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"Retry-After": "5"}), resp(200, nil)}}
	tr := newTransport(base, &slept)
	tr.Now = time.Now
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.test/x", nil)
	res, err := tr.RoundTrip(req)
	if err != nil || res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("res %v err %v", res, err)
	}
	_ = res.Body.Close()
	if len(slept) != 0 || base.calls != 1 || tr.Snapshot().Throttled != 1 {
		t.Fatalf("slept %v calls %d stats %+v", slept, base.calls, tr.Snapshot())
	}
}

func TestTransportCtxCancelDuringSleep(t *testing.T) {
	base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"Retry-After": "30"}), resp(200, nil)}}
	tr := &Transport{Base: base, Limiter: rate.NewLimiter(rate.Inf, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.test/x", nil)
	if res, err := tr.RoundTrip(req); err == nil {
		_ = res.Body.Close()
		t.Fatal("expected cancellation error")
	}
}

type okBase struct{}

func (okBase) RoundTrip(*http.Request) (*http.Response, error) { return resp(200, nil).build(), nil }

func TestTransportConcurrentSnapshot(t *testing.T) {
	tr := &Transport{Base: okBase{}, Limiter: rate.NewLimiter(rate.Inf, 1)}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.test/x", nil)
			if res, err := tr.RoundTrip(req); err != nil {
				t.Error(err)
			} else {
				_ = res.Body.Close()
			}
			_ = tr.Snapshot()
		}()
	}
	wg.Wait()
	if got := tr.Snapshot().Requests; got != 20 {
		t.Fatalf("requests %d", got)
	}
}

func TestTransportNoHeadersKeepsUnobserved(t *testing.T) {
	var slept []time.Duration
	tr := newTransport(&fakeBase{responses: []fakeResp{resp(200, nil)}}, &slept)
	do(t, tr, "GET", "")
	if s := tr.Snapshot(); s.Observed || s.Requests != 1 {
		t.Fatalf("stats %+v", s)
	}
	tr = newTransport(&fakeBase{responses: []fakeResp{
		resp(200, map[string]string{"RateLimit-Limit": "100", "RateLimit-Remaining": "90", "RateLimit-Reset": "1764200000"}),
		resp(200, nil),
	}}, &slept)
	do(t, tr, "GET", "")
	do(t, tr, "GET", "")
	if s := tr.Snapshot(); !s.Observed || s.Remaining != 90 {
		t.Fatalf("headerless response changed stats: %+v", s)
	}
}

func TestMultiplierIgnoresPastReset(t *testing.T) {
	now := time.Unix(1764199990, 0)
	s := Stats{Observed: true, Limit: 100, Remaining: 1, Reset: now.Add(-time.Second)}
	if got := MultiplierAt(s, now); got != 1 {
		t.Fatalf("past reset multiplier = %v", got)
	}
	s.Reset = now.Add(time.Minute)
	if got := MultiplierAt(s, now); got != 8 {
		t.Fatalf("future reset multiplier = %v", got)
	}
	var slept []time.Duration
	tr := newTransport(&fakeBase{responses: []fakeResp{
		resp(200, map[string]string{"RateLimit-Limit": "100", "RateLimit-Remaining": "1", "RateLimit-Reset": "1764199980"}),
	}}, &slept)
	do(t, tr, "GET", "")
	if tr.Snapshot().Observed {
		t.Fatal("stale stats still observed")
	}
}

// endless is a body that never ends; read counts the bytes handed out.
type endless struct{ read *int64 }

func (e endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	*e.read += int64(len(p))
	return len(p), nil
}

func (e endless) Close() error { return nil }

// recordingBase answers 429 with an endless body once, then 200, and records
// the token header and body of every request.
type recordingBase struct {
	read   int64
	tokens []string
	bodies []string
}

func (b *recordingBase) RoundTrip(req *http.Request) (*http.Response, error) {
	b.tokens = append(b.tokens, req.Header.Get("PRIVATE-TOKEN"))
	if req.Body != nil {
		raw, _ := io.ReadAll(req.Body)
		b.bodies = append(b.bodies, string(raw))
	}
	if len(b.tokens) == 1 {
		return &http.Response{
			StatusCode: http.StatusTooManyRequests, Request: req,
			Header: http.Header{"Retry-After": []string{"1"}}, Body: endless{&b.read},
		}, nil
	}
	return &http.Response{StatusCode: http.StatusOK, Request: req, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func newRecordingRequest(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://example.test/x", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("PRIVATE-TOKEN", "glpat-test")
	return req
}

func TestTransport429EndlessBodyDrainIsBounded(t *testing.T) {
	var slept []time.Duration
	base := &recordingBase{}
	res, err := newTransport(base, &slept).RoundTrip(newRecordingRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 after one retry", res.StatusCode)
	}
	if base.read > maxDrainBody+32<<10 {
		t.Fatalf("drained %d bytes of the 429 body, want at most about %d", base.read, maxDrainBody)
	}
}

func TestTransportRetryKeepsHeadersAndBody(t *testing.T) {
	var slept []time.Duration
	base := &recordingBase{}
	res, err := newTransport(base, &slept).RoundTrip(newRecordingRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	want := []string{"glpat-test", "glpat-test"}
	if strings.Join(base.tokens, ",") != strings.Join(want, ",") {
		t.Fatalf("tokens per attempt = %q, want %q", base.tokens, want)
	}
	if strings.Join(base.bodies, ",") != "payload,payload" {
		t.Fatalf("bodies per attempt = %q, want the full body twice", base.bodies)
	}
}

func TestTransportRetryWithoutGetBodyFails(t *testing.T) {
	var slept []time.Duration
	req := newRecordingRequest(t)
	req.GetBody = nil
	res, err := newTransport(&recordingBase{}, &slept).RoundTrip(req)
	if res != nil {
		_ = res.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "GetBody") {
		t.Fatalf("err = %v, want the cannot-retry-without-GetBody error", err)
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func capResp(r *http.Request, n int) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{}, Request: r,
		Body: io.NopCloser(strings.NewReader(strings.Repeat("s", n))),
	}
}

func TestBodyCap(t *testing.T) {
	size := 25
	tr := &Transport{MaxBody: 10, Base: rtFunc(func(r *http.Request) (*http.Response, error) { return capResp(r, size), nil })}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://x/", http.NoBody)
	got, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = got.Body.Close() }()
	b, err := io.ReadAll(got.Body)
	if !errors.Is(err, ErrBodyTooLarge) || len(b) != 10 || strings.Contains(err.Error(), "ssss") {
		t.Fatalf("read %d bytes, err %v", len(b), err)
	}
	if _, err := got.Body.Read(make([]byte, 4)); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("second read: %v", err)
	}
	size = 10 // exactly at the cap is fine
	got2, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = got2.Body.Close() }()
	if b, err := io.ReadAll(got2.Body); err != nil || len(b) != 10 {
		t.Fatalf("at cap: %d bytes, err %v", len(b), err)
	}
}

func TestEventDetailIgnoresRawStatus(t *testing.T) {
	h := &History{}
	tr := &Transport{History: h, Base: rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable, Status: "503 evil\x1b[2J",
			Header: http.Header{}, Body: http.NoBody, Request: r,
		}, nil
	})}
	resp, err := tr.RoundTrip(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://x/", http.NoBody))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	ev := h.Events()
	if len(ev) == 0 || ev[0].Detail != "503 Service Unavailable" {
		t.Fatalf("events %+v", ev)
	}
}

func TestWithMaxBodyOverridesCap(t *testing.T) {
	tr := &Transport{MaxBody: 10, Base: rtFunc(func(r *http.Request) (*http.Response, error) { return capResp(r, 25), nil })}
	for _, tc := range []struct {
		limit   int64
		wantErr bool
	}{{30, false}, {5, true}} {
		ctx := WithMaxBody(context.Background(), tc.limit)
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://x/", http.NoBody)
		got, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(got.Body)
		_ = got.Body.Close()
		if tc.wantErr != errors.Is(err, ErrBodyTooLarge) || (!tc.wantErr && len(b) != 25) {
			t.Fatalf("limit %d: %d bytes, err %v", tc.limit, len(b), err)
		}
	}
}

func TestTransportForeignHostIsNotRecorded(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{
		"RateLimit-Limit": "100", "RateLimit-Remaining": "0", "RateLimit-Reset": "1764200000", "Retry-After": "1",
	}), resp(200, nil)}}
	tr := newTransport(base, &slept)
	tr.Host = "gitlab.test"
	h := &History{}
	tr.History = h
	if status := do(t, tr, "GET", ""); status != http.StatusTooManyRequests { // example.test is foreign
		t.Fatalf("status %d, want 429 without retry", status)
	}
	if base.calls != 1 || len(slept) != 0 {
		t.Fatalf("calls %d, slept %v", base.calls, slept)
	}
	if s := tr.Snapshot(); s != (Stats{}) {
		t.Fatalf("stats changed: %+v", s)
	}
	if lvl := Multiplier(tr.Snapshot()); lvl != 1 {
		t.Fatalf("multiplier %v", lvl)
	}
}

func TestBodyCapMaxInt64DoesNotOverflow(t *testing.T) {
	tr := &Transport{MaxBody: math.MaxInt64, Base: rtFunc(func(r *http.Request) (*http.Response, error) { return capResp(r, 25), nil })}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://x/", http.NoBody)
	got, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = got.Body.Close() }()
	if b, err := io.ReadAll(got.Body); err != nil || len(b) != 25 {
		t.Fatalf("%d bytes, err %v", len(b), err)
	}
}
