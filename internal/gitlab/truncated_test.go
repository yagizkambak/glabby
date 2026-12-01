package gitlab

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestGraphTruncated(t *testing.T) {
	raw := readFixture(t, "graph.json")
	if !strings.Contains(raw, `"hasNextPage":false`) {
		t.Fatal("fixture lacks pageInfo")
	}
	cases := map[string]struct {
		old, new string
		want     bool
	}{
		"none":   {"", "", false},
		"groups": {`"groups":{"pageInfo":{"hasNextPage":false}`, `"groups":{"pageInfo":{"hasNextPage":true}`, true},
		"jobs":   {`"jobs":{"pageInfo":{"hasNextPage":false}`, `"jobs":{"pageInfo":{"hasNextPage":true}`, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			body := raw
			if tc.old != "" {
				body = replaceFirst(t, raw, tc.old, tc.new, 3) // one per stage; the first stage is cut
			}
			c := serve(t, func() []byte { return []byte(body) }, nil)
			g, err := c.GetPipelineGraph(context.Background(), testProject, 212)
			if err != nil {
				t.Fatal(err)
			}
			if g.Truncated != tc.want {
				t.Fatalf("Truncated = %t, want %t", g.Truncated, tc.want)
			}
		})
	}
}

func TestListSchedulesTruncated(t *testing.T) {
	raw := readFixture(t, "schedules.json")
	for _, want := range []bool{false, true} {
		body := replaceFirst(t, raw, `"hasNextPage": false`, `"hasNextPage": `+strconv.FormatBool(want), 1)
		c := serve(t, func() []byte { return []byte(body) }, nil)
		got, err := c.ListSchedules(context.Background(), testProject)
		if err != nil || len(got) == 0 {
			t.Fatalf("schedules: %v %d", err, len(got))
		}
		for _, s := range got {
			if s.Truncated != want {
				t.Fatalf("want=%t: %+v", want, s)
			}
		}
	}
}

func listEnvs(t *testing.T, envBody string, nextPage string) []bool {
	t.Helper()
	prot := readFixture(t, "protected_environments.json")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/api/graphql" {
			_, _ = w.Write([]byte(envBody))
			return
		}
		if nextPage != "" {
			w.Header().Set("X-Next-Page", nextPage)
		}
		_, _ = w.Write([]byte(prot))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-x", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	envs, err := c.ListEnvironments(context.Background(), testProject)
	if err != nil || len(envs) == 0 {
		t.Fatalf("envs: %v %d", err, len(envs))
	}
	out := make([]bool, len(envs))
	for i, e := range envs {
		out[i] = e.Truncated
	}
	return out
}

func TestListEnvironmentsTruncated(t *testing.T) {
	raw := readFixture(t, "environments.json")
	more := replaceFirst(t, raw, `"hasNextPage": false`, `"hasNextPage": true`, 1)
	for name, tc := range map[string]struct {
		body, next string
		want       bool
	}{
		"complete":       {raw, "", false},
		"graphql page":   {more, "", true},
		"protected rest": {raw, "2", true},
	} {
		t.Run(name, func(t *testing.T) {
			for _, got := range listEnvs(t, tc.body, tc.next) {
				if got != tc.want {
					t.Fatalf("Truncated = %t, want %t", got, tc.want)
				}
			}
		})
	}
}

func TestListRunnersTruncated(t *testing.T) {
	var calls atomic.Int32
	stuck := `{"data":{"project":{"projectRunners":` + runnerPage(1, "PROJECT_TYPE", "same") +
		`,"groupRunners":{"pageInfo":{"hasNextPage":true,"endCursor":""},"nodes":[]}}}}`
	c := runnersFixtureServer(t, func(map[string]any) []byte { return []byte(stuck) }, &calls)
	runners, err := c.ListRunners(context.Background(), testProject)
	if err != nil || len(runners) == 0 || !runners[0].Truncated {
		t.Fatalf("runners=%+v err=%v", runners, err)
	}
	raw := readFixture(t, "runners_graphql.json")
	c = runnersFixtureServer(t, func(map[string]any) []byte { return []byte(raw) }, &calls)
	runners, _ = c.ListRunners(context.Background(), testProject)
	for _, r := range runners {
		if r.Truncated {
			t.Fatalf("complete list flagged: %+v", r)
		}
	}
}

// replaceFirst swaps the first occurrence of old in a fixture and fails
// unless the fixture has exactly want occurrences, so a fixture edit cannot
// silently weaken the test.
func replaceFirst(t *testing.T, raw, old, repl string, want int) string {
	t.Helper()
	if n := strings.Count(raw, old); n != want {
		t.Fatalf("fixture has %d occurrences of %q, want %d", n, old, want)
	}
	return strings.Replace(raw, old, repl, 1)
}
