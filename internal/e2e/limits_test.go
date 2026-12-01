//go:build linux

package e2e

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// limitCase is an unknown field of a valid answer: nothing in it matters to the
// app, so only a limit of the client can make the answer fail.
type limitCase struct {
	name  string
	extra string
	ok    bool // the answer is accepted
}

func zeros(n int) string { return strings.TrimSuffix(strings.Repeat("0,", n), ",") }

// arrays is n arrays of m zeros each.
func arrays(n, m int) string {
	return "[" + strings.TrimSuffix(strings.Repeat("["+zeros(m)+"],", n), ",") + "]"
}

// objects is n objects with 3000 members each.
func objects(n int) string {
	const m = 3000
	var o strings.Builder
	for i := range m {
		if i > 0 {
			o.WriteByte(',')
		}
		o.WriteString(`"k` + strconv.Itoa(i) + `":0`)
	}
	return "[" + strings.TrimSuffix(strings.Repeat("{"+o.String()+"},", n), ",") + "]"
}

// graphqlLimitCases are around the limits of GraphQL answers: depth 64, 5000
// elements in one array, 100000 in all, 250000 members of objects.
var graphqlLimitCases = []limitCase{
	{"depth 10", strings.Repeat("[", 10) + strings.Repeat("]", 10), true},
	{"depth 100", strings.Repeat("[", 100) + strings.Repeat("]", 100), false},
	{"one array of 2000", "[" + zeros(2000) + "]", true},
	{"one array of 6000", "[" + zeros(6000) + "]", false},
	{"10 arrays of 4000", arrays(10, 4000), true},
	{"30 arrays of 4000", arrays(30, 4000), false},
	{"20 objects of 3000 members", objects(20), true},
	{"100 objects of 3000 members", objects(100), false},
}

// restLimitCases are around the limits of REST answers: depth 64, 1000 in one
// array, 20000 in all, 100000 members.
var restLimitCases = []limitCase{
	{"depth 10", strings.Repeat("[", 10) + strings.Repeat("]", 10), true},
	{"depth 100", strings.Repeat("[", 100) + strings.Repeat("]", 100), false},
	{"one array of 500", "[" + zeros(500) + "]", true},
	{"one array of 3000", "[" + zeros(3000) + "]", false},
	{"10 arrays of 900", arrays(10, 900), true},
	{"30 arrays of 900", arrays(30, 900), false},
	{"10 objects of 3000 members", objects(10), true},
	{"50 objects of 3000 members", objects(50), false},
}

// withExtra puts "extensions" in front of a JSON object.
func withExtra(doc []byte, extra string) string {
	return `{"extensions":` + extra + "," + strings.TrimPrefix(string(doc), "{")
}

// TestResponseLimitsRejectWhatTheyCap answers the pipeline list (GraphQL) and
// the token check (REST) with a valid answer plus one deep, long or wide field.
// Below the limits the answer is used; above, it is refused, for each limit on
// its own.
func TestResponseLimitsRejectWhatTheyCap(t *testing.T) {
	t.Parallel()
	for _, c := range graphqlLimitCases {
		t.Run("graphql/"+c.name, func(t *testing.T) {
			t.Parallel()
			gl := newFake(t, true, answerOn("gql:pipelines", func(w http.ResponseWriter, _ *http.Request) {
				jsonOK(w, []byte(withExtra(fixture("pipelines.json"), c.extra)))
			}))
			w := newWorld(t, gl)
			s := w.start()
			s.mustSee("glabby", startupWithin)
			s.waitQuiet(500*time.Millisecond, 3*time.Second)
			waitCount(t, gl, "gql:pipelines")
			if got := s.waitText("#1428", 1500*time.Millisecond); got != c.ok {
				t.Fatalf("pipelines shown=%v, want %v", got, c.ok)
			}
			cleanScreen(t, s, false)
			s.quit()
		})
	}
	for _, c := range restLimitCases {
		t.Run("rest/"+c.name, func(t *testing.T) {
			t.Parallel()
			gl := newFake(t, true, answerOn("scopes", func(w http.ResponseWriter, _ *http.Request) {
				jsonOK(w, []byte(withExtra([]byte(`{"id":1,"name":"e2e","scopes":["api"],"active":true}`), c.extra)))
			}))
			w := newWorld(t, gl)
			s := w.start()
			s.mustSee("shop-api", startupWithin)
			// a refused check disables the actions and says so
			if got := s.waitText("could not read token scopes", 1500*time.Millisecond); got == c.ok {
				t.Fatalf("scopes refused=%v, want %v\n%s", got, !c.ok, tail(s.text(), 400))
			}
			cleanScreen(t, s, false)
			s.quit()
		})
	}
}

// TestRetryAfterIsHonouredAndBounded answers the token check with 429 and
// every kind of Retry-After. A good value is waited for, a negative or unknown
// one costs the default second, and an absurd one is not waited for at all.
func TestRetryAfterIsHonouredAndBounded(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, value string
		minGap      time.Duration // the second request comes at least this late; 0: there is none
	}{
		{"2 seconds", "2", 1900 * time.Millisecond},
		{"negative", "-5", 900 * time.Millisecond},
		{"not a number", "banana", 900 * time.Millisecond},
		{"does not fit a duration", "9223372036854775807", 0},
		{"far date", "Wed, 01 Jan 3000 00:00:00 GMT", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			gl := newFake(t, true, answerOn("scopes", retryAfter(c.value)))
			w := newWorld(t, gl)
			s := w.start()
			s.mustSee("shop-api", startupWithin)
			reqs := scopeRequests(gl)
			switch {
			case c.minGap == 0 && len(reqs) != 1:
				t.Fatalf("%d requests: an absurd Retry-After was waited for", len(reqs))
			case c.minGap > 0 && len(reqs) < 2:
				t.Fatalf("%d requests: the retry never came", len(reqs))
			case c.minGap > 0:
				if gap := reqs[1].At.Sub(reqs[0].At); gap < c.minGap {
					t.Fatalf("the retry came after %v, want at least %v", gap, c.minGap)
				}
			}
			cleanScreen(t, s, false)
			s.quit()
		})
	}
}

// scopeRequests are the requests of the token check, in order.
func scopeRequests(gl *fake) []request {
	var out []request
	for _, r := range gl.requests() {
		if r.Route == "scopes" {
			out = append(out, r)
		}
	}
	return out
}

// TestRedirectLoopStops redirects the token check to itself. The client follows
// a few hops and gives up with a message; it does not go on until the deadline.
func TestRedirectLoopStops(t *testing.T) {
	t.Parallel()
	gl := newFake(t, true, redirectTo("scopes", 302, "/api/v4/personal_access_tokens/self"))
	w := newWorld(t, gl)
	s := w.start()
	exited, err := s.waitExit(10 * time.Second)
	if !exited || err == nil {
		t.Fatalf("exited=%v err=%v: the start must fail on a loop\n%s", exited, err, tail(s.text(), 400))
	}
	if !strings.Contains(s.text(), "too often") {
		t.Fatalf("no loop message: %q", tail(s.text(), 400))
	}
	if n := gl.count("scopes"); n < 2 || n > 12 {
		t.Fatalf("%d requests in the loop", n)
	}
}
