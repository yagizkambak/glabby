//go:build linux

package e2e

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// leakProbe is the token every run uses. It is clearly fake and unique, so a
// leak anywhere (a request, a file, the screen) is found by searching for it.
const leakProbe = "glpat" + "-E2EFAKE-7f3a9c1d5b2e4068"

// leakProbePart is a piece of the token that stays recognisable when the rest
// is cut off or encoded.
const leakProbePart = "E2EFAKE-7f3a9c1d"

// request is what a fake server saw.
type request struct {
	Method, Path, Query, Host, Route, Body string
	TLS                                    bool
	At                                     time.Time
	HasAuth                                bool // an Authorization or similar header
	TokenSeen                              bool // the token value anywhere in the request
}

// responder answers one request. It returns false to leave it to the friendly
// default of the route.
type responder func(route string, w http.ResponseWriter, r *http.Request, body []byte) bool

// fake is a local fake GitLab (or a redirect target).
type fake struct {
	t   *testing.T
	srv *httptest.Server
	mu  sync.Mutex
	log []request
	// script, when set, is asked first; set it before the first request.
	script responder
	// plainHTTP counts requests that came in plain http on the TLS port: they
	// die before any handler sees them.
	plainHTTP atomic.Int32
}

// Write receives the server's error log.
func (f *fake) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("HTTP request to an HTTPS server")) {
		f.plainHTTP.Add(1)
	}
	return len(p), nil
}

// newFake starts a fake server on 127.0.0.1. useTLS serves the test CA's
// certificate; false serves plain http.
func newFake(t *testing.T, useTLS bool, script responder) *fake {
	t.Helper()
	f := &fake{t: t, script: script}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.srv.Config.ErrorLog = log.New(f, "", 0)
	if useTLS {
		cert, err := theCA.leaf()
		if err != nil {
			t.Fatal(err)
		}
		f.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		f.srv.StartTLS()
	} else {
		f.srv.Start()
	}
	t.Cleanup(f.srv.CloseClientConnections)
	t.Cleanup(f.srv.Close)
	return f
}

// addr is host:port as the binary connects to it.
func (f *fake) addr() string {
	return strings.TrimPrefix(strings.TrimPrefix(f.srv.URL, "https://"), "http://")
}

// url is the base URL with scheme.
func (f *fake) url() string { return f.srv.URL }

// altURL is the same server under the other host name (localhost).
func (f *fake) altURL() string { return strings.Replace(f.srv.URL, "127.0.0.1", "localhost", 1) }

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	route := routeOf(r, body)
	f.record(route, r, body)
	// GitLab refuses a call without the token, so that a run proves it is sent.
	if !strings.HasPrefix(r.URL.Path, "/storage/") && r.Header.Get("Authorization") != "Bearer "+leakProbe {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.script != nil && f.script(route, w, r, body) {
		return
	}
	friendly(route, w, r, body)
}

func (f *fake) record(route string, r *http.Request, body []byte) {
	hasAuth := false
	for _, h := range []string{"Authorization", "Private-Token", "Job-Token", "Cookie", "Deploy-Token"} {
		hasAuth = hasAuth || r.Header.Get(h) != ""
	}
	var all bytes.Buffer
	_ = r.Header.Write(&all)
	all.WriteString(r.URL.String())
	all.Write(body)
	rec := request{
		Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Host: r.Host, Route: route,
		Body: string(body), TLS: r.TLS != nil, At: time.Now(), HasAuth: hasAuth,
		TokenSeen: bytes.Contains(all.Bytes(), []byte(leakProbePart)),
	}
	f.mu.Lock()
	f.log = append(f.log, rec)
	f.mu.Unlock()
}

// requests returns a copy of the log.
func (f *fake) requests() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]request(nil), f.log...)
}

// count is the number of recorded requests of one route ("" counts all).
func (f *fake) count(route string) int {
	n := 0
	for _, r := range f.requests() {
		if route == "" || r.Route == route {
			n++
		}
	}
	return n
}

// waitIdle waits until the server saw no new request for quiet, at most limit.
func (f *fake) waitIdle(quiet, limit time.Duration) {
	deadline := time.Now().Add(limit)
	last, since := f.count(""), time.Now()
	for time.Now().Before(deadline) {
		time.Sleep(pollEvery)
		if n := f.count(""); n != last {
			last, since = n, time.Now()
		} else if time.Since(since) >= quiet {
			return
		}
	}
}

// routeOf names what a request is for, so scripts and checks do not parse paths.
func routeOf(r *http.Request, body []byte) string {
	p := r.URL.Path
	if p == "/api/graphql" {
		return graphqlRoute(body)
	}
	for _, c := range restRoutes {
		if c.method == r.Method && c.re.MatchString(p) {
			return c.name
		}
	}
	return "other:" + r.Method + " " + p
}

// graphqlRoute names a GraphQL operation by what it selects.
func graphqlRoute(body []byte) string {
	var q struct {
		Query string `json:"query"`
	}
	_ = json.Unmarshal(body, &q)
	for _, c := range gqlRoutes {
		if strings.Contains(q.Query, c.needle) {
			return c.name
		}
	}
	return "gql:unknown"
}
