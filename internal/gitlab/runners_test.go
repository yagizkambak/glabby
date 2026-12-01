package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// runnersFixtureServer serves body for the runners query. Introspection
// requests are answered with a GraphQL error (so the full query is used) and
// are not counted in calls.
func runnersFixtureServer(t *testing.T, body func(vars map[string]any) []byte, calls *atomic.Int32) Client {
	t.Helper()
	return traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/graphql" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if strings.Contains(req.Query, "__type") {
			_, _ = w.Write([]byte(`{"errors":[{"message":"introspection disabled"}]}`))
			return
		}
		calls.Add(1)
		_, _ = w.Write(body(req.Variables))
	})
}

func TestListRunnersOneRequest(t *testing.T) {
	raw, err := os.ReadFile("testdata/runners_graphql.json")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	c := runnersFixtureServer(t, func(map[string]any) []byte { return raw }, &calls)

	runners, err := c.ListRunners(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("requests = %d, want 1", calls.Load())
	}
	if len(runners) != 2 {
		t.Fatalf("len %d, want 2", len(runners))
	}
}

func TestListRunnersMapsManagers(t *testing.T) {
	raw, err := os.ReadFile("testdata/runners_graphql.json")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	c := runnersFixtureServer(t, func(map[string]any) []byte { return raw }, &calls)

	runners, err := c.ListRunners(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	proj := runners[0]
	if proj.ID != 1001 || !proj.Paused || proj.Busy || proj.Type != "project_type" ||
		proj.Status != "never_contacted" || !proj.ContactedAt.IsZero() || len(proj.Tags) != 0 ||
		proj.Version != "" || proj.Executor != "" || proj.Platform != "" {
		t.Fatalf("project runner: %+v", proj)
	}
	grp := runners[1]
	if grp.ID != 50168641 || grp.Paused || !grp.Busy || grp.Type != "group_type" ||
		grp.Status != "online" || grp.Version != "19.6.1" || grp.Executor != "docker" ||
		grp.Platform != "linux/amd64" || len(grp.Tags) != 1 || grp.Tags[0] != "acme-k8s" ||
		grp.Description != "Acme | Docker Runner" {
		t.Fatalf("group runner: %+v", grp)
	}
	want := time.Date(2026, 11, 28, 13, 35, 10, 0, time.UTC)
	if !grp.ContactedAt.Equal(want) {
		t.Fatalf("ContactedAt %v, want %v", grp.ContactedAt, want)
	}
}

func runnerPage(id int, typ string, next string) string {
	cursor := "null"
	if next != "" {
		cursor = `"` + next + `"`
	}
	return fmt.Sprintf(`{"pageInfo":{"hasNextPage":%t,"endCursor":%s},"nodes":[{"id":"gid://gitlab/Ci::Runner/%d","description":"r%d","tagList":[],"contactedAt":null,"paused":false,"status":"ONLINE","jobExecutionStatus":"IDLE","runnerType":"%s","managers":{"nodes":[]}}]}`,
		next != "", cursor, id, id, typ)
}

// pagedRunnersBody answers the pagination test: project has 2 pages (ids 1, 2),
// group has 3 pages (ids 2, 3, 4); runner 2 is in both.
func pagedRunnersBody(vars map[string]any) []byte {
	var p, g string
	switch vars["pAfter"] {
	case nil:
		p = runnerPage(1, "PROJECT_TYPE", "p1")
	default:
		p = runnerPage(2, "PROJECT_TYPE", "")
	}
	switch vars["gAfter"] {
	case nil:
		g = runnerPage(2, "GROUP_TYPE", "g1")
	case "g1":
		g = runnerPage(3, "GROUP_TYPE", "g2")
	default:
		g = runnerPage(4, "GROUP_TYPE", "")
	}
	pf, gf := `"projectRunners":`+p, `"groupRunners":`+g
	if vars["pDone"] == true {
		pf = ""
	}
	if vars["gDone"] == true {
		gf = ""
	}
	parts := []string{}
	for _, f := range []string{pf, gf} {
		if f != "" {
			parts = append(parts, f)
		}
	}
	return []byte(`{"data":{"project":{` + strings.Join(parts, ",") + `}}}`)
}

func TestListRunnersPaginatesEachConnection(t *testing.T) {
	var calls atomic.Int32
	var seenVars []map[string]any
	c := runnersFixtureServer(t, func(vars map[string]any) []byte {
		seenVars = append(seenVars, vars)
		return pagedRunnersBody(vars)
	}, &calls)

	runners, err := c.ListRunners(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("requests = %d, want 3", calls.Load())
	}
	assertUniqueRunnerIDs(t, runners, 4)
	// Request 3: the project connection is finished and must be skipped.
	if seenVars[2]["pDone"] != true || seenVars[2]["gDone"] == true || seenVars[2]["gAfter"] != "g2" {
		t.Fatalf("third request vars: %v", seenVars[2])
	}
}

func assertUniqueRunnerIDs(t *testing.T, runners []model.Runner, want int) {
	t.Helper()
	ids := map[int]bool{}
	for _, r := range runners {
		if ids[r.ID] {
			t.Fatalf("duplicate runner %d", r.ID)
		}
		ids[r.ID] = true
	}
	if len(ids) != want {
		t.Fatalf("ids %v, want 1..%d", ids, want)
	}
}

func TestListRunnersStuckCursorEnds(t *testing.T) {
	var calls atomic.Int32
	stuck := `{"data":{"project":{"projectRunners":` + runnerPage(1, "PROJECT_TYPE", "same") +
		`,"groupRunners":{"pageInfo":{"hasNextPage":true,"endCursor":""},"nodes":[]}}}}`
	c := runnersFixtureServer(t, func(map[string]any) []byte { return []byte(stuck) }, &calls)
	runners, err := c.ListRunners(context.Background(), testProject)
	// A connection whose cursor is empty or repeats is treated as finished; the
	// partial result is returned without an error.
	if err != nil {
		t.Fatal(err)
	}
	if len(runners) != 1 || calls.Load() > 3 {
		t.Fatalf("runners=%d requests=%d", len(runners), calls.Load())
	}
}

func TestListRunnersRequestCap(t *testing.T) {
	var calls atomic.Int32
	c := runnersFixtureServer(t, func(map[string]any) []byte {
		n := calls.Load()
		page := runnerPage(int(n), "PROJECT_TYPE", fmt.Sprintf("c%d", n))
		return []byte(`{"data":{"project":{"projectRunners":` + page + `}}}`)
	}, &calls)
	if _, err := c.ListRunners(context.Background(), testProject); err == nil {
		t.Fatal("want error past the request cap")
	}
	if calls.Load() > maxRunnerRequests {
		t.Fatalf("requests = %d", calls.Load())
	}
}

func TestListRunnersSkipsBadID(t *testing.T) {
	body := []byte(`{"data":{"project":{"projectRunners":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[{"id":"gid://gitlab/Ci::Runner/oops","runnerType":"PROJECT_TYPE"}]},"groupRunners":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}`)
	var calls atomic.Int32
	c := runnersFixtureServer(t, func(map[string]any) []byte { return body }, &calls)
	runners, err := c.ListRunners(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	if len(runners) != 0 {
		t.Fatalf("runners = %+v, want none", runners)
	}
}

func TestListRunnersRunningIsBusy(t *testing.T) {
	if r, _ := mapGQLRunner(gqlRunner{ID: "gid://gitlab/Ci::Runner/5", JobExecutionStatus: "RUNNING"}); !r.Busy {
		t.Fatal("RUNNING must be busy")
	}
}

func TestListRunnersContactedAtRefreshes(t *testing.T) {
	raw, err := os.ReadFile("testdata/runners_graphql.json")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	body := raw
	c := runnersFixtureServer(t, func(map[string]any) []byte { return body }, &calls)

	first, err := c.ListRunners(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	body = []byte(strings.Replace(string(raw), "2026-11-28T13:35:10Z", "2026-11-28T14:00:00Z", 1))
	second, err := c.ListRunners(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	if !second[1].ContactedAt.After(first[1].ContactedAt) ||
		second[1].ContactedAt.Hour() != 14 {
		t.Fatalf("ContactedAt did not refresh: %v then %v", first[1].ContactedAt, second[1].ContactedAt)
	}
}

func TestCountInstanceRunners(t *testing.T) {
	var instanceCalls atomic.Int32
	var instanceQuery string
	c := traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		instanceCalls.Add(1)
		instanceQuery = r.URL.RawQuery
		w.Header().Set("X-Total", "18")
		_, _ = w.Write([]byte(`[{"id": 99, "runner_type": "instance_type"}]`))
	})
	counter, ok := c.(InstanceRunnerCounter)
	if !ok {
		t.Fatal("client does not implement InstanceRunnerCounter")
	}
	n, err := counter.CountInstanceRunners(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	if n != 18 || instanceCalls.Load() != 1 {
		t.Fatalf("instance count=%d calls=%d", n, instanceCalls.Load())
	}
	if !strings.Contains(instanceQuery, "type=instance_type") ||
		!strings.Contains(instanceQuery, "status=online") ||
		!strings.Contains(instanceQuery, "per_page=1") {
		t.Fatalf("unexpected instance query: %q", instanceQuery)
	}
}

func TestRunnerJobs(t *testing.T) {
	raw, err := os.ReadFile("testdata/runner_jobs.json")
	if err != nil {
		t.Fatal(err)
	}

	var gotPath string
	var gotQuery map[string][]string
	c := traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query()
		_, _ = w.Write(raw)
	})

	jobs, err := c.RunnerJobs(context.Background(), 50168641, 10)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/v4/runners/50168641/jobs" {
		t.Fatalf("path %q", gotPath)
	}
	if gotQuery["per_page"][0] != "10" || gotQuery["order_by"][0] != "id" || gotQuery["sort"][0] != "desc" {
		t.Fatalf("query %v", gotQuery)
	}
	if len(jobs) != 2 {
		t.Fatalf("len %d, want 2", len(jobs))
	}

	j0 := jobs[0]
	if j0.ID != 15625004550 || j0.Name != "lint" || j0.Stage != "test" || j0.Status != model.StatusRunning ||
		j0.PipelineIID != 133 || j0.Ref != "main" || j0.HasCoverage || j0.CreatedAt.IsZero() || j0.StartedAt.IsZero() {
		t.Fatalf("job 0: %+v", j0)
	}
	j1 := jobs[1]
	if j1.ID != 18414405773 || j1.Status != model.StatusFailed || j1.FailureReason != "script_failure" ||
		!j1.HasCoverage || j1.Coverage != 82.6 || j1.PipelineIID != 133 {
		t.Fatalf("job 1: %+v", j1)
	}
}
