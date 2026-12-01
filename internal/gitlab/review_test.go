package gitlab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type closeCounter struct {
	io.Reader
	closed int
}

func (c *closeCounter) Close() error { c.closed++; return nil }

type bodyCase struct {
	status int
	rng    bool
	body   string
	want   string // the body after the transport
}

func TestErrBodyTransportKeepsOrReplaces(t *testing.T) {
	big := strings.Repeat("b", maxErrBody+1)
	cases := []bodyCase{
		{200, false, big, big},
		{201, false, big, big},
		{202, false, big, big},
		{204, false, big, big},
		{206, true, big, big},
		{203, false, big, oversizeErrBody},
		{300, false, big, oversizeErrBody},
		{302, false, big, oversizeErrBody},
		{206, false, big, oversizeErrBody},
		{400, false, big, oversizeErrBody},
		{500, false, big, oversizeErrBody},
		{500, false, "small", "small"},
		{302, false, "", ""},
	}
	for _, c := range cases {
		runBodyCase(t, c)
	}
}

// runBodyCase sends one response through errBodyTransport and checks the body
// and how often the original body was closed (only a replaced body is).
func runBodyCase(t *testing.T, c bodyCase) {
	t.Helper()
	body := &closeCounter{Reader: strings.NewReader(c.body)}
	tr := errBodyTransport{base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: c.status, Header: http.Header{}, Body: body}, nil
	})}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://h/x", http.NoBody)
	if c.rng {
		req.Header.Set("Range", "bytes=0-")
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, _ := io.ReadAll(resp.Body)
	if string(got) != c.want {
		t.Errorf("status %d range %v: body %d bytes, want %d", c.status, c.rng, len(got), len(c.want))
	}
	if wantClosed := 0; !successBody(req, c.status) {
		wantClosed = 1
		if body.closed != wantClosed {
			t.Errorf("status %d: original body closed %d times, want 1", c.status, body.closed)
		}
	} else if body.closed != wantClosed {
		t.Errorf("status %d: success body closed by the transport", c.status)
	}
}

func TestErrBodyTransportReturnsContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	tr := errBodyTransport{base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		cancel()
		return &http.Response{StatusCode: http.StatusInternalServerError, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("x"))}, nil
	})}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://h/x", http.NoBody)
	resp, err := tr.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestWriteErrorTextIsAtMostOneMessage(t *testing.T) {
	c := newTestClient(t, serveRaw(t, 422, nil, func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"message":"` + strings.Repeat("w", 40<<10) + `"}`))
	}))
	err := c.ApproveMergeRequest(context.Background(), "g/p", 1)
	// one cut message (512 bytes + the ellipsis) plus the operation prefix
	if err == nil || len(err.Error()) > len("approve merge request: ")+maxErrMessage+len("…") {
		t.Fatalf("err is %d bytes", len(fmt.Sprint(err)))
	}
}

func TestTokenScopesFallbackRefusedKeepsTheSelfError(t *testing.T) {
	for name, tc := range map[string]struct {
		selfStatus int
		wantRedir  bool
		want401    bool
	}{
		"only the fallback is refused": {http.StatusUnauthorized, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "personal_access_tokens") {
					w.WriteHeader(tc.selfStatus)
					return
				}
				http.Redirect(w, r, "https://sso.example/login", http.StatusFound)
			}))
			t.Cleanup(srv.Close)
			_, err := newTestClient(t, srv).TokenScopes(context.Background())
			if IsRedirectRefused(err) != tc.wantRedir || (StatusCode(err) == http.StatusUnauthorized) != tc.want401 {
				t.Fatalf("err = %v (status %d)", err, StatusCode(err))
			}
		})
	}
}

func TestTokenScopesFirstCallRefusedIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://sso.example/login", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	if _, err := newTestClient(t, srv).TokenScopes(context.Background()); !IsRedirectRefused(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestForeign401DoesNotRefreshOrCarryTheToken(t *testing.T) {
	var hits, authed atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "" {
			authed.Add(1)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(other.Close)
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/trace", http.StatusFound)
	}))
	t.Cleanup(home.Close)
	var refreshes atomic.Int32
	c, err := New(home.URL, "tokA", WithHTTPClient(home.Client()), WithTokenRefresher(func() (string, error) {
		refreshes.Add(1)
		return "tokB", nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.JobTrace(context.Background(), "g/p", 1, 0)
	if err == nil || StatusCode(err) == http.StatusUnauthorized {
		t.Fatalf("err = %v: a storage 401 must not look like GitLab's", err)
	}
	if refreshes.Load() != 0 || hits.Load() != 1 || authed.Load() != 0 {
		t.Fatalf("refreshes %d, hits %d, authorized hits %d", refreshes.Load(), hits.Load(), authed.Load())
	}
}

func TestJobTraceShowsTheNetworkReason(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL
	dead.Close()
	c, err := New(url, "tok")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.JobTrace(context.Background(), "g/p", 1, 0)
	if err == nil || !strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("err = %v", err)
	}
}

type headerRecorder struct{ auth []string }

func TestExplicitDefaultPortIsTheGitLabOrigin(t *testing.T) {
	var rec headerRecorder
	stub := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec.auth = append(rec.auth, r.Header.Get("Authorization"))
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
	})}
	c, err := New("https://gitlab.example:443", "tok", WithHTTPClient(stub))
	if err != nil {
		t.Fatal(err)
	}
	if raw(c).baseURL != "https://gitlab.example" {
		t.Fatalf("baseURL %q", raw(c).baseURL)
	}
	for _, u := range []string{"https://gitlab.example:443/x", "https://GITLAB.example/x", "https://gitlab.example:8443/x"} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, u, http.NoBody)
		resp, err := raw(c).http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if rec.auth[0] == "" || rec.auth[1] == "" || rec.auth[2] != "" {
		t.Fatalf("Authorization per request: %q", rec.auth)
	}
}
