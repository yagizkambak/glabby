//go:build linux

package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// peakRSSLimitKiB is the bound on the resident size of the app under every
// hostile answer: 128 MiB. A quiet start measures about 21 MiB and the worst hostile answer 67 MiB; the transport
// caps a body at 16 MiB, and decoding a capped body costs a small multiple.
const peakRSSLimitKiB = 128 << 10

var hostileAnswers = []struct {
	name  string
	serve func(http.ResponseWriter, *http.Request)
	slow  bool // runs a long stream; skipped with -short
}{
	{"huge error body", streamHuge, true},
	{"endless json", streamEndless, true},
	{"gzip bomb", streamGzipBomb, true},
	{"slow body", streamSlow, false},
	{"endless header", streamHeaderForever, true},
	{"truncated body", streamTruncated, false},
	{"429 negative", retryAfter("-5"), false},
	{"429 huge", retryAfter("99999999999999999999"), false},
	{"429 far date", retryAfter("Wed, 01 Jan 3000 00:00:00 GMT"), false},
	{"429 not a number", retryAfter("banana"), false},
	{"429 escape", retryAfter(payload), false},
	{"invalid json", body(200, "application/json", `{"data": }}}`), false},
	{"wrong types", body(200, "application/json", `{"data":{"project":{"pipelines":{"nodes":"x"}}}}`), false},
	{"wrong item types", body(200, "application/json", `{"data":{"project":{"pipelines":{"nodes":[1,"a",[],null,{"id":7,"iid":[]}]}}}}`), false},
	{"null data", body(200, "application/json", `{"data":null}`), false},
	{"null project", body(200, "application/json", `{"data":{"project":null}}`), false},
	{"null everywhere", body(200, "application/json", `{"data":{"project":{"pipelines":{"nodes":[{"id":null,"iid":null,"status":null,"ref":null,"user":null,"stages":null,"commit":null}],"pageInfo":null}}}}`), false},
	{"bare null", body(200, "application/json", `null`), false},
	{"deep nesting", body(200, "application/json", `{"data":`+strings.Repeat("[", 1<<20)), false},
	{"deep nesting closed", body(200, "application/json", strings.Repeat(`{"a":`, 200000)+`1`+strings.Repeat("}", 200000)), false},
	{"many small items", body(200, "application/json", `{"data":{"project":{"pipelines":{"nodes":[`+strings.Repeat("{},", 1_500_000)+`{}]}}}}`), false},
	{"html as json", body(200, "text/html", string(fixture("pipelines.json"))), false},
	{"xml content type", body(200, "application/xml", string(fixture("pipelines.json"))), false},
	{"empty body", body(200, "application/json", ``), false},
	{"204", body(204, "", ``), false},
}

// answerOn serves a hostile answer for one route and friendly ones otherwise.
func answerOn(route string, serve func(http.ResponseWriter, *http.Request)) responder {
	return func(rt string, w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if rt != route {
			return false
		}
		serve(w, r)
		return true
	}
}

// TestHostileAnswersKeepTheUIAlive makes the start-up check and the pipeline
// list answer with every hostile shape. The app must still answer a key within
// 2 s, stay under peakRSSLimitKiB, print nothing forbidden, not hammer the
// server and not leak the token.
func TestHostileAnswersKeepTheUIAlive(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"gql:pipelines", "scopes"} {
		for _, a := range hostileAnswers {
			t.Run(route+"/"+a.name, func(t *testing.T) {
				if a.slow && testing.Short() {
					t.Skip("long stream")
				}
				if route == "scopes" && a.name == "slow body" {
					t.Skip("has its own tests: TestSlowStartupCheck*")
				}
				t.Parallel()
				checkHostileAnswer(t, route, a.serve)
			})
		}
	}
}

func checkHostileAnswer(t *testing.T, route string, serve func(http.ResponseWriter, *http.Request)) {
	t.Helper()
	gl := newFake(t, true, answerOn(route, serve))
	w := newWorld(t, gl)
	s := w.start()
	// the UI of a slow or hostile start-up check comes after the check
	s.mustSee("glabby", startupWithin)
	waitCount(t, gl, route)
	// the answer is read and the retries it asks for have started; a storm
	// would show in the count below
	s.waitQuiet(600*time.Millisecond, 3*time.Second)
	if !s.answersKeys(2 * time.Second) {
		t.Fatalf("no answer to a key within 2s; screen:\n%s", tail(s.text(), 800))
	}
	peak := s.peakRSSKiB()
	t.Logf("peak RSS %d KiB", peak)
	if peak > peakRSSLimitKiB {
		t.Fatalf("peak RSS %d KiB is over %d KiB", peak, peakRSSLimitKiB)
	}
	if gl.count(route) == 0 {
		t.Fatalf("the app never asked for %s; asked for %v", route, routesOf(gl))
	}
	if n := gl.count(route); n > 40 {
		t.Fatalf("%d requests in a few seconds: a retry storm", n)
	}
	cleanScreen(t, s, false)
	s.quit()
	w.mustNotLeak()
}

// TestHostileRESTLists answers the REST list calls of the project picker with
// a million empty objects, which would decode into gigabytes if nothing
// counted them first. Each call needs its own keys: the groups list comes with
// the picker, the others with a personal namespace, a group and a search.
func TestHostileRESTLists(t *testing.T) {
	t.Parallel()
	items := "[" + strings.Repeat("{},", 1_500_000) + "{}]"
	cases := []struct {
		route string
		keys  []string
		after []string // keys that leave a mode the first ones entered
	}{
		{"groups", []string{":proj"}, nil},
		{"userprojects", []string{":proj", "?alice", "\r"}, nil},
		{"groupprojects", []string{":proj", "?alice", "j", "\r"}, nil},
		{"projects", []string{":proj", "?alice", "/", "s", "h", "o", "p"}, []string{"\x1b"}},
	}
	for _, c := range cases {
		route := c.route
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			gl := newFake(t, true, answerOn(route, body(200, "application/json", items)))
			w := newWorld(t, gl)
			s := w.start()
			s.mustSee("glabby", 8*time.Second)
			s.drive(c.keys)
			waitCount(t, gl, route)
			time.Sleep(600 * time.Millisecond) // the hostile body is being read
			s.drive(c.after)
			if !s.answersKeys(2 * time.Second) {
				t.Fatalf("no answer to a key within 2s; screen:\n%s", tail(s.text(), 600))
			}
			if peak := s.peakRSSKiB(); peak > peakRSSLimitKiB {
				t.Fatalf("peak RSS %d KiB is over %d KiB", peak, peakRSSLimitKiB)
			}
			cleanScreen(t, s, false)
			s.quit()
		})
	}
}
