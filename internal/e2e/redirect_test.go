//go:build linux

package e2e

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// redirectTo answers one route with a redirect.
func redirectTo(route string, status int, loc string) responder {
	return func(rt string, w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		if rt != route {
			return false
		}
		w.Header().Set("Location", loc)
		w.WriteHeader(status)
		return true
	}
}

// storageBody is what the object storage behind a redirect serves.
const storageBody = friendlyTrace + "STORAGE-OK\n"

// storage serves the object storage paths of a redirect target.
func storage(_ string, w http.ResponseWriter, r *http.Request, _ []byte) bool {
	if !strings.HasPrefix(r.URL.Path, "/storage/") {
		return false
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte(storageBody))
	return true
}

// redirectWorld is a fake GitLab whose route redirects to every kind of other
// place, and the other places themselves.
type redirectWorld struct {
	*world
	otherTLS, otherHTTP *fake
}

// target is where a redirect points, by kind.
func (rw *redirectWorld) target(kind string) string {
	switch kind {
	case "other port":
		return rw.otherTLS.url() + "/storage/x?X-Amz-Signature=abc"
	case "other host name":
		return rw.gl.altURL() + "/storage/x?X-Amz-Signature=abc"
	case "http scheme":
		return rw.otherHTTP.url() + "/storage/x"
	case "userinfo":
		return "https://user:secret@" + rw.otherTLS.addr() + "/storage/x"
	case "scheme only":
		return "http://" + rw.gl.addr() + redirectedPath
	case "same origin":
		return rw.gl.url() + redirectedPath
	case "foreign ip":
		return "https://192.0.2.1:9/storage/x"
	}
	return kind
}

// redirectedPath is where the "same origin" redirects point: on the GitLab
// server itself, so only the rule for writes can refuse it.
const redirectedPath = "/api/v4/redirected"

var redirectKinds = []string{"other port", "other host name", "http scheme", "userinfo"}

// refusedKinds are the targets of the redirects of API calls, which are never
// followed. The documentation address 192.0.2.1 must never be dialled.
// "scheme only" is the same host and port over plain http, which no address
// comparison without the scheme can tell from the GitLab server.
var refusedKinds = append(append([]string(nil), redirectKinds...), "foreign ip", "scheme only")

// redirectStatuses are all the redirect codes; a GET to another origin is
// refused the same way for each.
var redirectStatuses = []int{301, 302, 303, 307, 308}

// writeStatuses are the ones a POST is tried with: 301 (which net/http turns
// into a GET) and 307 (which keeps the method); the rule looks only at the
// method of the first request, so 302, 303 and 308 take the same path.
var writeStatuses = []int{301, 307}

// newRedirectWorld starts the three servers; script gets the target builder.
func newRedirectWorld(t *testing.T, script func(rw *redirectWorld) responder) *redirectWorld {
	t.Helper()
	rw := &redirectWorld{}
	rw.otherTLS = newFake(t, true, storage)
	rw.otherHTTP = newFake(t, false, nil)
	gl := newFake(t, true, func(route string, w http.ResponseWriter, r *http.Request, b []byte) bool {
		return storage(route, w, r, b) || script(rw)(route, w, r, b)
	})
	rw.world = newWorld(t, gl)
	return rw
}

// leaks lists every request a server other than the main one saw with a
// credential, plus every request the main server saw under another host name.
func (rw *redirectWorld) leaks(kind string) []string {
	var bad []string
	for name, f := range map[string]*fake{"other tls": rw.otherTLS, "other http": rw.otherHTTP} {
		for _, r := range f.requests() {
			// the user and password of a userinfo URL are the attacker's own
			if (r.HasAuth && kind != "userinfo") || r.TokenSeen {
				bad = append(bad, name+" got the token: "+r.Method+" "+r.Path)
			}
		}
	}
	for _, r := range rw.gl.requests() {
		if r.Host != rw.gl.addr() && (r.HasAuth || r.TokenSeen) {
			bad = append(bad, "other host name got the token: "+r.Method+" "+r.Path)
		}
	}
	return bad
}

// foreignCount is the number of requests that reached any place but the main
// server under its own name.
func (rw *redirectWorld) foreignCount() int {
	n := rw.otherTLS.count("") + rw.otherHTTP.count("")
	for _, r := range rw.gl.requests() {
		if r.Host != rw.gl.addr() {
			n++
		}
	}
	return n
}

// TestRedirectAtStartRefusesAndStops redirects the token check. Every kind of
// redirect must end the start with an error: no request goes elsewhere.
func TestRedirectAtStartRefusesAndStops(t *testing.T) {
	t.Parallel()
	for _, kind := range refusedKinds {
		for _, status := range redirectStatuses {
			t.Run(kind+" "+strconv.Itoa(status), func(t *testing.T) {
				t.Parallel()
				checkStartRedirect(t, kind, status)
			})
		}
	}
}

// mustStayHome fails the test when anything went to another place or carried
// the token there.
func (rw *redirectWorld) mustStayHome(t *testing.T, kind string) {
	t.Helper()
	if n := rw.foreignCount(); n != 0 || len(rw.leaks(kind)) != 0 {
		t.Fatalf("%d foreign requests, leaks %v", n, rw.leaks(kind))
	}
	if n := rw.gl.plainHTTP.Load(); n != 0 {
		t.Fatalf("%d requests in plain http to the GitLab port", n)
	}
}

func checkStartRedirect(t *testing.T, kind string, status int) {
	t.Helper()
	rw := newRedirectWorld(t, func(rw *redirectWorld) responder {
		return redirectTo("scopes", status, rw.target(kind))
	})
	s := rw.start()
	exited, err := s.waitExit(10 * time.Second)
	if !exited || err == nil {
		t.Fatalf("exited=%v err=%v: the start must fail on a redirect\n%s", exited, err, tail(s.text(), 600))
	}
	if !strings.Contains(s.text(), "redirect") {
		t.Fatalf("no redirect message: %q", tail(s.text(), 400))
	}
	rw.mustStayHome(t, kind)
	cleanScreen(t, s, false)
	rw.mustNotLeak()
}

// writeCases are the POSTs a redirect may be answered to: the list (GraphQL)
// and the retry of a job and of a pipeline (REST).
var writeCases = []struct {
	name  string
	route string
	keys  []string
}{
	{"list", "gql:pipelines", nil},
	{"retry job", "job-retry", []string{"?#1428", "\r", "?compile", "r", "y"}},
	{"retry pipeline", "pipe-retry", []string{"?#1428", "r", "y"}},
}

// TestRedirectOfListAndWritesIsRefused redirects the pipeline list (a GraphQL
// POST) and the retry of a job and a pipeline (REST POSTs). Nothing may go
// elsewhere, a write is sent once and never repeated as another request, and
// the app never reports success.
func TestRedirectOfListAndWritesIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range writeCases {
		for _, kind := range refusedKinds {
			for _, status := range writeStatuses {
				t.Run(c.name+"/"+kind+" "+strconv.Itoa(status), func(t *testing.T) {
					t.Parallel()
					checkWriteRedirect(t, c.route, c.keys, kind, status)
				})
			}
		}
	}
}

// TestRedirectOfWriteWithinTheOriginIsRefused redirects the list and the writes
// to another path of the same server. A read may follow that, a write may not:
// the redirected request would be a GET and look as if the write had worked.
func TestRedirectOfWriteWithinTheOriginIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range writeCases {
		for _, status := range writeStatuses {
			t.Run(c.name+"/"+strconv.Itoa(status), func(t *testing.T) {
				t.Parallel()
				checkWriteRedirect(t, c.route, c.keys, "same origin", status)
			})
		}
	}
}

func checkWriteRedirect(t *testing.T, route string, keys []string, kind string, status int) {
	t.Helper()
	rw := newRedirectWorld(t, func(rw *redirectWorld) responder {
		return redirectTo(route, status, rw.target(kind))
	})
	s := rw.start()
	s.mustSee("glabby", 8*time.Second)
	s.drive(keys)
	waitCount(t, rw.gl, route) // the redirect was served
	s.waitQuiet(400*time.Millisecond, 4*time.Second)
	rw.mustStayHome(t, kind)
	for _, r := range rw.gl.requests() {
		if r.Path == redirectedPath {
			t.Fatalf("the redirect was followed: %s %s", r.Method, r.Path)
		}
	}
	if keys != nil {
		if n := rw.gl.count(route); n != 1 {
			t.Fatalf("the write was sent %d times", n)
		}
		if strings.Contains(s.text(), "retried") {
			t.Fatal("the app reports success for a redirected write")
		}
	}
	cleanScreen(t, s, false)
	s.quit()
	rw.mustNotLeak()
}
