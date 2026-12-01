package gitlab

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

// maxStickyHosts bounds how many hosts remember a fallback. A hostile server
// could otherwise grow the set without limit through redirects. Past the bound
// a new host still gets the one-shot retry on each request, it just is not
// remembered.
const maxStickyHosts = 16

// hostSet is a bounded, concurrency-safe set of host:port keys. reserved (the
// GitLab host) is accepted past the bound, so redirect targets that fill the
// set first cannot keep the GitLab host from remembering its own fallback.
// Entries are never evicted.
type hostSet struct {
	mu       sync.Mutex
	m        map[string]struct{}
	reserved string
}

func (s *hostSet) has(k string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.m[k]
	return ok
}

func (s *hostSet) add(k string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[k]; ok || (len(s.m) >= maxStickyHosts && k != s.reserved) {
		return
	}
	if s.m == nil {
		s.m = make(map[string]struct{})
	}
	s.m[k] = struct{}{}
}

func (s *hostSet) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}

// hostKey is the host:port the transport dials for u, lower-cased and without
// a trailing dot, so spellings of one host share a key.
func hostKey(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return net.JoinHostPort(strings.TrimSuffix(ratelimit.ASCIILower(u.Hostname()), "."), port)
}

// tlsFallback retries a request once on a classical-curves-only transport when
// the primary one times out in the TLS handshake. Some networks drop the large
// ClientHello that the post-quantum X25519MLKEM768 key share produces; the
// fallback omits that share. Post-quantum stays on by default: the fallback
// only starts after a real handshake timeout, then sticks for that host (host:port)
// for the client's life. A redirect target that stalls must not downgrade the
// GitLab host, so the state is per host.
type tlsFallback struct {
	primary  http.RoundTripper
	fallback http.RoundTripper
	sticky   hostSet
}

// newTLSFallback wraps t. The fallback is a clone with the classical curves
// only; every other TLS setting is kept (the TLS config is cloned, not shared).
func newTLSFallback(t *http.Transport) *tlsFallback {
	fb := t.Clone()
	var cfg *tls.Config
	if t.TLSClientConfig != nil {
		cfg = t.TLSClientConfig.Clone()
	} else {
		cfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	cfg.CurvePreferences = []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384}
	fb.TLSClientConfig = cfg
	return &tlsFallback{primary: t, fallback: fb}
}

// RoundTrip implements http.RoundTripper.
func (f *tlsFallback) RoundTrip(req *http.Request) (*http.Response, error) {
	key := hostKey(req.URL)
	if f.sticky.has(key) {
		return f.fallback.RoundTrip(req)
	}
	resp, err := f.primary.RoundTrip(req)
	if err == nil || !IsTLSHandshakeTimeout(err) || req.Context().Err() != nil {
		return resp, err
	}
	retry, ok := replayable(req)
	if !ok {
		return resp, err
	}
	resp, ferr := f.fallback.RoundTrip(retry)
	if ferr != nil {
		return nil, ferr
	}
	f.sticky.add(key)
	return resp, nil
}

// replayable returns a copy of req with a fresh body, or false when the body
// cannot be replayed.
func replayable(req *http.Request) (*http.Request, bool) {
	r := req.Clone(req.Context())
	if req.Body == nil || req.Body == http.NoBody {
		return r, true
	}
	if req.GetBody == nil {
		return nil, false
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, false
	}
	r.Body = body
	return r, true
}

// tlsHandshakeTimeoutText is the message of net/http's unexported
// handshake-timeout error.
const tlsHandshakeTimeoutText = "net/http: TLS handshake timeout"

// IsTLSHandshakeTimeout reports whether err wraps net/http's "TLS handshake
// timeout". That error type is unexported, so it is matched by Timeout() and
// its exact message on one element of the chain; a wrapper whose text merely
// contains the phrase (a URL, say) does not count. Context deadline and
// cancellation errors do not count either.
func IsTLSHandshakeTimeout(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return hasHandshakeTimeout(err)
}

func hasHandshakeTimeout(err error) bool {
	for err != nil {
		if te, ok := err.(interface{ Timeout() bool }); ok && te.Timeout() && err.Error() == tlsHandshakeTimeoutText {
			return true
		}
		if multi, ok := err.(interface{ Unwrap() []error }); ok {
			for _, e := range multi.Unwrap() {
				if hasHandshakeTimeout(e) {
					return true
				}
			}
			return false
		}
		err = errors.Unwrap(err)
	}
	return false
}
