package gitlab

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

func TestRESTUsesBearer(t *testing.T) {
	var auth, private string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, private = r.Header.Get("Authorization"), r.Header.Get("PRIVATE-TOKEN")
		_, _ = w.Write([]byte(`{"id":1,"username":"u","name":"U"}`))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok-1", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CurrentUser(context.Background()); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer tok-1" || private != "" {
		t.Fatalf("Authorization %q, PRIVATE-TOKEN %q", auth, private)
	}
}

func TestTokenScopesOAuthFallback(t *testing.T) {
	for _, first := range []int{http.StatusUnauthorized, http.StatusNotFound} {
		var paths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			switch r.URL.Path {
			case "/api/v4/personal_access_tokens/self":
				w.WriteHeader(first)
				_, _ = w.Write([]byte(`{"message":"nope"}`))
			case "/oauth/token/info":
				if r.Header.Get("Authorization") != "Bearer oa-1" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = w.Write([]byte(`{"scope":["api","read_user"]}`))
			default:
				w.WriteHeader(http.StatusTeapot)
			}
		}))
		c, err := New(srv.URL, "oa-1", WithHTTPClient(srv.Client()))
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.TokenScopes(context.Background())
		srv.Close()
		if err != nil || !slices.Equal(got, []string{"api", "read_user"}) {
			t.Fatalf("first=%d scopes %v err %v", first, got, err)
		}
		if len(paths) != 2 {
			t.Fatalf("paths %v", paths)
		}
	}
}

func TestTokenScopes401AfterFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	c, _ := New(srv.URL, "bad", WithHTTPClient(srv.Client()))
	_, err := c.TokenScopes(context.Background())
	if StatusCode(err) != http.StatusUnauthorized {
		t.Fatalf("status %d, err %v", StatusCode(err), err)
	}
}

func TestGraphQLHTTPErrorCarriesStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errors":[{"message":"slow down"}]}`))
	}))
	t.Cleanup(srv.Close)
	c, _ := New(srv.URL, "t", WithHTTPClient(srv.Client()))
	_, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{})
	if StatusCode(err) != http.StatusTooManyRequests {
		t.Fatalf("status %d, err %v", StatusCode(err), err)
	}
}

func TestGraphQLHTTPErrorKeepsMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"errors":[{"message":"boom"}]}`))
	}))
	t.Cleanup(srv.Close)
	c, _ := New(srv.URL, "t", WithHTTPClient(srv.Client()))
	_, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{})
	if StatusCode(err) != 500 || err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("status %d, err %v", StatusCode(err), err)
	}
}

func TestTokenScopesOAuthFallbackOn400(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/personal_access_tokens/self":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"400 Bad request - This endpoint requires token type to be a personal access token"}`))
		case "/oauth/token/info":
			_, _ = w.Write([]byte(`{"scope":["openid","profile","read_user","write_repository","api"]}`))
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "oa-1", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.TokenScopes(context.Background())
	if err != nil || !slices.Contains(got, "api") {
		t.Fatalf("scopes %v err %v", got, err)
	}
}

func TestWithHistoryRecordsRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":1,"username":"u","name":"U"}`))
	}))
	t.Cleanup(srv.Close)
	h := &ratelimit.History{}
	c, err := New(srv.URL, "tok-1", WithHTTPClient(srv.Client()), WithHistory(h))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CurrentUser(context.Background()); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, n := range h.Minutes() {
		total += n
	}
	if total != 1 {
		t.Fatalf("recorded %d requests, want 1", total)
	}
}

const (
	tokA = "glpat-expired-secret-A"
	tokB = "glpat-fresh-secret-B"
)

func TestClientRefreshedTokenRetriesRESTAndGraphQL(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+tokB {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
			return
		}
		switch r.URL.Path {
		case "/api/v4/user":
			_, _ = w.Write([]byte(`{"id":7,"username":"alice","name":"Alice"}`))
		case "/api/graphql":
			_, _ = w.Write([]byte(`{"data":{"project":{"pipelines":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	var resolveCalls atomic.Int32
	resolver := func() (string, error) {
		resolveCalls.Add(1)
		return tokB, nil
	}

	c, err := New(srv.URL, tokA, WithHTTPClient(srv.Client()), WithTokenRefresher(resolver))
	if err != nil {
		t.Fatal(err)
	}

	// First call (GraphQL POST with body) hits 401 with tokA, refreshes to tokB, retries once and succeeds.
	if _, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{}); err != nil {
		t.Fatalf("ListPipelines after refresh failed: %v", err)
	}
	if resolveCalls.Load() != 1 {
		t.Fatalf("resolver calls = %d, want 1", resolveCalls.Load())
	}
	if calls.Load() != 2 {
		t.Fatalf("server calls = %d, want 2 (initial 401 + 1 retry)", calls.Load())
	}

	// Subsequent REST call must use tokB directly without hitting 401 again.
	u, err := c.CurrentUser(context.Background())
	if err != nil {
		t.Fatalf("CurrentUser failed: %v", err)
	}
	if u.Username != "alice" {
		t.Fatalf("username = %q, want alice", u.Username)
	}
	if calls.Load() != 3 || resolveCalls.Load() != 1 {
		t.Fatalf("expected direct success with tokB: server=%d resolver=%d", calls.Load(), resolveCalls.Load())
	}
}

func TestClientRefreshReplaysJSONBodyOn401(t *testing.T) {
	var mu sync.Mutex
	var sawBodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		sawBodies = append(sawBodies, string(raw))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+tokB {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"id":42,"paused":true}`))
	}))
	t.Cleanup(srv.Close)

	c, err := New(srv.URL, tokA, WithHTTPClient(srv.Client()), WithTokenRefresher(func() (string, error) {
		return tokB, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetRunnerPaused(context.Background(), 42, true); err != nil {
		t.Fatalf("SetRunnerPaused failed after refresh: %v", err)
	}
	mu.Lock()
	bodies := append([]string(nil), sawBodies...)
	mu.Unlock()
	if len(bodies) != 2 || !strings.Contains(bodies[1], `"paused":true`) {
		t.Fatalf("expected JSON body replayed on retry, got %q", bodies)
	}
}

func TestClientRefreshRetriesJobTrace(t *testing.T) {
	var mu sync.Mutex
	var gotRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+tokB {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		gotRange = r.Header.Get("Range")
		mu.Unlock()
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("hello"))
	}))
	t.Cleanup(srv.Close)

	c, err := New(srv.URL, tokA, WithHTTPClient(srv.Client()), WithTokenRefresher(func() (string, error) {
		return tokB, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	data, next, err := c.JobTrace(context.Background(), testProject, 99, 10)
	mu.Lock()
	rng := gotRange
	mu.Unlock()
	if err != nil || string(data) != "hello" || next != 15 || rng != "bytes=10-" {
		t.Fatalf("JobTrace = (%q, %d, %v) range=%q", data, next, err, rng)
	}
}

func TestClientCrossOriginRedirectDoesNotLeakTokenOrRefresh(t *testing.T) {
	var otherHits atomic.Int32
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		if r.Header.Get("Authorization") != "" {
			otherHits.Add(100)
		}
		_, _ = w.Write([]byte("hello"))
	}))
	t.Cleanup(otherSrv.Close)

	gitlabSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherSrv.URL+"/artifact", http.StatusFound)
	}))
	t.Cleanup(gitlabSrv.Close)

	var resolveCalls atomic.Int32
	c, err := New(gitlabSrv.URL, tokA, WithHTTPClient(gitlabSrv.Client()), WithTokenRefresher(func() (string, error) {
		resolveCalls.Add(1)
		return tokB, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.JobTrace(context.Background(), testProject, 1, 0)
	// A trace is a download: the redirect is followed (object storage), but
	// the token stays behind and no refresh is triggered.
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if n := otherHits.Load(); n != 1 {
		t.Fatalf("storage hits = %d (>=100 means the token leaked)", n)
	}
	if resolveCalls.Load() != 0 {
		t.Fatalf("cross-origin 401 triggered %d refreshes, want 0", resolveCalls.Load())
	}
}

func TestClientUnchangedTokenSkipsRetryOn401(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
	}))
	t.Cleanup(srv.Close)

	var resolveCalls atomic.Int32
	c, err := New(srv.URL, tokA, WithHTTPClient(srv.Client()), WithTokenRefresher(func() (string, error) {
		resolveCalls.Add(1)
		return tokA, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CurrentUser(context.Background())
	if StatusCode(err) != http.StatusUnauthorized {
		t.Fatalf("StatusCode = %d, want 401 (err=%v)", StatusCode(err), err)
	}
	if calls.Load() != 1 || resolveCalls.Load() != 1 {
		t.Fatalf("no-change case must not retry: server=%d resolver=%d", calls.Load(), resolveCalls.Load())
	}
	if strings.Contains(err.Error(), tokA) {
		t.Fatal("token leaked in 401 error")
	}
}

func TestClientResolverErrorSkipsRetryOn401(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	c, err := New(srv.URL, tokA, WithHTTPClient(srv.Client()), WithTokenRefresher(func() (string, error) {
		return "", errors.New("glab config unreadable")
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CurrentUser(context.Background())
	if StatusCode(err) != http.StatusUnauthorized {
		t.Fatalf("StatusCode = %d, want 401 (err=%v)", StatusCode(err), err)
	}
	if calls.Load() != 1 {
		t.Fatalf("server calls = %d, want 1", calls.Load())
	}
}

func TestClientRetriesAtMostOnceOn401(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	var resolveCalls atomic.Int32
	c, err := New(srv.URL, tokA, WithHTTPClient(srv.Client()), WithTokenRefresher(func() (string, error) {
		resolveCalls.Add(1)
		return tokB, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CurrentUser(context.Background())
	if StatusCode(err) != http.StatusUnauthorized {
		t.Fatalf("StatusCode = %d, want 401 (err=%v)", StatusCode(err), err)
	}
	if calls.Load() != 2 || resolveCalls.Load() != 1 {
		t.Fatalf("server=%d resolver=%d, want 2 and 1", calls.Load(), resolveCalls.Load())
	}
}

func TestClientConcurrent401sRefreshOnce(t *testing.T) {
	const workers = 6
	var arrived atomic.Int32
	allHit401 := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+tokB {
			if arrived.Add(1) == workers {
				close(allHit401)
			}
			<-allHit401
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"id":1,"username":"bob","name":"Bob"}`))
	}))
	t.Cleanup(srv.Close)

	var resolveCalls atomic.Int32
	c, err := New(srv.URL, tokA, WithHTTPClient(srv.Client()), WithTokenRefresher(func() (string, error) {
		resolveCalls.Add(1)
		return tokB, nil
	}))
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, err := c.CurrentUser(context.Background())
			if err != nil {
				errs <- err
				return
			}
			if u.Username != "bob" {
				errs <- errors.New("wrong username")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent worker failed: %v", err)
	}
	if resolveCalls.Load() != 1 {
		t.Fatalf("expected single refresh across concurrent 401s, got %d", resolveCalls.Load())
	}
}

func TestGraphQLErrorsOn200AreTyped(t *testing.T) {
	c := serve(t, func() []byte {
		return []byte(`{"errors":[{"message":"first boom"},{"message":"second boom"}]}`)
	}, nil)
	_, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{})
	if err == nil {
		t.Fatal("expected error")
	}
	var gqlErr *GraphQLError
	if !errors.As(err, &gqlErr) {
		t.Fatalf("expected *GraphQLError, got %T: %v", err, err)
	}
	wantMsgs := []string{"first boom", "second boom"}
	if !slices.Equal(gqlErr.Messages, wantMsgs) {
		t.Fatalf("Messages = %v, want %v", gqlErr.Messages, wantMsgs)
	}
	if got, want := err.Error(), "graphql: first boom; second boom"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestGraphQLNon200IsHTTPErrorNotGraphQLError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"errors":[{"message":"boom"}]}`))
	}))
	t.Cleanup(srv.Close)
	c, _ := New(srv.URL, "t", WithHTTPClient(srv.Client()))
	_, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{})
	var gqlErr *GraphQLError
	if errors.As(err, &gqlErr) {
		t.Fatalf("non-200 should not be *GraphQLError: %v", err)
	}
	if StatusCode(err) != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", StatusCode(err))
	}
}

func TestGraphQLInvalidJSONIsNotGraphQLError(t *testing.T) {
	c := serve(t, func() []byte { return []byte(`not-json`) }, nil)
	_, err := c.ListPipelines(context.Background(), testProject, ListPipelinesOptions{})
	if err == nil {
		t.Fatal("expected error")
	}
	var gqlErr *GraphQLError
	if errors.As(err, &gqlErr) {
		t.Fatalf("invalid JSON should not be *GraphQLError: %v", err)
	}
}

func TestProjectNotFoundIsErrNotFound(t *testing.T) {
	nullProject := []byte(`{"data":{"project":null}}`)
	nullPipeline := []byte(`{"data":{"project":{"pipeline":null}}}`)

	cases := []struct {
		name     string
		body     []byte
		call     func(Client) error
		wantText string
	}{
		{
			name: "ListPipelines",
			body: nullProject,
			call: func(c Client) error {
				_, err := c.ListPipelines(context.Background(), "x/y", ListPipelinesOptions{})
				return err
			},
			wantText: `project "x/y" not found or not accessible`,
		},
		{
			name: "GetPipelineGraph missing project",
			body: nullProject,
			call: func(c Client) error {
				_, err := c.GetPipelineGraph(context.Background(), "x/y", 1)
				return err
			},
			wantText: `project "x/y" not found or not accessible`,
		},
		{
			name: "GetPipelineGraph missing pipeline",
			body: nullPipeline,
			call: func(c Client) error {
				_, err := c.GetPipelineGraph(context.Background(), "x/y", 999)
				return err
			},
			wantText: "pipeline !999 not found",
		},
		{
			name: "ListMergeRequests",
			body: nullProject,
			call: func(c Client) error {
				_, err := c.ListMergeRequests(context.Background(), "x/y", ListMergeRequestsOptions{})
				return err
			},
			wantText: `project "x/y" not found or not accessible`,
		},
		{
			name: "ListProjectJobs",
			body: nullProject,
			call: func(c Client) error {
				_, err := c.ListProjectJobs(context.Background(), "x/y", nil, 0)
				return err
			},
			wantText: `project "x/y" not found or not accessible`,
		},
		{
			name: "ListSchedules",
			body: nullProject,
			call: func(c Client) error {
				_, err := c.ListSchedules(context.Background(), "x/y")
				return err
			},
			wantText: `project "x/y" not found or not accessible`,
		},
		{
			name: "ListEnvironments",
			body: nullProject,
			call: func(c Client) error {
				_, err := c.ListEnvironments(context.Background(), "x/y")
				return err
			},
			wantText: `project "x/y" not found or not accessible`,
		},
		{
			name: "PipelineInputs",
			body: nullProject,
			call: func(c Client) error {
				_, err := c.PipelineInputs(context.Background(), "x/y", "main")
				return err
			},
			wantText: `project "x/y" not found or not accessible`,
		},
		{
			name: "ListRunners",
			body: nullProject,
			call: func(c Client) error {
				_, err := c.ListRunners(context.Background(), "x/y")
				return err
			},
			wantText: `list runners: project "x/y" not found`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := serve(t, func() []byte { return tc.body }, nil)
			err := tc.call(c)
			if err == nil {
				t.Fatal("expected error")
			}
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("errors.Is(%v, ErrNotFound) = false, want true", err)
			}
			if err.Error() != tc.wantText {
				t.Fatalf("err.Error() = %q, want %q", err.Error(), tc.wantText)
			}
		})
	}
}

func TestNewRawRequestSetsUserAgentAndDefersAuth(t *testing.T) {
	c, err := New("https://gitlab.example.com", "glpat-secret")
	if err != nil {
		t.Fatal(err)
	}
	req, err := raw(c).newRawRequest(context.Background(), http.MethodGet, "https://gitlab.example.com/api/graphql", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := req.Header.Get("User-Agent"), app.Name+"/"+app.Version; got != want {
		t.Fatalf("User-Agent = %q, want %q", got, want)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization = %q, want empty (set by authTransport)", got)
	}
}
