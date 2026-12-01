package gitlab

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// helloLimit separates ML-KEM ClientHellos (>1.2 KB) from classical ones.
const helloLimit = 1000

// stallProxy forwards TCP to target, but never forwards a connection whose
// first TLS record (the ClientHello) is larger than helloLimit.
type stallProxy struct {
	addr    string
	stalled atomic.Int32
	done    chan struct{}
}

func newStallProxy(t *testing.T, target string) *stallProxy {
	t.Helper()
	ln := listen(t)
	p := &stallProxy{addr: ln.Addr().String(), done: make(chan struct{})}
	var wg sync.WaitGroup
	t.Cleanup(func() { close(p.done); _ = ln.Close(); wg.Wait() })
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() { defer wg.Done(); p.serve(c, target) }()
		}
	}()
	return p
}

func (p *stallProxy) serve(c net.Conn, target string) {
	defer func() { _ = c.Close() }()
	hdr := make([]byte, 5)
	if _, err := io.ReadFull(c, hdr); err != nil {
		return
	}
	n := int(hdr[3])<<8 | int(hdr[4])
	if n > helloLimit {
		p.stalled.Add(1)
		<-p.done
		return
	}
	up, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", target)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	if _, err := up.Write(hdr); err != nil {
		return
	}
	go func() { _, _ = io.Copy(up, c); _ = up.Close() }()
	_, _ = io.Copy(c, up)
}

// tlsEnv returns a fallback transport (ML-KEM explicitly preferred, so the
// test does not depend on the ambient GODEBUG) pointed through a stalling proxy.
func tlsEnv(t *testing.T, handler http.HandlerFunc) (*tlsFallback, *stallProxy, string) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	proxy := newStallProxy(t, srv.Listener.Addr().String())
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:          pool,
			MinVersion:       tls.VersionTLS12,
			CurvePreferences: []tls.CurveID{tls.X25519MLKEM768, tls.X25519},
		},
		TLSHandshakeTimeout: 200 * time.Millisecond,
		DisableKeepAlives:   true,
	}
	t.Cleanup(tr.CloseIdleConnections)
	return newTLSFallback(tr), proxy, "https://" + proxy.addr
}

func do(t *testing.T, f *tlsFallback, req *http.Request) (string, error) {
	t.Helper()
	resp, err := f.RoundTrip(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return string(b), nil
}

func get(t *testing.T, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func echo(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	_, _ = w.Write([]byte("ok:" + string(b)))
}

func TestTLSFallbackRetriesAndSticks(t *testing.T) {
	f, proxy, url := tlsEnv(t, echo)
	for i := range 2 {
		if got, err := do(t, f, get(t, url)); err != nil || got != "ok:" {
			t.Fatalf("request %d: %q, %v", i, got, err)
		}
	}
	if n := proxy.stalled.Load(); n != 1 {
		t.Fatalf("stalled handshakes = %d, want 1 (second request must skip the primary)", n)
	}
}

func TestTLSFallbackReplaysBody(t *testing.T) {
	f, _, url := tlsEnv(t, echo)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := do(t, f, req); err != nil || got != "ok:payload" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTLSFallbackSkipsNonReplayableBody(t *testing.T) {
	f, proxy, url := tlsEnv(t, echo)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, io.NopCloser(strings.NewReader("x")))
	if err != nil {
		t.Fatal(err)
	}
	_, err = do(t, f, req)
	if err == nil || !IsTLSHandshakeTimeout(err) {
		t.Fatalf("err = %v, want handshake timeout", err)
	}
	if f.sticky.len() > 0 || proxy.stalled.Load() != 1 {
		t.Fatalf("sticky=%v stalled=%d", f.sticky.len() > 0, proxy.stalled.Load())
	}
}

func TestTLSFallbackIgnoresOtherErrors(t *testing.T) {
	f, _, _ := tlsEnv(t, echo)
	ln := listen(t)
	addr := ln.Addr().String()
	_ = ln.Close() // connection refused
	if _, err := do(t, f, get(t, "https://"+addr)); err == nil || IsTLSHandshakeTimeout(err) {
		t.Fatalf("err = %v", err)
	}
	if f.sticky.len() > 0 {
		t.Fatal("sticky after non-timeout error")
	}
}

func TestTLSFallbackIgnoresContextCancel(t *testing.T) {
	f, proxy, url := tlsEnv(t, echo)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for proxy.stalled.Load() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	f.primary.(*http.Transport).TLSHandshakeTimeout = 5 * time.Second
	_, err := do(t, f, get(t, url).WithContext(ctx))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if f.sticky.len() > 0 || proxy.stalled.Load() != 1 {
		t.Fatalf("sticky=%v stalled=%d", f.sticky.len() > 0, proxy.stalled.Load())
	}
}

func TestTLSFallbackKeepsTLSSettings(t *testing.T) {
	f, _, _ := tlsEnv(t, echo)
	p := f.primary.(*http.Transport).TLSClientConfig
	fb := f.fallback.(*http.Transport).TLSClientConfig
	if fb == p || fb.RootCAs != p.RootCAs || fb.MinVersion != p.MinVersion {
		t.Fatal("fallback must clone the config and keep its settings")
	}
	if len(p.CurvePreferences) != 2 || p.CurvePreferences[0] != tls.X25519MLKEM768 {
		t.Fatal("primary config was mutated")
	}
	for _, c := range fb.CurvePreferences {
		if c == tls.X25519MLKEM768 {
			t.Fatal("fallback still offers ML-KEM")
		}
	}
}

// countRT counts primary round trips per host.
type countRT struct {
	rt http.RoundTripper
	mu sync.Mutex
	n  map[string]int
}

func (c *countRT) RoundTrip(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	c.n[r.URL.Host]++
	c.mu.Unlock()
	return c.rt.RoundTrip(r)
}

func (c *countRT) count(h string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[h]
}

// twoHosts returns a fallback transport with a healthy direct host A and a
// stalling host B (both trusted), and a counter on the primary transport.
func twoHosts(t *testing.T) (f *tlsFallback, rc *countRT, a string, b string, stallB *stallProxy) {
	t.Helper()
	f, stallB, b = tlsEnv(t, echo)
	srvA := httptest.NewTLSServer(http.HandlerFunc(echo))
	t.Cleanup(srvA.Close)
	rc = &countRT{rt: f.primary, n: map[string]int{}}
	f.primary = rc
	return f, rc, srvA.URL, b, stallB
}

func TestTLSFallbackStalledHostDoesNotAffectOthers(t *testing.T) {
	f, rc, a, b, stallB := twoHosts(t)
	if _, err := do(t, f, get(t, b)); err != nil {
		t.Fatal(err)
	}
	if stallB.stalled.Load() != 1 {
		t.Fatalf("stalled = %d", stallB.stalled.Load())
	}
	for range 2 {
		if got, err := do(t, f, get(t, a)); err != nil || got != "ok:" {
			t.Fatalf("host A: %q, %v", got, err)
		}
	}
	if n := rc.count(strings.TrimPrefix(a, "https://")); n != 2 {
		t.Fatalf("host A primary round trips = %d, want 2 (A must keep the primary)", n)
	}
	if f.sticky.len() != 1 {
		t.Fatalf("sticky hosts = %d, want 1", f.sticky.len())
	}
}

func TestTLSFallbackStaysStickyPerHost(t *testing.T) {
	f, rc, _, b, stallB := twoHosts(t)
	for range 3 {
		if _, err := do(t, f, get(t, b)); err != nil {
			t.Fatal(err)
		}
	}
	if stallB.stalled.Load() != 1 || rc.count(strings.TrimPrefix(b, "https://")) != 1 {
		t.Fatalf("stalled=%d primary=%d, want 1 and 1", stallB.stalled.Load(), rc.count(strings.TrimPrefix(b, "https://")))
	}
}

func TestStickyHostsAreBoundedAndConcurrencySafe(t *testing.T) {
	var s hostSet
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k := fmt.Sprintf("h%d:443", i)
			s.add(k)
			s.has(k)
		}()
	}
	wg.Wait()
	if n := s.len(); n != maxStickyHosts {
		t.Fatalf("len = %d, want %d", n, maxStickyHosts)
	}
}

func TestTLSFallbackConcurrentDials(t *testing.T) {
	f, _, a, b, _ := twoHosts(t)
	var wg sync.WaitGroup
	for i := range 8 {
		u := a
		if i%2 == 0 {
			u = b
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := do(t, f, get(t, u)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

// timeoutErr mimics net/http's unexported handshake-timeout error.
type timeoutErr struct{ msg string }

func (e timeoutErr) Error() string { return e.msg }
func (e timeoutErr) Timeout() bool { return true }

func TestIsTLSHandshakeTimeoutMatchesOnlyTheRealError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"real error wrapped in url.Error", &url.Error{Op: "Get", URL: "https://h/api", Err: timeoutErr{"net/http: TLS handshake timeout"}}, true},
		{"phrase only in the URL", &url.Error{Op: "Get", URL: "https://h/api?q=TLS handshake timeout", Err: os.ErrDeadlineExceeded}, false},
		{"other timeout", timeoutErr{"net/http: timeout awaiting response headers"}, false},
		{"joined with the real error", errors.Join(errors.New("x"), timeoutErr{"net/http: TLS handshake timeout"}), true},
		{"context deadline", fmt.Errorf("wrap: %w", context.DeadlineExceeded), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsTLSHandshakeTimeout(tt.err); got != tt.want {
				t.Fatalf("IsTLSHandshakeTimeout(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestStickyHostsKeepRoomForTheGitLabHost(t *testing.T) {
	s := hostSet{reserved: "gitlab.example.com:443"}
	for i := range maxStickyHosts {
		s.add(fmt.Sprintf("h%d:443", i))
	}
	s.add("other.example.com:443")
	s.add("gitlab.example.com:443")
	if !s.has("gitlab.example.com:443") || s.has("other.example.com:443") {
		t.Fatalf("full set: reserved host must still be remembered, others not (len %d)", s.len())
	}
}

func TestHostKeyNormalises(t *testing.T) {
	for _, raw := range []string{"https://GitLab.Example.com/x", "https://gitlab.example.com.:443/", "https://gitlab.example.com"} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := hostKey(u); got != "gitlab.example.com:443" {
			t.Errorf("hostKey(%s) = %q", raw, got)
		}
	}
	u, _ := url.Parse("http://[::1]:8080/")
	if got := hostKey(u); got != "[::1]:8080" {
		t.Errorf("IPv6 key = %q", got)
	}
}
