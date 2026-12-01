package gitlab

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixtureLimits is the class of a recorded answer: GraphQL answers carry
// "data" or "errors" at the top.
func fixtureLimits(data []byte) (string, jsonLimits) {
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) == nil {
		if _, ok := top["data"]; ok {
			return "graphql", graphqlLimits
		}
	}
	return "rest", restLimits
}

// Every recorded answer passes its class with a wide margin.
func TestFixturesPassTheLimitsWithMargin(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		class, lim := fixtureLimits(data)
		ref, ok := refCounts(data)
		if !ok {
			t.Fatalf("%s: reference cannot read it", f)
		}
		t.Logf("%-40s %-8s depth %2d/%d  array %4d/%d  elems %5d/%d  members %6d/%d", filepath.Base(f), class,
			ref.depth, lim.depth, ref.array, lim.array, ref.elems, lim.elems, ref.members, lim.members)
		if ref.depth*2 > lim.depth || ref.array*2 > lim.array || ref.elems*4 > lim.elems || ref.members*4 > lim.members {
			t.Errorf("%s: %+v is too close to %+v", f, ref, lim)
		}
		if _, err := readGuard(data, lim, ident); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// A pipeline of 600 jobs with 20 needs each, 100 merge requests with labels
// and a type of 1000 fields are legitimate in shape (synthetic) and must pass.
func TestLargeLegitimateAnswersPass(t *testing.T) {
	graph := string(largeGraphBody(600))
	mrs := `{"data":{"project":{"mergeRequests":{"nodes":[` + strings.TrimSuffix(strings.Repeat(`{"iid":"1","title":"t","labels":{"nodes":[{"title":"a"},{"title":"b"},{"title":"c"}]}},`, 100), ",") + `]}}}}`
	fields := `{"data":{"__type":{"fields":[` + strings.TrimSuffix(strings.Repeat(`{"name":"f"},`, 1000), ",") + `]}}}`
	rest := `[` + strings.TrimSuffix(strings.Repeat(`{"id":1,"name":"p","namespace":{"id":1,"name":"n"},"topics":["a","b"],"permissions":{"project_access":{"access_level":30},"group_access":null},"_links":{"self":"x","issues":"x"}},`, 100), ",") + `]`
	for name, tc := range map[string]struct {
		body string
		lim  jsonLimits
	}{"600 jobs, 20 needs": {graph, graphqlLimits}, "100 MRs with labels": {mrs, graphqlLimits}, "1000 fields": {fields, graphqlLimits}, "100 projects": {rest, restLimits}} {
		t.Run(name, func(t *testing.T) {
			ref, _ := refCounts([]byte(tc.body))
			t.Logf("%+v of %+v", ref, tc.lim)
			out, err := readGuard([]byte(tc.body), tc.lim, ident)
			if err != nil || !bytes.Equal(out, []byte(tc.body)) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

// benchBody is about 1 MiB of list-shaped JSON with short strings and numbers.
func benchBody() []byte {
	item := `{"id":123456,"name":"a project name","path_with_namespace":"group/sub/project","topics":["a","b","c"],"description":"some \"quoted\", text [with] {brackets}","star_count":12,"permissions":{"project_access":{"access_level":30},"group_access":null}},`
	return []byte("[" + strings.Repeat(item, (1<<20)/len(item)) + "{}]")
}

func BenchmarkJSONGuard1MiB(b *testing.B) {
	body := benchBody()
	for name, wrap := range map[string]func(io.ReadCloser) io.Reader{
		"plain":   func(rc io.ReadCloser) io.Reader { return rc },
		"guarded": func(rc io.ReadCloser) io.Reader { return newJSONGuard(rc, graphqlLimits) }, // the 4000 items fit this class
	} {
		b.Run(name, func(b *testing.B) {
			buf := make([]byte, 32<<10)
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				r := wrap(io.NopCloser(struct{ io.Reader }{bytes.NewReader(body)}))
				if _, err := io.CopyBuffer(struct{ io.Writer }{io.Discard}, r, buf); err != nil {
					b.Fatal(err) // a limit would stop the run early and flatter the number
				}
			}
		})
	}
}

// largeGraphBody is a pipeline of n jobs with 20 needs each.
func largeGraphBody(jobs int) []byte {
	list := strings.TrimSuffix(strings.Repeat(`{"id":"gid://gitlab/Ci::Build/1","name":"job","status":"SUCCESS","duration":3,"allowFailure":false,"kind":"BUILD","retryable":true,"cancelable":false,"playable":false,"startedAt":null,"queuedDuration":0.1,"coverage":null,"failureMessage":null,"runner":{"description":"r"},"artifacts":{"nodes":[{"name":"a"}]},"needs":{"nodes":[`+strings.TrimSuffix(strings.Repeat(`{"name":"n"},`, 20), ",")+`]},"detailedStatus":{"action":{"confirmationMessage":null}},"downstreamPipeline":null},`, jobs), ",")
	return []byte(`{"data":{"project":{"pipeline":{"stages":{"nodes":[{"name":"s","groups":{"nodes":[{"jobs":{"nodes":[` + list + `]}}]}}]}}}}}`)
}

// nestedElems is a document of exactly total array elements, none in an array
// longer than lim.array.
func nestedElems(lim jsonLimits, total int) string {
	outer := (total + lim.array) / (lim.array + 1)
	left := total - outer
	var b strings.Builder
	b.WriteString("[")
	for i := range outer {
		if i > 0 {
			b.WriteByte(',')
		}
		n := min(lim.array, left)
		left -= n
		b.WriteString("[" + strings.TrimSuffix(strings.Repeat("0,", n), ",") + "]")
	}
	b.WriteString("]")
	return b.String()
}

// The numbers of each class are the contract: a body exactly at a limit
// passes, one more item does not.
func TestClassLimitsAreExact(t *testing.T) {
	// The numbers are chosen from evidence (real answers with room);
	// changing one is a decision, so it is pinned here.
	if restLimits != (jsonLimits{depth: 64, array: 1000, elems: 20_000, members: 100_000}) ||
		graphqlLimits != (jsonLimits{depth: 64, array: 5000, elems: 100_000, members: 250_000}) {
		t.Fatalf("limits changed: rest %+v, graphql %+v", restLimits, graphqlLimits)
	}
	for name, lim := range map[string]jsonLimits{"rest": restLimits, "graphql": graphqlLimits} {
		for what, doc := range map[string]func(over int) string{
			"array": func(over int) string {
				return "[" + strings.TrimSuffix(strings.Repeat("0,", lim.array+over), ",") + "]"
			},
			"elems": func(over int) string { return nestedElems(lim, lim.elems+over) },
			"members": func(over int) string {
				return "{" + strings.TrimSuffix(strings.Repeat(`"a":0,`, lim.members+over), ",") + "}"
			},
			"depth": func(over int) string { return strings.Repeat("[", lim.depth+over) },
		} {
			if _, err := readGuard([]byte(doc(0)), lim, ident); err != nil {
				t.Errorf("%s %s: at the limit: %v", name, what, err)
			}
			if _, err := readGuard([]byte(doc(1)), lim, ident); !isLimitErr(err) {
				t.Errorf("%s %s: one over the limit: %v", name, what, err)
			}
		}
	}
}
