package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

func actionClient(t *testing.T, h http.HandlerFunc) Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-secret", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRetryAndCancelPipeline(t *testing.T) {
	var paths []string
	var methods []string
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.EscapedPath())
		switch {
		case strings.HasSuffix(r.URL.EscapedPath(), "/pipelines/1428/retry"):
			_, _ = w.Write([]byte(`{"id":1428,"iid":212,"status":"running","ref":"main","sha":"a1f3c9e3deadbeef","source":"push","web_url":"https://gitlab.example/p/-/pipelines/1428","duration":45,"created_at":"2026-11-27T09:15:00Z","user":{"username":"alice"}}`))
		case strings.HasSuffix(r.URL.EscapedPath(), "/pipelines/1428/cancel"):
			_, _ = w.Write([]byte(`{"id":1428,"iid":212,"status":"canceled","ref":"main","sha":"a1f3c9e3deadbeef","source":"push","web_url":"https://gitlab.example/p/-/pipelines/1428"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	p, err := c.RetryPipeline(context.Background(), testProject, 1428)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != 1428 || p.IID != 212 || p.Status != model.StatusRunning || p.Ref != "main" || p.SHA != "a1f3c9e3" || p.Source != "push" || p.Author != "alice" || p.Duration != 45*time.Second {
		t.Fatalf("retry pipeline %+v", p)
	}

	cp, err := c.CancelPipeline(context.Background(), testProject, 1428)
	if err != nil {
		t.Fatal(err)
	}
	if cp.ID != 1428 || cp.IID != 212 || cp.Status != model.StatusCanceled {
		t.Fatalf("cancel pipeline %+v", cp)
	}
	if !slices.Equal(methods, []string{http.MethodPost, http.MethodPost}) {
		t.Fatalf("methods %v", methods)
	}
	wantPrefix := "/api/v4/projects/acme%2Fshop%2Fshop-api/pipelines/1428/"
	if paths[0] != wantPrefix+"retry" || paths[1] != wantPrefix+"cancel" {
		t.Fatalf("paths %v", paths)
	}
}

func TestCreatePipelineWithVariablesAndInputs(t *testing.T) {
	var method, path string
	var body map[string]any
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.EscapedPath()
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":2000,"iid":220,"status":"created","ref":"release/1.0","sha":"1234567890abcdef","source":"api","web_url":"https://gitlab.example/p/-/pipelines/2000"}`))
	})

	req := model.CreatePipelineRequest{
		Ref: "release/1.0",
		Variables: []model.Variable{
			{Key: "DEPLOY_ENV", Value: "staging"},
			{Key: "KUBECONFIG", Value: "cfg-content", File: true},
		},
		Inputs: map[string]any{
			"environment": "staging",
			"replicas":    3,
			"weight":      int64(42),
			"ratio":       0.75,
			"dry_run":     true,
			"regions":     []string{"eu-west", "us-east"},
		},
	}
	p, err := c.CreatePipeline(context.Background(), testProject, req)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != 2000 || p.IID != 220 || p.Status != model.StatusCreated || p.Ref != "release/1.0" || p.SHA != "12345678" {
		t.Fatalf("created pipeline %+v", p)
	}
	if method != http.MethodPost || path != "/api/v4/projects/acme%2Fshop%2Fshop-api/pipeline" {
		t.Fatalf("method %q path %q", method, path)
	}
	checkCreateBody(t, body)
}

func checkCreateBody(t *testing.T, body map[string]any) {
	t.Helper()
	if body["ref"] != "release/1.0" {
		t.Fatalf("body ref %v", body["ref"])
	}
	vars, ok := body["variables"].([]any)
	if !ok || len(vars) != 2 {
		t.Fatalf("variables %#v", body["variables"])
	}
	checkVarAttr(t, "var 0", vars[0], "DEPLOY_ENV", "staging", "env_var")
	checkVarAttr(t, "var 1", vars[1], "KUBECONFIG", "cfg-content", "file")
	inputs, ok := body["inputs"].(map[string]any)
	if !ok {
		t.Fatalf("inputs %#v", body["inputs"])
	}
	if inputs["environment"] != "staging" || inputs["replicas"] != float64(3) || inputs["weight"] != float64(42) || inputs["ratio"] != 0.75 || inputs["dry_run"] != true {
		t.Fatalf("inputs %#v", inputs)
	}
	regions, ok := inputs["regions"].([]any)
	if !ok || len(regions) != 2 || regions[0] != "eu-west" || regions[1] != "us-east" {
		t.Fatalf("regions %#v", inputs["regions"])
	}
}

// checkVarAttr asserts one serialised variable entry.
func checkVarAttr(t *testing.T, label string, got any, key, value, typ string) {
	t.Helper()
	m, _ := got.(map[string]any)
	if m["key"] != key || m["value"] != value || m["variable_type"] != typ {
		t.Fatalf("%s %#v", label, m)
	}
}

func TestCreatePipelineUnsupportedInputDoesNotLeakValue(t *testing.T) {
	const secret = "super-secret-val"
	type bad struct{ Secret string }
	called := 0
	c := actionClient(t, func(w http.ResponseWriter, _ *http.Request) {
		called++
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":2000}`))
	})
	cases := []struct {
		name    string
		val     any
		wantErr string
	}{
		{"top-level struct", bad{secret}, "unsupported input type gitlab.bad"},
		{"nested in slice", []any{"a", 1.0, bad{secret}}, "unsupported input type gitlab.bad"},
		{"nested in map", map[string]any{"k": bad{secret}}, "unsupported input type gitlab.bad"},
		{"top-level nil", nil, "unsupported input type <nil>"},
		{"top-level NaN", math.NaN(), "non-finite float input"},
		{"top-level +Inf", math.Inf(1), "non-finite float input"},
		{"top-level -Inf", math.Inf(-1), "non-finite float input"},
		{"nested NaN in slice", []any{"a", math.NaN()}, "non-finite float input"},
		{"nested Inf in map", map[string]any{"k": math.Inf(1)}, "non-finite float input"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.CreatePipeline(context.Background(), testProject, model.CreatePipelineRequest{
				Ref:    "main",
				Inputs: map[string]any{"bad": tc.val},
			})
			if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q without secret", err, tc.wantErr)
			}
		})
	}
	if called != 0 {
		t.Fatalf("API called %d times for invalid inputs, want 0", called)
	}
}

func TestCreatePipelineMixedArrayInputs(t *testing.T) {
	var rawBody string
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rawBody = string(b)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":2001,"iid":221,"status":"created","ref":"main","sha":"1234567890abcdef","source":"api"}`))
	})

	req := model.CreatePipelineRequest{
		Ref: "main",
		Inputs: map[string]any{
			"mix":       []any{"a", 1.0, true},
			"nested":    []any{map[string]any{"env": "prod", "count": 2}},
			"with_null": []any{"a", nil, map[string]any{"k": nil}},
		},
	}
	p, err := c.CreatePipeline(context.Background(), testProject, req)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != 2001 || p.IID != 221 {
		t.Fatalf("pipeline = %+v", p)
	}
	if !strings.Contains(rawBody, `"mix":["a",1,true]`) {
		t.Fatalf("rawBody = %s, want mix serialized as [\"a\",1,true]", rawBody)
	}
	if !strings.Contains(rawBody, `"with_null":["a",null,{"k":null}]`) {
		t.Fatalf("rawBody = %s, want with_null serialized with JSON nulls", rawBody)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(rawBody), &decoded); err != nil {
		t.Fatalf("unmarshal %s: %v", rawBody, err)
	}
	inputs, _ := decoded["inputs"].(map[string]any)
	mix, _ := inputs["mix"].([]any)
	if !slices.Equal(mix, []any{"a", float64(1), true}) {
		t.Fatalf("decoded mix = %#v, want []any{\"a\", 1, true}", mix)
	}
}

func jobActionClient(t *testing.T, paths, playBodies *[]string) Client {
	t.Helper()
	return actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		*paths = append(*paths, r.Method+" "+r.URL.EscapedPath())
		raw, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.EscapedPath(), "/jobs/101/retry"):
			_, _ = w.Write([]byte(`{"id":201,"name":"compile","stage":"build","status":"pending","duration":0,"runner":{"description":"runner-a"}}`))
		case strings.HasSuffix(r.URL.EscapedPath(), "/jobs/102/cancel"):
			_, _ = w.Write([]byte(`{"id":102,"name":"unit","stage":"test","status":"canceled","duration":12.5,"runner":{"description":"runner-b"}}`))
		case strings.HasSuffix(r.URL.EscapedPath(), "/jobs/104/play"):
			*playBodies = append(*playBodies, string(raw))
			_, _ = w.Write([]byte(`{"id":104,"name":"prod","stage":"deploy","status":"pending","duration":0}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func TestRetryCancelJob(t *testing.T) {
	var paths, playBodies []string
	c := jobActionClient(t, &paths, &playBodies)

	rj, err := c.RetryJob(context.Background(), testProject, 101)
	if err != nil {
		t.Fatal(err)
	}
	if rj.ID != 201 || rj.Name != "compile" || rj.Stage != "build" || rj.Status != model.StatusPending || rj.Runner != "runner-a" {
		t.Fatalf("retry job %+v", rj)
	}

	cj, err := c.CancelJob(context.Background(), testProject, 102)
	if err != nil {
		t.Fatal(err)
	}
	if cj.ID != 102 || cj.Status != model.StatusCanceled || cj.Duration != 12500*time.Millisecond || cj.Runner != "runner-b" {
		t.Fatalf("cancel job %+v", cj)
	}

	base := "POST /api/v4/projects/acme%2Fshop%2Fshop-api/jobs/"
	wantPaths := []string{base + "101/retry", base + "102/cancel"}
	if !slices.Equal(paths, wantPaths) {
		t.Fatalf("paths %v, want %v", paths, wantPaths)
	}
}

func TestPlayJobVariables(t *testing.T) {
	var paths, playBodies []string
	c := jobActionClient(t, &paths, &playBodies)

	// PlayJob with variables sends job_variables_attributes.
	pj, err := c.PlayJob(context.Background(), testProject, 104, []model.Variable{
		{Key: "TARGET", Value: "eu"},
		{Key: "CERT", Value: "pem", File: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pj.ID != 104 || pj.Status != model.StatusPending {
		t.Fatalf("play job %+v", pj)
	}

	// PlayJob without variables sends no job_variables_attributes body.
	if _, err := c.PlayJob(context.Background(), testProject, 104, nil); err != nil {
		t.Fatal(err)
	}

	if len(playBodies) != 2 {
		t.Fatalf("playBodies %v", playBodies)
	}
	var playWithVars map[string]any
	if err := json.Unmarshal([]byte(playBodies[0]), &playWithVars); err != nil {
		t.Fatalf("play body 0 %q: %v", playBodies[0], err)
	}
	jva, ok := playWithVars["job_variables_attributes"].([]any)
	if !ok || len(jva) != 2 {
		t.Fatalf("job_variables_attributes %#v", playWithVars)
	}
	checkVarAttr(t, "play var 0", jva[0], "TARGET", "eu", "env_var")
	checkVarAttr(t, "play var 1", jva[1], "CERT", "pem", "file")
	if strings.TrimSpace(playBodies[1]) != "{}" {
		t.Fatalf("expected {} body for PlayJob without vars, got %q", playBodies[1])
	}

	base := "POST /api/v4/projects/acme%2Fshop%2Fshop-api/jobs/"
	wantPaths := []string{base + "104/play", base + "104/play"}
	if !slices.Equal(paths, wantPaths) {
		t.Fatalf("paths %v, want %v", paths, wantPaths)
	}
}

func TestListRefsBranchesAndTags(t *testing.T) {
	var queries []string
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Path+"?"+r.URL.RawQuery)
		switch {
		case strings.HasSuffix(r.URL.Path, "/repository/branches"):
			_, _ = w.Write([]byte(`[{"name":"develop","default":false},{"name":"main","default":true},{"name":"release/1.0","default":false}]`))
		case strings.HasSuffix(r.URL.Path, "/repository/tags"):
			_, _ = w.Write([]byte(`[{"name":"v1.2.0"},{"name":"v1.1.0"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	refs, err := c.ListRefs(context.Background(), testProject, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Ref{
		{Name: "main", Default: true},
		{Name: "develop"},
		{Name: "release/1.0"},
		{Name: "v1.2.0", Tag: true},
		{Name: "v1.1.0", Tag: true},
	}
	if !slices.Equal(refs, want) {
		t.Fatalf("refs %+v, want %+v", refs, want)
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "per_page=20") || strings.Contains(queries[0], "search=") ||
		!strings.Contains(queries[1], "per_page=20") || strings.Contains(queries[1], "search=") {
		t.Fatalf("queries without search: %v", queries)
	}

	queries = nil
	if _, err := c.ListRefs(context.Background(), testProject, "rel"); err != nil {
		t.Fatal(err)
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "search=rel") || !strings.Contains(queries[1], "search=rel") {
		t.Fatalf("queries with search: %v", queries)
	}
}

func TestPipelineInputsParsesTypes(t *testing.T) {
	b, err := os.ReadFile("testdata/inputs.json")
	if err != nil {
		t.Fatal(err)
	}
	var reqBody map[string]any
	c := serve(t, func() []byte { return b }, func(_ *http.Request, raw []byte) {
		_ = json.Unmarshal(raw, &reqBody)
	})

	inputs, err := c.PipelineInputs(context.Background(), testProject, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 4 {
		t.Fatalf("len %d, want 4: %+v", len(inputs), inputs)
	}

	vars, _ := reqBody["variables"].(map[string]any)
	if vars["project"] != testProject || vars["ref"] != "main" {
		t.Fatalf("graphql vars %v", vars)
	}

	if inputs[0].Name != "environment" || inputs[0].Type != model.InputString || !inputs[0].Required ||
		inputs[0].Description != "Target deployment environment" || inputs[0].Default != "staging" ||
		!slices.Equal(inputs[0].Options, []string{"staging", "production"}) {
		t.Fatalf("input[0] %+v", inputs[0])
	}
	if inputs[1].Name != "replicas" || inputs[1].Type != model.InputNumber || inputs[1].Required || inputs[1].Default != float64(3) {
		t.Fatalf("input[1] %+v", inputs[1])
	}
	if inputs[2].Name != "dry_run" || inputs[2].Type != model.InputBoolean || inputs[2].Required || inputs[2].Default != true {
		t.Fatalf("input[2] %+v", inputs[2])
	}
	arr, ok := inputs[3].Default.([]any)
	if inputs[3].Name != "regions" || inputs[3].Type != model.InputArray || !inputs[3].Required || !ok || len(arr) != 2 {
		t.Fatalf("input[3] %+v", inputs[3])
	}
}

func TestPipelineInputsNull(t *testing.T) {
	b, err := os.ReadFile("testdata/inputs_null.json")
	if err != nil {
		t.Fatal(err)
	}
	c := serve(t, func() []byte { return b }, nil)

	inputs, err := c.PipelineInputs(context.Background(), testProject, "main")
	if err != nil {
		t.Fatal(err)
	}
	if inputs != nil {
		t.Fatalf("want nil inputs, got %+v", inputs)
	}

	// Missing project returns a clear error.
	missing := serve(t, func() []byte { return []byte(`{"data":{"project":null}}`) }, nil)
	if _, err := missing.PipelineInputs(context.Background(), "x/y", "main"); err == nil || !strings.Contains(err.Error(), `project "x/y" not found`) {
		t.Fatalf("missing project err %v", err)
	}
}

func TestApproveUnapproveMergeRequest(t *testing.T) {
	var calls []string
	var approveBody string
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		raw, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/42/approve"):
			approveBody = strings.TrimSpace(string(raw))
			_, _ = w.Write([]byte(`{"id":1,"iid":42,"approved":true}`))
		case strings.HasSuffix(r.URL.EscapedPath(), "/merge_requests/42/unapprove"):
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	if err := c.ApproveMergeRequest(context.Background(), testProject, 42); err != nil {
		t.Fatal(err)
	}
	if err := c.UnapproveMergeRequest(context.Background(), testProject, 42); err != nil {
		t.Fatal(err)
	}

	base := "POST /api/v4/projects/acme%2Fshop%2Fshop-api/merge_requests/42/"
	want := []string{base + "approve", base + "unapprove"}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls %v, want %v", calls, want)
	}
	if approveBody != "{}" {
		t.Fatalf("approve body %q, want {}", approveBody)
	}
}

func TestMergeRequestMergeOptions(t *testing.T) {
	cases := []struct {
		name string
		opt  MergeOptions
	}{
		{name: "all true", opt: MergeOptions{Squash: true, RemoveSourceBranch: true, WhenPipelineSucceeds: true}},
		{name: "all false", opt: MergeOptions{Squash: false, RemoveSourceBranch: false, WhenPipelineSucceeds: false}},
		{name: "squash only", opt: MergeOptions{Squash: true, RemoveSourceBranch: false, WhenPipelineSucceeds: false}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkMergeOptions(t, tc.opt) })
	}
}

func checkMergeOptions(t *testing.T, opt MergeOptions) {
	t.Helper()
	var method, path string
	var body map[string]any
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.EscapedPath()
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("unmarshal body %q: %v", string(raw), err)
		}
		_, _ = w.Write([]byte(`{"id":1,"iid":42,"state":"merged"}`))
	})

	if err := c.MergeMergeRequest(context.Background(), testProject, 42, opt); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPut || path != "/api/v4/projects/acme%2Fshop%2Fshop-api/merge_requests/42/merge" {
		t.Fatalf("got %s %s", method, path)
	}
	if body["squash"] != opt.Squash {
		t.Fatalf("squash %v, want %v", body["squash"], opt.Squash)
	}
	if body["should_remove_source_branch"] != opt.RemoveSourceBranch {
		t.Fatalf("should_remove_source_branch %v, want %v", body["should_remove_source_branch"], opt.RemoveSourceBranch)
	}
	if body["merge_when_pipeline_succeeds"] != opt.WhenPipelineSucceeds {
		t.Fatalf("merge_when_pipeline_succeeds %v, want %v", body["merge_when_pipeline_succeeds"], opt.WhenPipelineSucceeds)
	}
}

func TestRebaseMergeRequest(t *testing.T) {
	var method, path, body string
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.EscapedPath()
		raw, _ := io.ReadAll(r.Body)
		body = strings.TrimSpace(string(raw))
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"rebase_in_progress":true}`))
	})

	if err := c.RebaseMergeRequest(context.Background(), testProject, 42); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPut || path != "/api/v4/projects/acme%2Fshop%2Fshop-api/merge_requests/42/rebase" {
		t.Fatalf("got %s %s", method, path)
	}
	if body != "{}" {
		t.Fatalf("body %q, want {}", body)
	}
}

func TestSetMergeRequestDraft(t *testing.T) {
	cases := []struct {
		name    string
		current string
		draft   bool
		want    string
	}{
		{name: "mark draft", current: "Add feature", draft: true, want: "Draft: Add feature"},
		{name: "already draft", current: "Draft: Add feature", draft: true, want: "Draft: Add feature"},
		{name: "legacy wip to draft", current: "WIP: Add feature", draft: true, want: "Draft: Add feature"},
		{name: "unmark draft", current: "Draft: Add feature", draft: false, want: "Add feature"},
		{name: "unmark lowercase draft", current: "draft: Add feature", draft: false, want: "Add feature"},
		{name: "unmark legacy wip", current: "WIP: Add feature", draft: false, want: "Add feature"},
		{name: "already ready", current: "Add feature", draft: false, want: "Add feature"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var methods []string
			var gotTitle string
			c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
				methods = append(methods, r.Method+" "+r.URL.EscapedPath())
				switch r.Method {
				case http.MethodGet:
					_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "iid": 42, "title": tc.current})
				case http.MethodPut:
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					gotTitle, _ = body["title"].(string)
					_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "iid": 42, "title": gotTitle})
				default:
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			})

			if err := c.SetMergeRequestDraft(context.Background(), testProject, 42, tc.draft); err != nil {
				t.Fatal(err)
			}
			wantPath := "/api/v4/projects/acme%2Fshop%2Fshop-api/merge_requests/42"
			if !slices.Equal(methods, []string{"GET " + wantPath, "PUT " + wantPath}) {
				t.Fatalf("calls %v", methods)
			}
			if gotTitle != tc.want {
				t.Fatalf("title %q, want %q", gotTitle, tc.want)
			}
		})
	}
}

func TestApproveRejectDeployment(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.EscapedPath())
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"status":"approved"}`))
	})

	if err := c.ApproveDeployment(context.Background(), testProject, 812, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.ApproveDeployment(context.Background(), testProject, 812, true, "looks good"); err != nil {
		t.Fatal(err)
	}
	if err := c.ApproveDeployment(context.Background(), testProject, 812, false, "waiting for QA"); err != nil {
		t.Fatal(err)
	}

	wantPath := "POST /api/v4/projects/acme%2Fshop%2Fshop-api/deployments/812/approval"
	if !slices.Equal(paths, []string{wantPath, wantPath, wantPath}) {
		t.Fatalf("paths %v", paths)
	}
	if bodies[0]["status"] != "approved" {
		t.Fatalf("body 0 %#v", bodies[0])
	}
	if _, hasComment := bodies[0]["comment"]; hasComment {
		t.Fatalf("expected no comment key when empty, got %#v", bodies[0])
	}
	if bodies[1]["status"] != "approved" || bodies[1]["comment"] != "looks good" {
		t.Fatalf("body 1 %#v", bodies[1])
	}
	if bodies[2]["status"] != "rejected" || bodies[2]["comment"] != "waiting for QA" {
		t.Fatalf("body 2 %#v", bodies[2])
	}
}

func TestStopEnvironment(t *testing.T) {
	var method, path, body string
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.EscapedPath()
		raw, _ := io.ReadAll(r.Body)
		body = strings.TrimSpace(string(raw))
		_, _ = w.Write([]byte(`{"id":17,"name":"staging","state":"stopping"}`))
	})

	if err := c.StopEnvironment(context.Background(), testProject, 17); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/api/v4/projects/acme%2Fshop%2Fshop-api/environments/17/stop" {
		t.Fatalf("got %s %s", method, path)
	}
	if body != "{}" {
		t.Fatalf("body %q, want {}", body)
	}
}

func TestRollbackRetriesDeployableJob(t *testing.T) {
	var calls []string
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		_, _ = w.Write([]byte(`{"id":556,"name":"deploy-prod","stage":"deploy","status":"pending","duration":0,"runner":{"description":"runner-prod"}}`))
	})

	job, err := c.RollbackDeployment(context.Background(), testProject, model.Deployment{ID: 810, IID: 10, DeployableJobID: 555})
	if err != nil {
		t.Fatal(err)
	}
	if job.ID != 556 || job.Name != "deploy-prod" || job.Stage != "deploy" || job.Status != model.StatusPending || job.Runner != "runner-prod" {
		t.Fatalf("rollback job %+v", job)
	}
	want := []string{"POST /api/v4/projects/acme%2Fshop%2Fshop-api/jobs/555/retry"}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls %v, want %v", calls, want)
	}

	// Missing deployable job ID returns a readable error without calling the API.
	calls = nil
	if _, err := c.RollbackDeployment(context.Background(), testProject, model.Deployment{ID: 811, DeployableJobID: 0}); err == nil {
		t.Fatal("expected error for zero DeployableJobID")
	}
	if len(calls) != 0 {
		t.Fatalf("expected no API calls, got %v", calls)
	}
}

func TestPlaySchedule(t *testing.T) {
	var method, path string
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.EscapedPath()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"message":"201 Created"}`))
	})

	if err := c.PlaySchedule(context.Background(), testProject, 9); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/api/v4/projects/acme%2Fshop%2Fshop-api/pipeline_schedules/9/play" {
		t.Fatalf("got %s %s", method, path)
	}
}

func TestSetScheduleActive(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.EscapedPath())
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		_, _ = w.Write([]byte(`{"id":9,"active":false}`))
	})

	if err := c.SetScheduleActive(context.Background(), testProject, 9, false); err != nil {
		t.Fatal(err)
	}
	if err := c.SetScheduleActive(context.Background(), testProject, 9, true); err != nil {
		t.Fatal(err)
	}

	wantPath := "PUT /api/v4/projects/acme%2Fshop%2Fshop-api/pipeline_schedules/9"
	if !slices.Equal(paths, []string{wantPath, wantPath}) {
		t.Fatalf("paths %v", paths)
	}
	if bodies[0]["active"] != false || bodies[1]["active"] != true {
		t.Fatalf("bodies %#v", bodies)
	}
}

func TestSetRunnerPaused(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	c := actionClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.EscapedPath())
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		_, _ = w.Write([]byte(`{"id":77,"paused":true}`))
	})

	if err := c.SetRunnerPaused(context.Background(), 77, true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetRunnerPaused(context.Background(), 77, false); err != nil {
		t.Fatal(err)
	}

	wantPath := "PUT /api/v4/runners/77"
	if !slices.Equal(paths, []string{wantPath, wantPath}) {
		t.Fatalf("paths %v", paths)
	}
	if bodies[0]["paused"] != true || bodies[1]["paused"] != false {
		t.Fatalf("bodies %#v", bodies)
	}
}

func TestWriteErrorsAreReadable(t *testing.T) {
	cases := []struct {
		name         string
		status       int
		body         string
		call         func(Client) error
		wantContains string
	}{
		{
			name:   "merge 405 with server message",
			status: http.StatusMethodNotAllowed,
			body:   `{"message":"pipeline must succeed"}`,
			call: func(c Client) error {
				return c.MergeMergeRequest(context.Background(), testProject, 42, MergeOptions{})
			},
			wantContains: "not mergeable: pipeline must succeed",
		},
		{
			name:   "merge 406 default reason",
			status: http.StatusNotAcceptable,
			body:   `{"message":"406 Not Acceptable"}`,
			call: func(c Client) error {
				return c.MergeMergeRequest(context.Background(), testProject, 42, MergeOptions{})
			},
			wantContains: "not mergeable: branch cannot be merged",
		},
		{
			name:         "runner 403 needs maintainer role",
			status:       http.StatusForbidden,
			body:         `{"message":"403 Forbidden"}`,
			call:         func(c Client) error { return c.SetRunnerPaused(context.Background(), 77, true) },
			wantContains: "forbidden: needs maintainer role",
		},
		{
			name:         "approve 403 with server detail",
			status:       http.StatusForbidden,
			body:         `{"message":"403 Forbidden - cannot approve own merge request"}`,
			call:         func(c Client) error { return c.ApproveMergeRequest(context.Background(), testProject, 42) },
			wantContains: "forbidden: cannot approve own merge request",
		},
		{
			name:         "stop environment 403 default",
			status:       http.StatusForbidden,
			body:         ``,
			call:         func(c Client) error { return c.StopEnvironment(context.Background(), testProject, 17) },
			wantContains: "forbidden: insufficient permissions",
		},
		{
			name:   "merge 409 conflict with reason",
			status: http.StatusConflict,
			body:   `{"message":"SHA does not match HEAD of source branch"}`,
			call: func(c Client) error {
				return c.MergeMergeRequest(context.Background(), testProject, 42, MergeOptions{})
			},
			wantContains: "conflict: SHA does not match HEAD of source branch",
		},
		{
			name:         "deployment approval 409 default reason",
			status:       http.StatusConflict,
			body:         `{"message":"409 Conflict"}`,
			call:         func(c Client) error { return c.ApproveDeployment(context.Background(), testProject, 812, true, "") },
			wantContains: "conflict: state changed, refresh and retry",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := actionClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			checkWriteError(t, tc.call(c), tc.status, tc.wantContains)
		})
	}
}

func checkWriteError(t *testing.T, err error, status int, wantContains string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error for status %d", status)
	}
	if StatusCode(err) != status {
		t.Fatalf("StatusCode(err) = %d, want %d (err: %v)", StatusCode(err), status, err)
	}
	var he *HTTPError
	if !errors.As(err, &he) || he.StatusCode != status {
		t.Fatalf("errors.As(*HTTPError) failed: %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, wantContains) {
		t.Fatalf("err.Error() = %q, want substring %q", msg, wantContains)
	}
	if strings.Contains(msg, "http://") || strings.Contains(msg, "glpat-secret") || strings.Contains(msg, "unexpected HTTP status") {
		t.Fatalf("err.Error() leaks transport noise or secret: %q", msg)
	}
}

func TestFlattenErrorValue(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"string trimmed", "  boom \n", "boom"},
		{"array joined", []any{"a", " b ", ""}, "a, b"},
		{"empty array", []any{}, ""},
		{"map sorted by key", map[string]any{"z": "last", "a": "first"}, "first; last"},
		{"map of arrays", map[string]any{"name": []any{"is taken", "is short"}, "base": "bad"}, "bad; is taken, is short"},
		{"nested array in array", []any{[]any{"x", "y"}, "z"}, "x, y, z"},
		{"map skips empty", map[string]any{"a": "", "b": "kept"}, "kept"},
		{"number ignored", 42.0, ""},
		{"nil", nil, ""},
		{"non-string items ignored", []any{1.0, true, "ok"}, "ok"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := flattenErrorValue(c.in); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestWriteErrorTransportFailureHasNoStatus(t *testing.T) {
	cause := &url.Error{Op: "Post", URL: "https://gitlab.example/api", Err: errors.New("dial tcp: refused")}
	err := wrapWriteError("retry job", cause)
	if got := StatusCode(err); got != 0 {
		t.Fatalf("StatusCode = %d, want 0", got)
	}
	var he *HTTPError
	if errors.As(err, &he) {
		t.Fatalf("errors.As found an *HTTPError (%v) in a transport failure", he)
	}
	if !errors.Is(err, cause) {
		t.Fatal("the transport cause must stay reachable")
	}
}
