package gitlab

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testProject = "acme/shop/shop-api"

func serve(t *testing.T, body func() []byte, hook func(*http.Request, []byte)) Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if hook != nil {
			hook(r, b)
		}
		w.Header().Set("RateLimit-Limit", "2000")
		w.Header().Set("RateLimit-Remaining", "1873")
		w.Header().Set("RateLimit-Reset", "1764200000")
		_, _ = w.Write(body())
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-x", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func fixture(t *testing.T) func() []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/pipelines.json")
	if err != nil {
		t.Fatal(err)
	}
	return func() []byte { return b }
}

func TestListPipelinesParses(t *testing.T) {
	c := serve(t, fixture(t), nil)
	page, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ps := page.Items
	if len(ps) != 2 || ps[0].ID != 1428 || ps[1].ID != 1427 {
		t.Fatalf("ids %+v", ps)
	}
	p := ps[0]
	if p.Status != "running" || p.Author != "mert" || p.Stages[2].Status != "running" ||
		p.Duration != 252*time.Second || p.SHA != "a1f3c9e3" || len(p.Stages) != 4 {
		t.Fatalf("pipeline %+v", p)
	}
	if ps[1].Status != "failed" {
		t.Fatalf("pipeline %+v", ps[1])
	}
}

func TestListPipelinesSendsVariables(t *testing.T) {
	var got map[string]any
	c := serve(t, fixture(t), func(_ *http.Request, b []byte) { _ = json.Unmarshal(b, &got) })
	if _, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{}); err != nil {
		t.Fatal(err)
	}
	vars, _ := got["variables"].(map[string]any)
	if vars["p"] != testProject || vars["n"] != float64(20) {
		t.Fatalf("vars %v", vars)
	}
	if _, ok := vars["ref"]; ok {
		t.Fatalf("ref should be omitted: %v", vars)
	}
}

func TestListPipelinesStatusUppercase(t *testing.T) {
	var got map[string]any
	c := serve(t, fixture(t), func(_ *http.Request, b []byte) { _ = json.Unmarshal(b, &got) })
	_, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{Status: "waiting_for_resource", Ref: "main"})
	if err != nil {
		t.Fatal(err)
	}
	vars, _ := got["variables"].(map[string]any)
	if vars["st"] != "WAITING_FOR_RESOURCE" || vars["ref"] != "main" {
		t.Fatalf("vars %v", vars)
	}
}

func TestListPipelinesBearer(t *testing.T) {
	var auth, path string
	c := serve(t, fixture(t), func(r *http.Request, _ []byte) { auth = r.Header.Get("Authorization"); path = r.URL.Path })
	if _, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{}); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer glpat-x" || path != "/api/graphql" {
		t.Fatalf("auth %q path %q", auth, path)
	}
}

func TestGraphQLErrors(t *testing.T) {
	c := serve(t, func() []byte { return []byte(`{"errors":[{"message":"boom"}]}`) }, nil)
	_, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err %v", err)
	}
}

func TestProjectNotFound(t *testing.T) {
	c := serve(t, func() []byte { return []byte(`{"data":{"project":null}}`) }, nil)
	_, err := c.ListPipelines(context.Background(), "x/y", ListPipelinesOptions{})
	if err == nil || !strings.Contains(err.Error(), `project "x/y" not found or not accessible`) {
		t.Fatalf("err %v", err)
	}
}

func TestRateLimitExposed(t *testing.T) {
	c := serve(t, fixture(t), nil)
	if _, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := c.RateLimit().Remaining; got != 1873 {
		t.Fatalf("remaining %d", got)
	}
}

func TestRESTSingleRetryLayer(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-x", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CurrentUser(context.Background()); err == nil {
		t.Fatal("expected error")
	}
	if got := n.Load(); got != 3 {
		t.Fatalf("attempts %d, want 3", got)
	}
}

func TestNewRejectsBadBaseURL(t *testing.T) {
	for _, u := range []string{"gitlab.example.com", "ftp://x", "", "https://:"} {
		if _, err := New(u, "t"); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
}

func TestListPipelinesSendsAfter(t *testing.T) {
	var got map[string]any
	c := serve(t, fixture(t), func(_ *http.Request, b []byte) { _ = json.Unmarshal(b, &got) })
	if _, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{After: "abc"}); err != nil {
		t.Fatal(err)
	}
	vars, _ := got["variables"].(map[string]any)
	if vars["after"] != "abc" {
		t.Fatalf("vars %v", vars)
	}
}

func TestListPipelinesPageInfo(t *testing.T) {
	c := serve(t, func() []byte {
		return []byte(`{"data":{"project":{"pipelines":{"nodes":[],"pageInfo":{"endCursor":"abc","hasNextPage":true}}}}}`)
	}, nil)
	page, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Next != "abc" {
		t.Fatalf("next %q", page.Next)
	}
	last := serve(t, func() []byte {
		return []byte(`{"data":{"project":{"pipelines":{"nodes":[],"pageInfo":{"endCursor":"zzz","hasNextPage":false}}}}}`)
	}, nil)
	page, err = last.ListPipelines(context.Background(), testProject, ListPipelinesOptions{})
	if err != nil || page.Next != "" {
		t.Fatalf("next %q err %v", page.Next, err)
	}
}
