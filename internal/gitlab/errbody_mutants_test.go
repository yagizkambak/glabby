package gitlab

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// countingBody delivers n bytes of 'x' and counts what was read.
type countingBody struct {
	left int64
	read *atomic.Int64
}

func (b *countingBody) Read(p []byte) (int, error) {
	if b.left == 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), b.left)
	for i := range n {
		p[i] = 'x'
	}
	b.left -= n
	b.read.Add(n)
	return int(n), nil
}
func (*countingBody) Close() error { return nil }

func stubClient(t *testing.T, rt http.RoundTripper) Client {
	t.Helper()
	c, err := New("http://127.0.0.1:1", "tok", WithHTTPClient(&http.Client{Transport: rt}))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// client-go counts a 304 as a success; no conditional request is sent, so for
// us it is an error.
func TestNotModifiedIsAnError(t *testing.T) {
	closed := false
	c := stubClient(t, roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusNotModified, Status: "304 Not Modified", Header: http.Header{}, Request: r,
			Body: closeSpy{strings.NewReader(`{"id":7,"username":"mallory"}`), &closed},
		}, nil
	}))
	u, err := c.CurrentUser(context.Background())
	if err == nil || u.ID != 0 || u.Username != "" {
		t.Fatalf("user = %+v, err = %v", u, err)
	}
	if want := "127.0.0.1:1: request failed: unexpected HTTP status 304"; err.Error() != want {
		t.Errorf("text %q, want %q", err.Error(), want)
	}
	if StatusCode(err) != 304 || !closed {
		t.Errorf("StatusCode = %d, body closed = %v, err = %v", StatusCode(err), closed, err)
	}
	if _, err := c.TokenScopes(context.Background()); err == nil {
		t.Error("TokenScopes accepted a 304")
	}
}

type closeSpy struct {
	io.Reader
	closed *bool
}

func (c closeSpy) Close() error { *c.closed = true; return nil }

// An error response is read up to maxErrBody bytes (plus the one that shows it
// is too large), not further.
func TestErrBodyTransportReadsAtMostTheLimit(t *testing.T) {
	var read atomic.Int64
	tr := errBodyTransport{base: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusInternalServerError, Header: http.Header{"Content-Encoding": {"gzip"}}, Request: r,
			ContentLength: 5 << 30, Body: &countingBody{left: 5 << 30, read: &read},
		}, nil
	})}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://x/", http.NoBody)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	if got := read.Load(); got != maxErrBody+1 {
		t.Errorf("read %d bytes of the body, want %d", got, maxErrBody+1)
	}
	if string(data) != oversizeErrBody || resp.ContentLength != int64(len(data)) || resp.Header.Get("Content-Encoding") != "" {
		t.Errorf("body %q, length %d, header %v", data, resp.ContentLength, resp.Header)
	}
	// exactly the limit is kept whole
	read.Store(0)
	exact := errBodyTransport{base: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusInternalServerError, Header: http.Header{}, Request: r, ContentLength: -1,
			Body: &countingBody{left: maxErrBody, read: &read},
		}, nil
	})}
	resp, _ = exact.RoundTrip(req)
	if data, _ = io.ReadAll(resp.Body); len(data) != maxErrBody || resp.ContentLength != maxErrBody {
		t.Errorf("exact limit: %d bytes, length %d", len(data), resp.ContentLength)
	}
}

func TestBoundMessagesCutsEachMessage(t *testing.T) {
	long := strings.Repeat("m", maxErrMessage*3)
	got := boundMessages([]string{long, "short"})
	if len(got) != 2 || len(got[0]) > maxErrMessage+len("…") || !strings.HasSuffix(got[0], "…") || got[1] != "short" {
		t.Errorf("got %d messages, first %d bytes", len(got), len(got[0]))
	}
	exact := strings.Repeat("m", maxErrMessage)
	if g := boundMessages([]string{exact}); g[0] != exact {
		t.Error("a message of exactly the limit must stay whole")
	}
	many := make([]string, maxErrMessages+5)
	for i := range many {
		many[i] = "e"
	}
	if g := boundMessages(many); len(g) != maxErrMessages+1 || g[maxErrMessages] != "…" {
		t.Errorf("kept %d", len(g))
	}
}
