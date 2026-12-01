package gitlab

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func times(n int, s string) string { return strings.TrimSuffix(strings.Repeat(s+",", n), ",") }

// The worst bodies found that still pass the limits: nested lists of the
// largest structs, whose members are pointers. The bounds are about twice what
// they allocate without -race. A mix of the two graph bodies allocated 224 MiB
// in review.
func TestWorstBodiesAtTheLimitsStayBounded(t *testing.T) {
	project := `{"owner":{},"owner":null,"owner":{},"owner":null,"owner":{}}`
	group := `{"projects":[` + times(985, project) + `]}`
	job := `{"detailedStatus":{"action":{}},"downstreamPipeline":{"project":{}}}`
	stage := `{"groups":{"nodes":[{"jobs":{"nodes":[` + times(4900, job) + `]}}]}}`
	for _, tc := range []struct {
		name, body string
		lim        jsonLimits
		bound      uint64
		call       func(Client) error
	}{
		{"groups with projects", "[" + times(20, group) + "]", restLimits, 160 << 20, func(c Client) error {
			_, err := c.ListGroups(context.Background(), "", "")
			return err
		}},
		{"stages with jobs", `{"data":{"project":{"pipeline":{"stages":{"nodes":[` + times(12, stage) + `]}}}}}`, graphqlLimits, 512 << 20, func(c Client) error {
			_, err := c.GetPipelineGraph(context.Background(), "g/p", 1)
			return err
		}},
		{"stages with empty jobs", `{"data":{"project":{"pipeline":{"stages":{"nodes":[` + times(19, strings.ReplaceAll(stage, job, "{}")) + `]}}}}}`, graphqlLimits, 512 << 20, func(c Client) error {
			_, err := c.GetPipelineGraph(context.Background(), "g/p", 1)
			return err
		}},
	} {
		ref, ok := refCounts([]byte(tc.body))
		if !ok || (ref.elems*10 < tc.lim.elems*9 && ref.members*10 < tc.lim.members*9) {
			t.Fatalf("%s: %+v is not near %+v", tc.name, ref, tc.lim)
		}
		c := fastClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tc.body) })
		var err error
		alloc := measureAlloc(func() { err = tc.call(c) })
		t.Logf("%s: %+v, %d KiB body, %d MiB allocated", tc.name, ref, len(tc.body)>>10, alloc>>20)
		if err != nil || alloc > tc.bound {
			t.Errorf("%s: err = %v, %d MiB (bound %d)", tc.name, err, alloc>>20, tc.bound>>20)
		}
	}
}
