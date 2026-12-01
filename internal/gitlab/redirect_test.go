package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// gql runs a GraphQL POST the way a public method would: error bounded.
func gql(c Client) error {
	return wrap1(raw(c).graphql(context.Background(), "query{x}", nil, &struct{}{}))
}

// redirectServers returns a server that answers every path but /landed with
// the given status and Location, and a foreign server counting hits.
func redirectServers(t *testing.T, status int, location func(foreign string) string) (home *httptest.Server, hits *atomic.Int64) {
	t.Helper()
	hits = &atomic.Int64{}
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(foreign.Close)
	home = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/landed" {
			hits.Add(1000) // the same-origin target was reached
			_, _ = w.Write([]byte(`{"data":{}}`))
			return
		}
		w.Header().Set("Location", location(foreign.URL))
		w.WriteHeader(status)
	}))
	t.Cleanup(home.Close)
	return home, hits
}

func newTestClient(t *testing.T, srv *httptest.Server) Client {
	t.Helper()
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCrossOriginRedirectsAreRefused(t *testing.T) {
	targets := map[string]func(string) string{
		"other host":    func(f string) string { return f + "/x" },
		"localhost":     func(f string) string { return strings.Replace(f, "127.0.0.1", "localhost", 1) + "/x" },
		"other port":    func(f string) string { return f },
		"relative-host": func(f string) string { return "//" + strings.TrimPrefix(f, "http://") + "/x" },
	}
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		for name, loc := range targets {
			t.Run(fmt.Sprintf("%d/%s", status, name), func(t *testing.T) { assertRedirectRefused(t, status, loc) })
		}
	}
}

// assertRedirectRefused checks a GET (client-go) and a POST (graphql) against
// a server that redirects to another origin: both fail without the URL, and
// the target is never hit.
func assertRedirectRefused(t *testing.T, status int, loc func(string) string) {
	t.Helper()
	home, hits := redirectServers(t, status, loc)
	c := newTestClient(t, home)
	_, getErr := c.CurrentUser(context.Background())
	if !IsRedirectRefused(getErr) || !errors.Is(getErr, errCrossOrigin) {
		t.Fatalf("GET: err = %v, want errCrossOrigin", getErr)
	}
	if postErr := gql(c); !IsRedirectRefused(postErr) {
		t.Fatalf("POST: err = %v, want a refused redirect", postErr)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("foreign server hit %d times", n)
	}
}

func TestRefusedRedirectNeverShowsTheLocation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://s3.example/x?sig=SECRETSIG")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c := newTestClient(t, srv)
	_, err := c.CurrentUser(context.Background())
	_, scopesErr := c.TokenScopes(context.Background())
	for name, e := range map[string]error{"rest": err, "scopes": scopesErr, "gql": gql(c)} {
		if e == nil || strings.Contains(e.Error(), "SECRETSIG") || strings.Contains(e.Error(), "s3.example") {
			t.Fatalf("%s: err = %v", name, e)
		}
		var ut interface{ UserText() string }
		if !errors.As(e, &ut) || !strings.Contains(ut.UserText(), "check the context host") {
			t.Fatalf("%s: no UserText in %v", name, e)
		}
	}
}

func TestHTTPSToHTTPRedirectIsRefused(t *testing.T) {
	var plainHits atomic.Int64
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { plainHits.Add(1) }))
	t.Cleanup(plain.Close)
	home := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", plain.URL+"/x")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(home.Close)
	c := newTestClient(t, home)
	if _, err := c.CurrentUser(context.Background()); !errors.Is(err, errCrossOrigin) || plainHits.Load() != 0 {
		t.Fatalf("err = %v, hits %d", err, plainHits.Load())
	}
	// Same host, scheme downgrade only: the policy itself.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://h/x", http.NoBody)
	via, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://h/x", http.NoBody)
	if err := sameOriginRedirect(req, []*http.Request{via}); !errors.Is(err, errCrossOrigin) {
		t.Fatalf("downgrade err = %v", err)
	}
}

func TestDefaultPortIsTheSameOrigin(t *testing.T) {
	cases := []struct {
		a, b string
		same bool
	}{
		{"https://gitlab.example", "https://gitlab.example:443", true},
		{"https://gitlab.example:443", "https://GitLab.example", true},
		{"http://gitlab.example:80", "http://gitlab.example", true},
		{"https://gitlab.example:8443", "https://gitlab.example", false},
		{"https://gitlab.example", "http://gitlab.example:443", false},
	}
	for _, c := range cases {
		ua, _ := url.Parse(c.a)
		ub, _ := url.Parse(c.b)
		if got := originKey(ua) == originKey(ub); got != c.same {
			t.Errorf("%s vs %s: same = %v", c.a, c.b, got)
		}
	}
}

func TestSameOriginReadRedirectIsFollowed(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		home, hits := redirectServers(t, status, func(string) string { return "/landed" })
		c := newTestClient(t, home)
		if _, err := c.CurrentUser(context.Background()); err != nil {
			t.Fatalf("GET %d within the origin: %v", status, err)
		}
		if hits.Load() != 1000 {
			t.Fatalf("%d: hits %d", status, hits.Load())
		}
	}
}

func TestWriteRedirectsAreRefused(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			home, hits := redirectServers(t, status, func(string) string { return "/landed" })
			c := newTestClient(t, home)
			if err := gql(c); !errors.Is(err, errRedirectWrite) {
				t.Fatalf("graphql POST: %v", err)
			}
			if err := c.ApproveMergeRequest(context.Background(), "g/p", 1); !errors.Is(err, errRedirectWrite) {
				t.Fatalf("REST POST: %v", err)
			}
			if err := c.SetScheduleActive(context.Background(), "g/p", 1, true); !IsRedirectRefused(err) {
				t.Fatalf("REST PUT: %v", err)
			}
			if hits.Load() != 0 {
				t.Fatalf("the redirect target was reached (%d)", hits.Load())
			}
		})
	}
}

func TestRedirectLoopIsBounded(t *testing.T) {
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c := newTestClient(t, srv)
	if _, err := c.CurrentUser(context.Background()); err == nil || n.Load() > maxRedirects+1 {
		t.Fatalf("err = %v after %d requests", err, n.Load())
	}
}

func TestJobTraceFollowsObjectStorageRedirect(t *testing.T) {
	var auth atomic.Value
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("log line\n"))
	}))
	t.Cleanup(storage.Close)
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, storage.URL+"/trace?sig=abc", http.StatusFound)
	}))
	t.Cleanup(home.Close)
	c := newTestClient(t, home)
	data, next, err := c.JobTrace(context.Background(), "g/p", 1, 0)
	if err != nil || string(data) != "log line\n" || next != 9 {
		t.Fatalf("JobTrace = %q, %d, %v", data, next, err)
	}
	if got, _ := auth.Load().(string); got != "" {
		t.Fatalf("storage received Authorization %q", got)
	}
}

func TestJobTraceStillRefusesHTTPDowngrade(t *testing.T) {
	var plainHits atomic.Int64
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { plainHits.Add(1) }))
	t.Cleanup(plain.Close)
	home := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/trace?sig=SECRETSIG", http.StatusFound)
	}))
	t.Cleanup(home.Close)
	c := newTestClient(t, home)
	_, _, err := c.JobTrace(context.Background(), "g/p", 1, 0)
	if err == nil || plainHits.Load() != 0 || strings.Contains(err.Error(), "SECRETSIG") {
		t.Fatalf("err = %v, hits %d", err, plainHits.Load())
	}
}
