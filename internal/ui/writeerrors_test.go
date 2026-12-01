package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
)

// TestWriteErrorsReadable drives every REST write against a server that
// answers with each status and checks the toast text: no URL, and the wording
// the gitlab layer chose. Each row gets its own client, which keeps it under
// the rate limiter's burst.
func TestWriteErrorsReadable(t *testing.T) {
	const p = "g/p"
	type row struct {
		name string
		call func(context.Context, gitlab.Client) error
		want map[int]string // status -> exact text
	}
	writes := []row{
		{"RetryPipeline", func(ctx context.Context, c gitlab.Client) error { _, e := c.RetryPipeline(ctx, p, 1); return e }, generic("retry pipeline")},
		{"CancelPipeline", func(ctx context.Context, c gitlab.Client) error { _, e := c.CancelPipeline(ctx, p, 1); return e }, generic("cancel pipeline")},
		{"CreatePipeline", func(ctx context.Context, c gitlab.Client) error {
			_, e := c.CreatePipeline(ctx, p, model.CreatePipelineRequest{Ref: "main"})
			return e
		}, generic("create pipeline")},
		{"RetryJob", func(ctx context.Context, c gitlab.Client) error { _, e := c.RetryJob(ctx, p, 1); return e }, generic("retry job")},
		{"CancelJob", func(ctx context.Context, c gitlab.Client) error { _, e := c.CancelJob(ctx, p, 1); return e }, generic("cancel job")},
		{"PlayJob", func(ctx context.Context, c gitlab.Client) error { _, e := c.PlayJob(ctx, p, 1, nil); return e }, generic("play job")},
		{"RollbackDeployment", func(ctx context.Context, c gitlab.Client) error {
			_, e := c.RollbackDeployment(ctx, p, model.Deployment{DeployableJobID: 1})
			return e
		}, generic("rollback deployment")},
		{"ApproveMergeRequest", func(ctx context.Context, c gitlab.Client) error { return c.ApproveMergeRequest(ctx, p, 1) }, generic("approve merge request")},
		{"UnapproveMergeRequest", func(ctx context.Context, c gitlab.Client) error { return c.UnapproveMergeRequest(ctx, p, 1) }, generic("unapprove merge request")},
		{"MergeMergeRequest", func(ctx context.Context, c gitlab.Client) error {
			return c.MergeMergeRequest(ctx, p, 1, gitlab.MergeOptions{})
		}, withStatus(generic("merge merge request"), map[int]string{
			405: "not mergeable: branch cannot be merged",
		})},
		{"RebaseMergeRequest", func(ctx context.Context, c gitlab.Client) error { return c.RebaseMergeRequest(ctx, p, 1) }, generic("rebase merge request")},
		{"SetMergeRequestDraft", func(ctx context.Context, c gitlab.Client) error { return c.SetMergeRequestDraft(ctx, p, 1, true) }, generic("get merge request")},
		{"ApproveDeployment", func(ctx context.Context, c gitlab.Client) error { return c.ApproveDeployment(ctx, p, 1, true, "") }, generic("approve deployment")},
		{"RejectDeployment", func(ctx context.Context, c gitlab.Client) error { return c.ApproveDeployment(ctx, p, 1, false, "") }, generic("reject deployment")},
		{"StopEnvironment", func(ctx context.Context, c gitlab.Client) error { return c.StopEnvironment(ctx, p, 1) }, generic("stop environment")},
		{"PlaySchedule", func(ctx context.Context, c gitlab.Client) error { return c.PlaySchedule(ctx, p, 1) }, generic("play schedule")},
		{"SetScheduleActive", func(ctx context.Context, c gitlab.Client) error { return c.SetScheduleActive(ctx, p, 1, true) }, generic("update schedule")},
		{"SetRunnerPaused", func(ctx context.Context, c gitlab.Client) error { return c.SetRunnerPaused(ctx, 1, true) }, withStatus(generic("update runner"), map[int]string{
			403: "forbidden: needs maintainer role",
		})},
	}
	for _, w := range writes {
		for st := range generic("") {
			t.Run(w.name+"/"+strconv.Itoa(st), func(t *testing.T) {
				checkWriteError(t, w.call, st, w.want[st])
			})
		}
	}
}

// checkWriteError runs call against a server answering status st and checks
// the toast text is want and carries no URL.
func checkWriteError(t *testing.T, call func(context.Context, gitlab.Client) error, st int, want string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(st)
		if st == 400 || st == 422 {
			_, _ = rw.Write([]byte(`{"message":{"base":["Reference not found"]}}`))
		}
	}))
	t.Cleanup(srv.Close)
	c, err := gitlab.New(srv.URL, "glpat-secret", gitlab.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	got := ErrText(call(context.Background(), c))
	if strings.Contains(got, "http://") || strings.Contains(got, "https://") {
		t.Fatalf("text %q contains a URL", got)
	}
	if got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

func withStatus(m, over map[int]string) map[int]string {
	for k, v := range over {
		m[k] = v
	}
	return m
}

// generic is the wording for an op with no special cases.
func generic(op string) map[int]string {
	return map[int]string{
		403: "forbidden: insufficient permissions",
		405: "not allowed: " + op + " not allowed",
		400: op + ": Reference not found",
		422: op + ": Reference not found",
		500: op + ": Internal Server Error",
		409: "conflict: state changed, refresh and retry",
	}
}

func TestWriteErrorNetworkHasNoURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	c, err := gitlab.New(srv.URL, "glpat-secret", gitlab.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	_, e := c.CancelJob(context.Background(), "g/p", 1)
	got := ErrText(e)
	if e == nil || strings.Contains(got, "http://") || !strings.HasPrefix(got, "cancel job: ") {
		t.Fatalf("text = %q", got)
	}
}
