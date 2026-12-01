package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

func traceClient(t *testing.T, h http.HandlerFunc) Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-secret", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestJobTraceRange206(t *testing.T) {
	var rng, path string
	c := traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		rng, path = r.Header.Get("Range"), r.URL.EscapedPath()
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("world"))
	})
	data, next, err := c.JobTrace(context.Background(), testProject, 42, 6)
	if err != nil || string(data) != "world" || next != 11 {
		t.Fatalf("%q %d %v", data, next, err)
	}
	if rng != "bytes=6-" || !strings.HasSuffix(path, "/projects/acme%2Fshop%2Fshop-api/jobs/42/trace") {
		t.Fatalf("range %q path %q", rng, path)
	}
}

func TestJobTrace200Slices(t *testing.T) {
	c := traceClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hello world")) })
	data, next, err := c.JobTrace(context.Background(), testProject, 1, 6)
	if err != nil || string(data) != "world" || next != 11 {
		t.Fatalf("%q %d %v", data, next, err)
	}
	data, next, err = c.JobTrace(context.Background(), testProject, 1, 99)
	if err != nil || len(data) != 0 || next != 11 {
		t.Fatalf("past end: %q %d %v", data, next, err)
	}
	data, next, err = c.JobTrace(context.Background(), testProject, 1, 0)
	if err != nil || string(data) != "hello world" || next != 11 {
		t.Fatalf("%q %d %v", data, next, err)
	}
}

type trackingReadCloser struct {
	readCalled bool
	closed     bool
}

func (r *trackingReadCloser) Read([]byte) (int, error) {
	r.readCalled = true
	return 0, io.EOF
}

func (r *trackingReadCloser) Close() error {
	r.closed = true
	return nil
}

func TestJobTrace200AtOrPastMaxBodySkipsRead(t *testing.T) {
	for _, off := range []int64{maxTraceBody, maxTraceBody + 1024} {
		body := &trackingReadCloser{}
		hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        make(http.Header),
				Body:          body,
				ContentLength: -1,
			}, nil
		})}
		c, err := New("https://gitlab.example.com", traceSecret, WithHTTPClient(hc))
		if err != nil {
			t.Fatal(err)
		}
		data, next, err := c.JobTrace(context.Background(), testProject, 1, off)
		if !errors.Is(err, ErrTraceCapped) || len(data) != 0 || next != off {
			t.Fatalf("offset %d: data=%q next=%d err=%v", off, data, next, err)
		}
		if body.readCalled {
			t.Fatalf("offset %d: expected resp.Body not to be read", off)
		}
		if !body.closed {
			t.Fatalf("offset %d: expected resp.Body to be closed", off)
		}
	}
}

func TestJobTrace200ContentLengthAtOrBelowOffsetSkipsRead(t *testing.T) {
	for _, off := range []int64{100, 150} {
		body := &trackingReadCloser{}
		hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: 100,
				Header:        make(http.Header),
				Body:          body,
			}, nil
		})}
		c, err := New("https://gitlab.example.com", traceSecret, WithHTTPClient(hc))
		if err != nil {
			t.Fatal(err)
		}
		data, next, err := c.JobTrace(context.Background(), testProject, 1, off)
		if err != nil || len(data) != 0 || next != 100 {
			t.Fatalf("offset %d: data=%q next=%d err=%v", off, data, next, err)
		}
		if body.readCalled {
			t.Fatalf("offset %d: expected resp.Body not to be read when ContentLength <= offset", off)
		}
		if !body.closed {
			t.Fatalf("offset %d: expected resp.Body to be closed", off)
		}
	}
}

func TestJobTrace200ChunkedSlicesAndPastEnd(t *testing.T) {
	c := traceClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush() // forces chunked transfer encoding (ContentLength == -1)
		}
		_, _ = w.Write([]byte("hello world"))
	})
	data, next, err := c.JobTrace(context.Background(), testProject, 1, 6)
	if err != nil || string(data) != "world" || next != 11 {
		t.Fatalf("slice: %q %d %v", data, next, err)
	}
	data, next, err = c.JobTrace(context.Background(), testProject, 1, 99)
	if err != nil || len(data) != 0 || next != 11 {
		t.Fatalf("past end: %q %d %v", data, next, err)
	}
}

func TestJobTrace416(t *testing.T) {
	c := traceClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusRequestedRangeNotSatisfiable) })
	data, next, err := c.JobTrace(context.Background(), testProject, 1, 11)
	if err != nil || data != nil || next != 11 {
		t.Fatalf("%q %d %v", data, next, err)
	}
}

func TestJobTraceErrorHasNoToken(t *testing.T) {
	c := traceClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	_, _, err := c.JobTrace(context.Background(), testProject, 1, 0)
	if err == nil || StatusCode(err) != 403 || strings.Contains(err.Error(), "glpat-secret") {
		t.Fatalf("%v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type errReadCloser struct{ err error }

func (e errReadCloser) Read([]byte) (int, error) { return 0, e.err }
func (e errReadCloser) Close() error             { return nil }

const traceSecret = "glpat-fake-trace-token" //nolint:gosec // fake token

func TestJobTraceRequestFailureWrapsCause(t *testing.T) {
	cause := errors.New("dial tcp refused")
	hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, cause
	})}
	c, err := New("https://gitlab.example.com", traceSecret, WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.JobTrace(context.Background(), testProject, 1, 0)
	if !errors.Is(err, cause) {
		t.Fatalf("expected wrapped cause %v, got %v", cause, err)
	}
	if strings.Contains(err.Error(), traceSecret) {
		t.Fatal("token leaked in request error")
	}
}

func TestJobTraceBodyReadFailureWrapsCause(t *testing.T) {
	cause := errors.New("stream reset")
	hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.ReadCloser(errReadCloser{err: cause}),
		}, nil
	})}
	c, err := New("https://gitlab.example.com", traceSecret, WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.JobTrace(context.Background(), testProject, 1, 0)
	if !errors.Is(err, cause) {
		t.Fatalf("expected wrapped cause %v, got %v", cause, err)
	}
	if strings.Contains(err.Error(), traceSecret) {
		t.Fatal("token leaked in read error")
	}
}

func TestJobTraceBuildFailureWrapsURLError(t *testing.T) {
	c, err := New("https://gitlab.example.com", traceSecret)
	if err != nil {
		t.Fatal(err)
	}
	raw(c).baseURL = "https://gitlab.example.com/\x7f"
	_, _, err = c.JobTrace(context.Background(), testProject, 1, 0)
	var ue *url.Error
	if !errors.As(err, &ue) {
		t.Fatalf("expected wrapped *url.Error, got %v", err)
	}
	if strings.Contains(err.Error(), traceSecret) {
		t.Fatal("token leaked in build error")
	}
}

func TestGetJob(t *testing.T) {
	c := traceClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":42,"name":"unit","stage":"test","status":"running","duration":12.5,
			"runner":{"id":1,"description":"shared-1"},"pipeline":{"id":999,"iid":17,"project_id":1}}`))
	})
	j, err := c.GetJob(context.Background(), testProject, 42)
	if err != nil {
		t.Fatal(err)
	}
	if j.ID != 42 || j.Name != "unit" || j.Stage != "test" || j.Status != "running" ||
		j.Runner != "shared-1" || j.PipelineIID != 17 || j.Duration != 12500*time.Millisecond {
		t.Fatalf("%+v", j)
	}
}

// TestListProjectJobsByStatus verifies GraphQL filtering by statuses and field decoding.
func TestListProjectJobsByStatus(t *testing.T) {
	raw, err := os.ReadFile("testdata/project_jobs.json")
	if err != nil {
		t.Fatal(err)
	}

	var got map[string]any
	c := serve(t, func() []byte { return raw }, func(_ *http.Request, b []byte) {
		_ = json.Unmarshal(b, &got)
	})

	jobs, err := c.ListProjectJobs(context.Background(), testProject, []model.Status{model.StatusFailed, model.StatusRunning}, 50)
	if err != nil {
		t.Fatal(err)
	}

	vars, _ := got["variables"].(map[string]any)
	if vars["p"] != testProject || vars["first"] != float64(50) {
		t.Fatalf("vars: %v", vars)
	}
	statuses, ok := vars["statuses"].([]any)
	if !ok || len(statuses) != 2 || statuses[0] != "FAILED" || statuses[1] != "RUNNING" {
		t.Fatalf("statuses: %v", vars["statuses"])
	}

	if len(jobs) != 3 {
		t.Fatalf("len %d, want 3", len(jobs))
	}
	j0 := jobs[0]
	wantCreated := time.Date(2026, 11, 27, 20, 43, 9, 0, time.UTC)
	wantStarted := time.Date(2026, 11, 27, 20, 44, 6, 0, time.UTC)
	if j0.ID != 13506398555 || j0.Name != "lint" || j0.Stage != "test" || j0.Status != model.StatusFailed ||
		j0.Duration != 32*time.Second || !j0.StartedAt.Equal(wantStarted) || !j0.CreatedAt.Equal(wantCreated) ||
		j0.AllowFailure || j0.Runner != "Acme | Docker Runner" ||
		j0.PipelineIID != 97 || j0.Ref != "refs/merge-requests/38/head" ||
		j0.FailureMessage != "There has been a runner system failure, please try again" ||
		j0.FailureReason != "runner_system_failure" {
		t.Fatalf("job 0: %+v", j0)
	}
	if j0.QueuedDuration < 56*time.Second || j0.QueuedDuration > 57*time.Second {
		t.Fatalf("queuedDuration: %v", j0.QueuedDuration)
	}

	j1 := jobs[1]
	if j1.ID != 15164075605 || !j1.AllowFailure || !j1.Retryable || j1.FailureMessage != "" || j1.FailureReason != "script_failure" || j1.PipelineIID != 96 {
		t.Fatalf("job 1: %+v", j1)
	}
}

// TestListProjectJobsDefaults verifies empty statuses are omitted and the limit defaults to 100.
func TestListProjectJobsDefaults(t *testing.T) {
	raw, err := os.ReadFile("testdata/project_jobs.json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	c := serve(t, func() []byte { return raw }, func(_ *http.Request, b []byte) {
		_ = json.Unmarshal(b, &got)
	})
	if _, err := c.ListProjectJobs(context.Background(), testProject, nil, 0); err != nil {
		t.Fatal(err)
	}
	vars, _ := got["variables"].(map[string]any)
	if vars["first"] != float64(100) {
		t.Fatalf("default first=%v, want 100", vars["first"])
	}
	if _, exists := vars["statuses"]; exists {
		t.Fatalf("empty statuses should be omitted: %v", vars)
	}
}

// TestListProjectJobsManualConfirm verifies detailedStatus.action.confirmationMessage reaches ManualConfirm.
func TestListProjectJobsManualConfirm(t *testing.T) {
	raw, err := os.ReadFile("testdata/project_jobs.json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	c := serve(t, func() []byte { return raw }, func(_ *http.Request, b []byte) { _ = json.Unmarshal(b, &got) })
	jobs, err := c.ListProjectJobs(context.Background(), testProject, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if q, _ := got["query"].(string); !strings.Contains(q, "confirmationMessage") {
		t.Fatalf("query lacks confirmationMessage: %s", q)
	}
	if jobs[2].ManualConfirm != "Deploy to prod?" || !jobs[2].Playable {
		t.Fatalf("manual job: %+v", jobs[2])
	}
	if jobs[0].ManualConfirm != "" {
		t.Fatalf("lint ManualConfirm = %q", jobs[0].ManualConfirm)
	}
}

// TestListProjectJobsFailureReason verifies FailureReason is the reason code, not a copy of failureMessage.
func TestListProjectJobsFailureReason(t *testing.T) {
	raw, err := os.ReadFile("testdata/project_jobs.json")
	if err != nil {
		t.Fatal(err)
	}
	c := serve(t, func() []byte { return raw }, nil)
	jobs, err := c.ListProjectJobs(context.Background(), testProject, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	j := jobs[0]
	if j.FailureMessage == j.FailureReason || j.FailureReason != "runner_system_failure" {
		t.Fatalf("message %q reason %q", j.FailureMessage, j.FailureReason)
	}
	if jobs[1].FailureReason != "script_failure" {
		t.Fatalf("failed job without message, want script_failure: reason %q", jobs[1].FailureReason)
	}
	for _, tc := range []struct {
		status model.Status
		msg    *string
		want   string
	}{
		{model.StatusFailed, strPtr("No runners support the requirements to run this job."), "runner_unsupported"},
		{model.StatusFailed, nil, "script_failure"},
		{model.StatusSuccess, nil, ""},
		{model.StatusFailed, strPtr("something new"), ""},
		{model.StatusFailed, strPtr("The Job Router failed to run this job. No available executors matching requirements: gpu=true"), "job_router_failure"},
		{model.StatusFailed, strPtr(`This job could not be executed because it would create an environment with an invalid parameter. <a href="/help/ci/environments/_index.md#x">How do I fix it?</a>`), "environment_creation_failure"},
	} {
		if got := failureReasonFor(tc.status, tc.msg); got != tc.want {
			t.Errorf("failureReasonFor(%s, %v) = %q, want %q", tc.status, tc.msg, got, tc.want)
		}
	}
}

func strPtr(s string) *string { return &s }

func TestListProjectJobsFailureMessageDropsHelpLink(t *testing.T) {
	raw, err := os.ReadFile("testdata/project_jobs.json")
	if err != nil {
		t.Fatal(err)
	}
	const msg = `"There has been a runner system failure, please try again"`
	if !bytes.Contains(raw, []byte(msg)) {
		t.Fatal("fixture changed: runner system failure message not found")
	}
	raw = bytes.Replace(raw, []byte(msg), []byte(`"There has been a runner system failure, please try again <a href=\"/help/ci/runners/index.md\">How do I fix it?</a>"`), 1)
	c := serve(t, func() []byte { return raw }, nil)
	jobs, err := c.ListProjectJobs(context.Background(), testProject, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := jobs[0].FailureMessage; got != "There has been a runner system failure, please try again" {
		t.Fatalf("FailureMessage = %q", got)
	}
	if got := jobs[0].FailureReason; got != "runner_system_failure" {
		t.Fatalf("FailureReason = %q", got)
	}
}

func TestJobTrace200LongerThanLimitReportsCap(t *testing.T) {
	big := bytes.Repeat([]byte("x"), maxTraceBody+10)
	c := traceClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(big) })
	data, next, err := c.JobTrace(context.Background(), testProject, 1, 0)
	if !errors.Is(err, ErrTraceCapped) || len(data) != maxTraceBody || next != maxTraceBody {
		t.Fatalf("len=%d next=%d err=%v", len(data), next, err)
	}
}

func TestJobTrace200ExactlyLimitIsNotCapped(t *testing.T) {
	exact := bytes.Repeat([]byte("x"), maxTraceBody)
	c := traceClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(exact)))
		_, _ = w.Write(exact)
	})
	data, next, err := c.JobTrace(context.Background(), testProject, 1, 0)
	if err != nil || len(data) != maxTraceBody || next != maxTraceBody {
		t.Fatalf("len=%d next=%d err=%v", len(data), next, err)
	}
	// The second poll, at the end of a complete log, is not a cap either.
	data, next, err = c.JobTrace(context.Background(), testProject, 1, next)
	if err != nil || len(data) != 0 || next != maxTraceBody {
		t.Fatalf("second poll: len=%d next=%d err=%v", len(data), next, err)
	}
}

func TestJobTrace206LargeReadIsNotCapped(t *testing.T) {
	big := bytes.Repeat([]byte("x"), maxTraceBody+10)
	c := traceClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(big)
	})
	if _, _, err := c.JobTrace(context.Background(), testProject, 1, 5); err != nil {
		t.Fatalf("a Range-capable server continues at the next offset: %v", err)
	}
}
