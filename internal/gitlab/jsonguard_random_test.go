package gitlab

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

// nastyStrings hold the bytes the scanner must not take for structure.
var nastyStrings = []string{
	"", "a", "[[[[", "]]]]", "{{{{", "}}}}", ",,,,", "::", `"`, `\`, `\\`, `\"`, `"\`, "é世", "\U0001F600",
	"a,b,c", `[1,2,{"x":[]}]`, "\\u005d", "\n\t",
}

// randValue builds a random value; the encoder escapes the strings, so any
// string is valid JSON, and keys are unique so the reference counts match.
func randValue(r *rand.Rand, depth int) any {
	kind := r.Intn(7)
	if depth <= 0 && kind >= 5 {
		kind = r.Intn(5)
	}
	switch kind {
	case 0:
		return nil
	case 1:
		return r.Intn(1000) - 500
	case 2:
		return r.Intn(2) == 0
	case 3, 4:
		return nastyStrings[r.Intn(len(nastyStrings))]
	case 5:
		a := make([]any, r.Intn(6))
		for i := range a {
			a[i] = randValue(r, depth-1)
		}
		return a
	}
	m := map[string]any{}
	for i := r.Intn(6); i > 0; i-- {
		m[nastyStrings[r.Intn(len(nastyStrings))]+"abcdefghijklmnopqrstuvwxyz"[r.Intn(26):][:1]] = randValue(r, depth-1)
	}
	return m
}

// chunker returns reads of random size, 1..max bytes.
type chunker struct {
	r   io.Reader
	rnd *rand.Rand
	max int
}

func (c chunker) Read(p []byte) (int, error) {
	n := 1 + c.rnd.Intn(c.max)
	if n < len(p) {
		p = p[:n]
	}
	return c.r.Read(p)
}

// Random documents (indented or compact) read in random pieces: the guard
// counts exactly what encoding/json's token stream counts, so the exact limits
// pass and each limit one lower fails.
func TestRandomDocumentsCountLikeEncodingJSON(t *testing.T) {
	rnd := rand.New(rand.NewSource(173)) //nolint:gosec // a seeded generator for reproducible documents
	for i := range 3000 {
		v := randValue(rnd, 1+rnd.Intn(7))
		var doc []byte
		if i%2 == 0 {
			doc, _ = json.Marshal(v)
		} else {
			doc, _ = json.MarshalIndent(v, " ", "\t")
		}
		checkExactLimits(t, doc, func(r io.Reader) io.Reader { return chunker{r, rnd, 1 + rnd.Intn(9)} })
	}
}

// checkExactLimits reads doc with the limits it exactly needs (passes, bytes
// unchanged) and with each limit one lower that it reaches (fails).
func checkExactLimits(t *testing.T, doc []byte, wrap func(io.Reader) io.Reader) {
	t.Helper()
	ref, ok := refCounts(doc)
	if !ok {
		t.Fatalf("reference rejects %s", doc)
	}
	out, err := readGuard(doc, ref, wrap)
	if err != nil || !bytes.Equal(out, doc) {
		t.Fatalf("exact limits %+v: err = %v\n%s", ref, err, doc)
	}
	for _, tc := range []struct {
		name    string
		reaches int
		lim     jsonLimits
	}{
		{"depth", ref.depth, jsonLimits{ref.depth - 1, ref.array, ref.elems, ref.members}},
		{"array", ref.array, jsonLimits{ref.depth, ref.array - 1, ref.elems, ref.members}},
		{"elems", ref.elems, jsonLimits{ref.depth, ref.array, ref.elems - 1, ref.members}},
		{"members", ref.members, jsonLimits{ref.depth, ref.array, ref.elems, ref.members - 1}},
	} {
		if tc.reaches == 0 {
			continue // a counter the document never touches cannot trip
		}
		if _, err := readGuard(doc, tc.lim, wrap); !isLimitErr(err) {
			t.Fatalf("%s limit one under %+v passed (err %v)\n%s", tc.name, ref, err, doc)
		}
	}
}

// slowGzipServer streams body in pieces, gzipped when the client asks for it.
func slowGzipServer(t *testing.T, bomb, deep string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := bomb
		if strings.Contains(r.URL.RawQuery, "deep") {
			body = deep
		}
		var out io.Writer = w
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			defer func() { _ = zw.Close() }()
			out = zw
		}
		fl, _ := w.(http.Flusher)
		for i := 0; i < len(body) && r.Context().Err() == nil; i += 4093 {
			_, _ = io.WriteString(out, body[i:min(i+4093, len(body))])
			if fl != nil && i%(1<<20) < 4093 {
				fl.Flush()
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A hostile body is refused on the JSON calls and passes on the raw one, with
// mixed modes at once, gzip, a slow chunked stream; run with -race.
func TestMixedModesConcurrentlyGzipChunked(t *testing.T) {
	srv := slowGzipServer(t, jsonBomb, strings.Repeat("[", 5000))
	c := newTestClient(t, srv)
	raw(c).transport.Limiter = rate.NewLimiter(rate.Inf, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	calls := []func(){
		func() { _, err := c.ListGroups(ctx, "", ""); wantLimitError(t, err) },
		func() { _, err := c.GetPipelineGraph(ctx, "g/p", 1); wantLimitError(t, err) },
		func() {
			if data, _, err := c.JobTrace(ctx, "g/p", 1, 0); err != nil || len(data) != len(jsonBomb) {
				t.Errorf("trace: %d bytes, %v", len(data), err)
			}
		},
	}
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Add(1)
		go func() { defer wg.Done(); calls[i%len(calls)]() }()
	}
	wg.Wait()
}

// bigGraphBody is a pipeline of jobs, each with needs needs, spread over
// stages of 100 jobs (a GraphQL connection holds at most 100 nodes a page).
func bigGraphBody(jobs, needs int) []byte {
	job := `{"id":"gid://gitlab/Ci::Build/1","name":"job","status":"SUCCESS","duration":3,"allowFailure":false,"kind":"BUILD","retryable":true,"cancelable":false,"playable":false,"startedAt":null,"queuedDuration":0.1,"coverage":null,"failureMessage":null,"runner":{"description":"r"},"artifacts":{"nodes":[{"name":"a"}]},"needs":{"nodes":[` +
		strings.TrimSuffix(strings.Repeat(`{"name":"n"},`, needs), ",") + `]},"detailedStatus":{"action":{"confirmationMessage":null}},"downstreamPipeline":null}`
	var stages []string
	for left := jobs; left > 0; left -= 100 {
		stages = append(stages, `{"name":"s","groups":{"pageInfo":{"hasNextPage":false},"nodes":[{"jobs":{"pageInfo":{"hasNextPage":false},"nodes":[`+
			strings.TrimSuffix(strings.Repeat(job+",", min(left, 100)), ",")+`]}}]}}`)
	}
	return []byte(`{"data":{"project":{"pipeline":{"stages":{"nodes":[` + strings.Join(stages, ",") + `]}}}}}`)
}

// The biggest pipeline GitLab.com allows (about 1000 jobs, 50 needs each)
// reads; where the class gives out is logged.
func TestBigPipelineGraphThroughTheClient(t *testing.T) {
	for _, tc := range []struct{ jobs, needs int }{{1000, 50}, {1800, 50}, {2000, 50}, {5000, 20}} {
		body := bigGraphBody(tc.jobs, tc.needs)
		ref, _ := refCounts(body)
		c := fastClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
		_, err := c.GetPipelineGraph(context.Background(), "g/p", 1)
		t.Logf("%d jobs x %d needs: %d MiB, %+v of %+v, limit hit: %v", tc.jobs, tc.needs, len(body)>>20, ref, graphqlLimits, isLimitErr(err))
		if tc.jobs <= 1000 && err != nil {
			t.Errorf("%d jobs x %d needs: %v", tc.jobs, tc.needs, err)
		}
	}
}
