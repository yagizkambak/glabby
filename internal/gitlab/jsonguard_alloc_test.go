package gitlab

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/time/rate"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// jsonCalls is every Client method that decodes a JSON answer. The downloads
// (JobTrace, DownloadArtifact, DownloadPackageFile) are raw and have their own
// size cap; RateLimit makes no request.
func jsonCalls(c Client) map[string]func() error {
	ctx := context.Background()
	const p = "g/p"
	e := func(_ any, err error) error { return err }
	return map[string]func() error{
		"ListPipelines":         func() error { return e(c.ListPipelines(ctx, p, ListPipelinesOptions{})) },
		"ListGroups":            func() error { return e(c.ListGroups(ctx, "", "")) },
		"ListSubGroups":         func() error { return e(c.ListGroups(ctx, "g", "")) },
		"ListGroupProjects":     func() error { return e(c.ListGroupProjects(ctx, "g", "")) },
		"ListUserProjects":      func() error { return e(c.ListUserProjects(ctx, 1, "")) },
		"SearchProjects":        func() error { return e(c.SearchProjects(ctx, "q")) },
		"GetPipelineGraph":      func() error { return e(c.GetPipelineGraph(ctx, p, 1)) },
		"GetJob":                func() error { return e(c.GetJob(ctx, p, 1)) },
		"RetryPipeline":         func() error { return e(c.RetryPipeline(ctx, p, 1)) },
		"CancelPipeline":        func() error { return e(c.CancelPipeline(ctx, p, 1)) },
		"CreatePipeline":        func() error { return e(c.CreatePipeline(ctx, p, model.CreatePipelineRequest{Ref: "main"})) },
		"RetryJob":              func() error { return e(c.RetryJob(ctx, p, 1)) },
		"CancelJob":             func() error { return e(c.CancelJob(ctx, p, 1)) },
		"PlayJob":               func() error { return e(c.PlayJob(ctx, p, 1, nil)) },
		"ListRefs":              func() error { return e(c.ListRefs(ctx, p, "")) },
		"PipelineInputs":        func() error { return e(c.PipelineInputs(ctx, p, "main")) },
		"ListMergeRequests":     func() error { return e(c.ListMergeRequests(ctx, p, ListMergeRequestsOptions{})) },
		"ApproveMergeRequest":   func() error { return c.ApproveMergeRequest(ctx, p, 1) },
		"UnapproveMergeRequest": func() error { return c.UnapproveMergeRequest(ctx, p, 1) },
		"MergeMergeRequest":     func() error { return c.MergeMergeRequest(ctx, p, 1, MergeOptions{}) },
		"RebaseMergeRequest":    func() error { return c.RebaseMergeRequest(ctx, p, 1) },
		"SetMergeRequestDraft":  func() error { return c.SetMergeRequestDraft(ctx, p, 1, true) },
		"ListEnvironments":      func() error { return e(c.ListEnvironments(ctx, p)) },
		"ListDeployments":       func() error { return e(c.ListDeployments(ctx, p, "prod", 20)) },
		"ApproveDeployment":     func() error { return c.ApproveDeployment(ctx, p, 1, true, "") },
		"StopEnvironment":       func() error { return c.StopEnvironment(ctx, p, 1) },
		"RollbackDeployment":    func() error { return e(c.RollbackDeployment(ctx, p, model.Deployment{DeployableJobID: 1})) },
		"ListProjectJobs":       func() error { return e(c.ListProjectJobs(ctx, p, nil, 100)) },
		"ListSchedules":         func() error { return e(c.ListSchedules(ctx, p)) },
		"PlaySchedule":          func() error { return c.PlaySchedule(ctx, p, 1) },
		"SetScheduleActive":     func() error { return c.SetScheduleActive(ctx, p, 1, true) },
		"ListRunners":           func() error { return e(c.ListRunners(ctx, p)) },
		"RunnerJobs":            func() error { return e(c.RunnerJobs(ctx, 1, 100)) },
		"SetRunnerPaused":       func() error { return c.SetRunnerPaused(ctx, 1, true) },
		"ListJobArtifacts":      func() error { return e(c.ListJobArtifacts(ctx, p, 1)) },
		"ListImageRepositories": func() error { return e(c.ListImageRepositories(ctx, model.Scope{Path: p}, "", "")) },
		"ListImageTags":         func() error { return e(c.ListImageTags(ctx, "gid://gitlab/ContainerRepository/1", ListTagsOptions{})) },
		"ListPackages":          func() error { return e(c.ListPackages(ctx, model.Scope{Path: p}, ListPackagesOptions{})) },
		"GetPackage":            func() error { return e(c.GetPackage(ctx, "gid://gitlab/Packages::Package/1")) },
		"CurrentUser":           func() error { return e(c.CurrentUser(ctx)) },
		"ServerInfo":            func() error { return e(c.ServerInfo(ctx)) },
		"TokenScopes":           func() error { return e(c.TokenScopes(ctx)) },
	}
}

// hostilePayload is a body of total bytes made of prefix, chunk repeated, suffix.
type hostilePayload struct {
	name                  string
	prefix, chunk, suffix string
}

// noDecode are the writes whose answer client-go does not decode: they succeed
// whatever the body is, and the guard only stops the drain.
var noDecode = map[string]bool{"UnapproveMergeRequest": true, "RebaseMergeRequest": true, "ApproveDeployment": true, "PlaySchedule": true}

const hostileBytes = 16 << 20

// hostilePayloads are shapes that decode into far more memory than they weigh.
func hostilePayloads() []hostilePayload {
	var keys strings.Builder
	for i := range 40_000 {
		fmt.Fprintf(&keys, `"k%d":{},`, i)
	}
	nested := `{"labels":[` + strings.Repeat("{},", 900) + `{}]},`
	return []hostilePayload{
		{"flat array", "[", strings.Repeat("{},", 4096), "{}]"},
		{"graphql nodes", `{"data":{"project":{"pipelines":{"nodes":[`, strings.Repeat("{},", 4096), "{}]}}}}"},
		{"nested arrays", "[", nested, "{}]"},
		{"many members", `{"data":{`, keys.String(), `"z":1}}`},
		{"errors list", `{"errors":[`, strings.Repeat("{},", 4096), "{}]}"},
	}
}

// serveHostile answers every request with 200 and the payload, repeated up to
// hostileBytes, as it is or gzipped, until the client hangs up.
func serveHostile(t *testing.T, pl hostilePayload, gz bool) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	chunk := []byte(pl.chunk)
	prefix, suffix := []byte(pl.prefix), []byte(pl.suffix)
	if gz {
		prefix, chunk, suffix = gzipChunk(t, prefix), gzipChunk(t, chunk), gzipChunk(t, suffix)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		if gz {
			w.Header().Set("Content-Encoding", "gzip")
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write(prefix); err != nil {
			return
		}
		for sent := 0; sent < hostileBytes; sent += len(pl.chunk) {
			if _, err := w.Write(chunk); err != nil || r.Context().Err() != nil {
				return
			}
		}
		_, _ = w.Write(suffix)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// allocBound is what a hostile answer may allocate per request, beyond its own
// bytes. The most seen is about 7 MiB (a buffer that grows; 13 MiB under
// -race), so the bound has room, and an unguarded body is hundreds of MiB over.
const allocBound = 32 << 20

func isLimitErr(err error) bool {
	return err != nil && (strings.Contains(err.Error(), errTooManyItems.text) || strings.Contains(err.Error(), errTooDeep.text))
}

// checkHostileCall runs one call and checks what it allocated and how it failed.
func checkHostileCall(t *testing.T, method string, call func() error, hits *atomic.Int64) uint64 {
	t.Helper()
	before := hits.Load()
	var err error
	alloc := measureAlloc(func() { err = call() })
	requests := hits.Load() - before
	if requests == 0 {
		t.Errorf("%s: no request was made (err = %v)", method, err)
	}
	// A method may ask more than once (schema introspection, then the query).
	if perRequest := alloc / uint64(max(requests, 1)); perRequest > allocBound {
		t.Errorf("%s: allocated %d MiB for %d requests", method, alloc>>20, requests)
	}
	switch {
	case noDecode[method]:
		if err != nil {
			t.Errorf("%s: err = %v, want nil: its answer is not decoded", method, err)
		}
	case !isLimitErr(err):
		t.Errorf("%s: err = %v, want the fixed limit text", method, err)
	case len(err.Error()) > 300:
		t.Errorf("%s: error text is %d bytes", method, len(err.Error()))
	}
	return alloc
}

func TestHostileJSONAnswersAreRefusedCheaply(t *testing.T) {
	for _, pl := range hostilePayloads() {
		for _, gz := range []bool{false, true} {
			name := pl.name
			if gz {
				name += " gzip"
			}
			t.Run(name, func(t *testing.T) {
				srv, hits := serveHostile(t, pl, gz)
				c := newTestClient(t, srv)
				raw(c).transport.Limiter = rate.NewLimiter(rate.Inf, 0)
				calls := jsonCalls(c)
				if len(calls) < 42 {
					t.Fatalf("only %d calls listed", len(calls))
				}
				var worst uint64
				for method, call := range calls {
					worst = max(worst, checkHostileCall(t, method, call, hits))
				}
				t.Logf("most allocated by one call: %d KiB", worst>>10)
			})
		}
	}
}

// atLimit is a list of n empty objects, bare or under the nodes of a project
// field of a GraphQL answer.
func atLimit(n int, field string) []byte {
	list := "[" + strings.TrimSuffix(strings.Repeat("{},", n), ",") + "]"
	if field != "" {
		return []byte(`{"data":{"project":{"` + field + `":{"nodes":` + list + `}}}}`)
	}
	return []byte(list)
}

// The largest list the guard lets through decodes into at most allocBound: this
// is where the array limits come from. jsonguard_worst_test.go has the totals.
func TestListsAtTheLimitStayUnderTheBound(t *testing.T) {
	for _, tc := range []struct {
		method, field string // a GraphQL field of the project, "" for REST
	}{
		{"ListUserProjects", ""},
		{"SearchProjects", ""},
		{"ListGroups", ""},
		{"RunnerJobs", ""},
		{"ListGroupProjects", ""},
		{"ListRefs", ""},
		{"ListPipelines", "pipelines"},
		{"ListMergeRequests", "mergeRequests"},
		{"ListEnvironments", "environments"},
		{"ListPackages", "packages"},
		{"ListProjectJobs", "jobs"},
	} {
		n := restLimits.array
		if tc.field != "" {
			n = graphqlLimits.array
		}
		body := atLimit(n, tc.field)
		c := fastClient(t, func(w http.ResponseWriter, r *http.Request) {
			if tc.field != "" && r.URL.Path != "/api/graphql" {
				_, _ = io.WriteString(w, "[]") // the REST request beside the GraphQL list
				return
			}
			_, _ = w.Write(body)
		})
		var err error
		alloc := measureAlloc(func() { err = jsonCalls(c)[tc.method]() })
		t.Logf("%s: %d KiB for %d elements (err: %v)", tc.method, alloc>>10, n, err)
		if isLimitErr(err) {
			t.Errorf("%s: refused at the limit: %v", tc.method, err)
		}
		if alloc > allocBound || alloc < 256<<10 { // less: the list was not decoded
			t.Errorf("%s: %d KiB", tc.method, alloc>>10)
		}
	}
}

// Error bodies are cut to maxErrBody before anything decodes them; at that
// size not even `[{},...]`, `[[[[...` or a list of errors amplifies.
func TestErrorBodiesCannotAmplify(t *testing.T) {
	bodies := map[string]string{
		"objects": "[" + strings.Repeat("{},", maxErrBody/3-2) + "{}]",
		"nested":  strings.Repeat("[", maxErrBody),
		"members": "{" + strings.Repeat(`"a":{},`, maxErrBody/7-2) + `"z":1}`,
		"errors":  `{"errors":[` + strings.Repeat("{},", maxErrBody/3-4) + "{}]}",
	}
	for name, body := range bodies {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		c := newTestClient(t, srv)
		raw(c).transport.Limiter = rate.NewLimiter(rate.Inf, 0)
		for method, call := range map[string]func() error{
			"REST": func() error { _, err := c.ListGroups(context.Background(), "", ""); return err },
			"GraphQL": func() error {
				_, err := c.ListPipelines(context.Background(), "g/p", ListPipelinesOptions{})
				return err
			},
		} {
			var err error
			alloc := measureAlloc(func() { err = call() })
			t.Logf("%s %s: %d KiB", name, method, alloc>>10)
			if err == nil || alloc > 8<<20 {
				t.Errorf("%s %s: err = %v, %d KiB", name, method, err, alloc>>10)
			}
		}
	}
}
