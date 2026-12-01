package gitlab

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// envFixtures loads the environments GraphQL and protected_environments REST fixtures.
func envFixtures(t *testing.T) (envJSON, protJSON []byte) {
	t.Helper()
	envJSON, err := os.ReadFile("testdata/environments.json")
	if err != nil {
		t.Fatal(err)
	}
	protJSON, err = os.ReadFile("testdata/protected_environments.json")
	if err != nil {
		t.Fatal(err)
	}
	return envJSON, protJSON
}

// envClient returns a client against a server that serves envJSON for GraphQL
// (counting calls in gql when non-nil) and delegates protected_environments to prot.
func envClient(t *testing.T, envJSON []byte, gql *atomic.Int32, prot http.HandlerFunc) Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/graphql":
			if gql != nil {
				gql.Add(1)
			}
			_, _ = w.Write(envJSON)
		case strings.HasSuffix(r.URL.EscapedPath(), "/protected_environments"):
			prot(w, r)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-x", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestListEnvironments(t *testing.T) {
	envJSON, protJSON := envFixtures(t)
	var protCalls atomic.Int32
	c := envClient(t, envJSON, nil, func(w http.ResponseWriter, _ *http.Request) {
		protCalls.Add(1)
		_, _ = w.Write(protJSON)
	})
	envs, err := c.ListEnvironments(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	if protCalls.Load() != 1 {
		t.Fatalf("protected_environments calls = %d, want 1", protCalls.Load())
	}
	if len(envs) != 3 {
		t.Fatalf("len %d, want 3", len(envs))
	}
	checkProductionEnv(t, envs[0])
	checkStagingEnv(t, envs[1])
	review := envs[2]
	if review.State != "stopped" || review.Last != nil {
		t.Fatalf("review env: %+v", review)
	}
}

func checkProductionEnv(t *testing.T, prod model.Environment) {
	t.Helper()
	if prod.ID != 101 || prod.Name != "production" || prod.Tier != "production" || prod.State != "available" {
		t.Fatalf("prod env: %+v", prod)
	}
	if prod.ApprovalsNeeded != 2 || len(prod.ApproverGroups) != 2 ||
		prod.ApproverGroups[0] != "Maintainers" || prod.ApproverGroups[1] != "Release Managers" {
		t.Fatalf("prod approvals: needed=%d groups=%v", prod.ApprovalsNeeded, prod.ApproverGroups)
	}
	if prod.Last == nil || prod.Last.ID != 8120 || prod.Last.IID != 812 || prod.Last.Status != "blocked" ||
		prod.Last.Ref != "main" || prod.Last.SHA != "2099cddd" || prod.Last.User != "aylin" ||
		prod.Last.DeployableJobID != 14306840045 || prod.Last.PipelineID != 3473302222 {
		t.Fatalf("prod last deployment: %+v", prod.Last)
	}
}

func checkStagingEnv(t *testing.T, staging model.Environment) {
	t.Helper()
	if staging.Last == nil || staging.Last.ID != 7001 || staging.Last.Status != "success" || staging.Last.User != "bob" {
		t.Fatalf("staging last deployment: %+v", staging.Last)
	}
	if staging.ApprovalsNeeded != 0 || len(staging.ApproverGroups) != 0 {
		t.Fatalf("staging should have no approval rules: %+v", staging)
	}
}

// Verify 403 and 404 on protected_environments degrade gracefully to no approval rules.
func TestListEnvironmentsProtectedUnavailableDegrades(t *testing.T) {
	envJSON, _ := envFixtures(t)
	for _, code := range []int{http.StatusForbidden, http.StatusNotFound} {
		c := envClient(t, envJSON, nil, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"message":"forbidden or not found"}`))
		})
		got, err := c.ListEnvironments(context.Background(), testProject)
		if err != nil {
			t.Fatalf("status %d should not fail ListEnvironments: %v", code, err)
		}
		if len(got) != 3 || got[0].ApprovalsNeeded != 0 || len(got[0].ApproverGroups) != 0 {
			t.Fatalf("status %d unexpected approvals: %+v", code, got[0])
		}
	}
}

func TestListDeployments(t *testing.T) {
	depJSON, err := os.ReadFile("testdata/deployments.json")
	if err != nil {
		t.Fatal(err)
	}

	var gotPath string
	var gotQuery map[string][]string
	c := traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		gotQuery = r.URL.Query()
		_, _ = w.Write(depJSON)
	})

	deps, err := c.ListDeployments(context.Background(), testProject, "production", 5)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(gotPath, "/projects/acme%2Fshop%2Fshop-api/deployments") {
		t.Fatalf("path %q", gotPath)
	}
	if gotQuery["environment"][0] != "production" || gotQuery["order_by"][0] != "created_at" ||
		gotQuery["sort"][0] != "desc" || gotQuery["per_page"][0] != "5" {
		t.Fatalf("query %v", gotQuery)
	}
	if len(deps) != 2 {
		t.Fatalf("len %d, want 2", len(deps))
	}

	first := deps[0]
	wantCreated := time.Date(2026, 11, 28, 9, 10, 0, 0, time.UTC)
	if first.ID != 8120 || first.IID != 812 || first.Status != "blocked" ||
		first.Ref != "main" || first.SHA != "2099cddd" || first.User != "aylin" ||
		!first.CreatedAt.Equal(wantCreated) ||
		first.DeployableJobID != 14306840045 || first.PipelineID != 3473302222 || first.ApprovalsGiven != 1 {
		t.Fatalf("first deployment: %+v", first)
	}
	if deps[1].ApprovalsGiven != 2 || deps[1].Status != "success" {
		t.Fatalf("second deployment: %+v", deps[1])
	}
}

func TestProtectedEnvironmentsCached(t *testing.T) {
	envJSON, protJSON := envFixtures(t)
	var gqlCalls, protCalls atomic.Int32
	c := envClient(t, envJSON, &gqlCalls, func(w http.ResponseWriter, _ *http.Request) {
		protCalls.Add(1)
		_, _ = w.Write(protJSON)
	})
	cl := raw(c)

	var clockMu sync.Mutex
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	cl.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	ctx := context.Background()
	listTwiceExpectingRules(t, c)
	if gqlCalls.Load() != 2 {
		t.Fatalf("graphql calls = %d, want 2", gqlCalls.Load())
	}
	if protCalls.Load() != 1 {
		t.Fatalf("protected_environments calls = %d, want 1", protCalls.Load())
	}

	// Just before the 5-minute TTL expires, the cache still serves the rules.
	advance(5*time.Minute - time.Second)
	if _, err := c.ListEnvironments(ctx, testProject); err != nil {
		t.Fatal(err)
	}
	if protCalls.Load() != 1 {
		t.Fatalf("protected_environments calls before TTL = %d, want 1", protCalls.Load())
	}

	// Once the 5-minute TTL expires, the next call fetches again.
	advance(2 * time.Second)
	envs, err := c.ListEnvironments(ctx, testProject)
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 3 || envs[0].ApprovalsNeeded != 2 {
		t.Fatalf("after TTL unexpected envs: %+v", envs)
	}
	if protCalls.Load() != 2 {
		t.Fatalf("protected_environments calls after TTL = %d, want 2", protCalls.Load())
	}

	// Cache is keyed per project.
	if _, err := c.ListEnvironments(ctx, "other/project"); err != nil {
		t.Fatal(err)
	}
	if protCalls.Load() != 3 {
		t.Fatalf("protected_environments calls for second project = %d, want 3", protCalls.Load())
	}
}

func listTwiceExpectingRules(t *testing.T, c Client) {
	t.Helper()
	for i := range 2 {
		envs, err := c.ListEnvironments(context.Background(), testProject)
		if err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
		if len(envs) != 3 || envs[0].ApprovalsNeeded != 2 || len(envs[0].ApproverGroups) != 2 {
			t.Fatalf("call %d unexpected envs: %+v", i+1, envs)
		}
	}
}

// Graceful 403/404 (no approval rules) is also cached for the TTL.
func TestProtectedEnvironmentsForbiddenCached(t *testing.T) {
	envJSON, _ := envFixtures(t)
	var forbiddenCalls atomic.Int32
	c := envClient(t, envJSON, nil, func(w http.ResponseWriter, _ *http.Request) {
		forbiddenCalls.Add(1)
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"forbidden"}`))
	})
	for range 2 {
		got, err := c.ListEnvironments(context.Background(), testProject)
		if err != nil {
			t.Fatalf("403 ListEnvironments: %v", err)
		}
		if len(got) != 3 || got[0].ApprovalsNeeded != 0 {
			t.Fatalf("403 unexpected envs: %+v", got)
		}
	}
	if forbiddenCalls.Load() != 1 {
		t.Fatalf("403 protected_environments calls = %d, want 1", forbiddenCalls.Load())
	}
}

func TestProtectedEnvironmentsConcurrentCallersShareOneRequest(t *testing.T) {
	envJSON, protJSON := envFixtures(t)
	var gqlCalls, protCalls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var enterOnce sync.Once
	c := envClient(t, envJSON, &gqlCalls, func(w http.ResponseWriter, _ *http.Request) {
		if protCalls.Add(1) == 1 {
			enterOnce.Do(func() { close(entered) })
			<-release
		}
		_, _ = w.Write(protJSON)
	})
	cl := raw(c)

	const callers = 8
	var wg sync.WaitGroup
	listAsync := func(label string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			envs, err := c.ListEnvironments(context.Background(), testProject)
			if err != nil || len(envs) != 3 || envs[0].ApprovalsNeeded != 2 {
				t.Errorf("%s ListEnvironments = (%v, %v)", label, envs, err)
			}
		}()
	}
	listAsync("leader")

	<-entered

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cl.protectedEnvironmentRules(cancelledCtx, testProject); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled waiter err = %v, want context.Canceled", err)
	}

	for range callers - 1 {
		listAsync("waiter")
	}

	for gqlCalls.Load() < callers {
		runtime.Gosched()
	}
	close(release)
	wg.Wait()

	if protCalls.Load() != 1 {
		t.Fatalf("protected_environments calls = %d, want 1", protCalls.Load())
	}
}

func TestProtectedEnvironmentsErrorNotCached(t *testing.T) {
	envJSON, protJSON := envFixtures(t)
	var gqlCalls, protCalls atomic.Int32
	c := envClient(t, envJSON, &gqlCalls, func(w http.ResponseWriter, _ *http.Request) {
		if protCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"message":"unavailable"}`))
			return
		}
		_, _ = w.Write(protJSON)
	})
	ctx := context.Background()

	if _, err := c.ListEnvironments(ctx, testProject); err == nil {
		t.Fatal("first call succeeded, want error on HTTP 503")
	}
	if protCalls.Load() != 1 {
		t.Fatalf("protected_environments calls after error = %d, want 1", protCalls.Load())
	}

	envs, err := c.ListEnvironments(ctx, testProject)
	if err != nil {
		t.Fatalf("second call failed: %v", err)
	}
	if len(envs) != 3 || envs[0].ApprovalsNeeded != 2 {
		t.Fatalf("second call envs = %+v", envs)
	}
	if protCalls.Load() != 2 {
		t.Fatalf("protected_environments calls after retry = %d, want 2", protCalls.Load())
	}

	// Successful retry is now cached.
	if _, err := c.ListEnvironments(ctx, testProject); err != nil {
		t.Fatalf("third call failed: %v", err)
	}
	if protCalls.Load() != 2 {
		t.Fatalf("protected_environments calls after cached success = %d, want 2", protCalls.Load())
	}
	if gqlCalls.Load() != 3 {
		t.Fatalf("graphql calls = %d, want 3", gqlCalls.Load())
	}
}

func TestProtectedEnvironmentsCachedSliceNotAliased(t *testing.T) {
	envJSON, err := os.ReadFile("testdata/environments.json")
	if err != nil {
		t.Fatal(err)
	}
	protJSON, err := os.ReadFile("testdata/protected_environments.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/graphql" {
			_, _ = w.Write(envJSON)
			return
		}
		_, _ = w.Write(protJSON)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-x", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := c.ListEnvironments(ctx, testProject)
	if err != nil || len(first[0].ApproverGroups) != 2 {
		t.Fatalf("first = (%+v, %v)", first, err)
	}
	want := first[0].ApproverGroups[0]
	first[0].ApproverGroups[0] = "mutated"
	second, err := c.ListEnvironments(ctx, testProject)
	if err != nil {
		t.Fatal(err)
	}
	if got := second[0].ApproverGroups[0]; got != want {
		t.Fatalf("cached approver group = %q, want %q (slice aliased)", got, want)
	}
}

func TestProtectedEnvironmentsCancelledLeaderLiveWaiterRetries(t *testing.T) {
	envJSON, err := os.ReadFile("testdata/environments.json")
	if err != nil {
		t.Fatal(err)
	}
	protJSON, err := os.ReadFile("testdata/protected_environments.json")
	if err != nil {
		t.Fatal(err)
	}
	var protCalls atomic.Int32
	entered := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/graphql" {
			_, _ = w.Write(envJSON)
			return
		}
		if protCalls.Add(1) == 1 {
			close(entered)
			<-r.Context().Done() // hold until the leader gives up
			return
		}
		_, _ = w.Write(protJSON)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-x", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	cl := raw(c)

	leaderCtx, cancel := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() {
		_, err := cl.protectedEnvironmentRules(leaderCtx, testProject)
		leaderDone <- err
	}()
	<-entered

	type result struct {
		rules map[string]protectedEnvRule
		err   error
	}
	waiterDone := make(chan result, 1)
	go func() {
		r, err := cl.protectedEnvironmentRules(context.Background(), testProject)
		waiterDone <- result{r, err}
	}()
	// Wait until the waiter has joined the in-flight call.
	for {
		cl.protEnvMu.Lock()
		_, running := cl.protEnvFlight[testProject]
		cl.protEnvMu.Unlock()
		if running {
			break
		}
		runtime.Gosched()
	}
	time.Sleep(50 * time.Millisecond)
	cancel()

	if err := <-leaderDone; err == nil {
		t.Fatal("leader should fail after cancel")
	}
	res := <-waiterDone
	if res.err != nil || len(res.rules) == 0 {
		t.Fatalf("waiter = (%v, %v), want rules and no error", res.rules, res.err)
	}
	if got := protCalls.Load(); got != 2 {
		t.Fatalf("protected_environments calls = %d, want 2", got)
	}
}
