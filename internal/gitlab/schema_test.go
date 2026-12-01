package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ceSchema is a MergeRequest type as GitLab CE reports it: no approvalsRequired.
const ceSchema = `{"data":{"__type":{"fields":[{"name":"iid"},{"name":"title"},{"name":"approvedBy"},{"name":"detailedMergeStatus"}]}}}`

func TestListMergeRequestsOmitsFieldsMissingFromSchema(t *testing.T) {
	raw, err := os.ReadFile("testdata/mergerequests.json")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var introspections int
	var mrQueries []string
	next := []byte(nil)
	c := serve(t, func() []byte {
		mu.Lock()
		defer mu.Unlock()
		return next
	}, func(_ *http.Request, body []byte) {
		var req struct{ Query string }
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(req.Query, "__type") {
			introspections++
			next = []byte(ceSchema)
			return
		}
		mrQueries = append(mrQueries, req.Query)
		next = raw
	})

	for range 2 {
		if _, err := c.ListMergeRequests(context.Background(), testProject, ListMergeRequestsOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if introspections != 1 {
		t.Fatalf("introspections = %d, want 1 (cached per client)", introspections)
	}
	for _, q := range mrQueries {
		if strings.Contains(q, "approvalsRequired") {
			t.Fatalf("query selects approvalsRequired, which the server does not have:\n%s", q)
		}
		if !strings.Contains(q, "approvedBy") || !strings.Contains(q, "detailedMergeStatus") {
			t.Fatalf("query dropped fields the server has:\n%s", q)
		}
	}
}

func TestListMergeRequestsKeepsFieldsWhenIntrospectionFails(t *testing.T) {
	raw, err := os.ReadFile("testdata/mergerequests.json")
	if err != nil {
		t.Fatal(err)
	}
	c, query := serveMRWithSchema(t, `{"errors":[{"message":"introspection disabled"}]}`, string(raw))

	page, err := c.ListMergeRequests(context.Background(), testProject, ListMergeRequestsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*query, "approvalsRequired") {
		t.Fatalf("with introspection unavailable the full query is expected:\n%s", *query)
	}
	if page.Items[0].ApprovalsNeeded != 2 {
		t.Fatalf("ApprovalsNeeded = %d, want 2", page.Items[0].ApprovalsNeeded)
	}
}

// serveMRWithSchema answers introspection with schemaBody and the MR query
// with mrBody, and records the last MR query.
func serveMRWithSchema(t *testing.T, schemaBody, mrBody string) (Client, *string) {
	t.Helper()
	var mu sync.Mutex
	var mrQuery string
	var next []byte
	c := serve(t, func() []byte {
		mu.Lock()
		defer mu.Unlock()
		return next
	}, func(_ *http.Request, body []byte) {
		var req struct{ Query string }
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(req.Query, "__type") {
			next = []byte(schemaBody)
			return
		}
		mrQuery = req.Query
		next = []byte(mrBody)
	})
	return c, &mrQuery
}

// introspectionServer answers every request with answer() and counts
// introspection queries.
func introspectionServer(t *testing.T, answer func(n int32) (int, string)) (*client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		code, body := answer(n.Add(1))
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-x", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return raw(c), &n
}

func TestTypeFieldsDefinitiveFailureIsCachedThenRetried(t *testing.T) {
	c, n := introspectionServer(t, func(int32) (int, string) {
		return 200, `{"errors":[{"message":"introspection disabled"}]}`
	})
	now := time.Now()
	c.now = func() time.Time { return now }
	ctx := context.Background()

	for range 2 {
		if _, ok := c.typeFields(ctx, "MergeRequest"); ok {
			t.Fatal("ok = true, want false")
		}
	}
	if n.Load() != 1 {
		t.Fatalf("introspections = %d, want 1", n.Load())
	}
	now = now.Add(schemaRetry + time.Second)
	c.typeFields(ctx, "MergeRequest")
	if n.Load() != 2 {
		t.Fatalf("introspections after retry window = %d, want 2", n.Load())
	}
}

func TestTypeFieldsDoesNotCacheTransientFailures(t *testing.T) {
	c, n := introspectionServer(t, func(int32) (int, string) { return 503, `{}` })
	ctx := context.Background()
	c.typeFields(ctx, "MergeRequest")
	c.typeFields(ctx, "MergeRequest")
	if n.Load() != 2 {
		t.Fatalf("introspections after HTTP 503 = %d, want 2 (not cached)", n.Load())
	}
}

func TestTypeFieldsDoesNotCacheCancelledContext(t *testing.T) {
	c, n := introspectionServer(t, func(int32) (int, string) { return 200, ceSchema })
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := c.typeFields(cancelled, "MergeRequest"); ok {
		t.Fatal("ok = true with a cancelled context")
	}
	fields, ok := c.typeFields(context.Background(), "MergeRequest")
	if !ok || fields["approvalsRequired"] || !fields["approvedBy"] {
		t.Fatalf("fields = %v ok = %v, want the CE schema", fields, ok)
	}
	if n.Load() != 1 {
		t.Fatalf("server introspections = %d, want 1 (the second call must reach the server)", n.Load())
	}
}

func TestTypeFieldsConcurrentCallersShareOneRequest(t *testing.T) {
	release := make(chan struct{})
	c, n := introspectionServer(t, func(int32) (int, string) {
		<-release
		return 200, ceSchema
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := c.typeFields(context.Background(), "MergeRequest"); !ok {
				t.Error("ok = false")
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("introspections = %d, want 1", n.Load())
	}
}

func TestTypeFieldsWaiterHonoursOwnContext(t *testing.T) {
	release := make(chan struct{})
	c, _ := introspectionServer(t, func(int32) (int, string) {
		<-release
		return 200, ceSchema
	})
	go c.typeFields(context.Background(), "MergeRequest")
	time.Sleep(50 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, ok := c.typeFields(ctx, "MergeRequest"); ok {
		t.Fatal("waiter returned ok after its context expired")
	}
	close(release)
}

func TestDefinitiveSchemaErrorUsesTypedGraphQLError(t *testing.T) {
	liveCtx := context.Background()
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"typed GraphQLError", liveCtx, &GraphQLError{Messages: []string{"introspection disabled"}}, true},
		{"wrapped GraphQLError", liveCtx, fmt.Errorf("wrap: %w", &GraphQLError{Messages: []string{"disabled"}}), true},
		{"string error with graphql prefix is not definitive", liveCtx, errors.New("graphql: fake prefix"), false},
		{"HTTPError is transient", liveCtx, &HTTPError{StatusCode: http.StatusServiceUnavailable, Op: "graphql"}, false},
		{"invalid response error is transient", liveCtx, fmt.Errorf("graphql: invalid response: %w", io.ErrUnexpectedEOF), false},
		{"cancelled context is not definitive", cancelledCtx, &GraphQLError{Messages: []string{"introspection disabled"}}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := definitiveSchemaError(tc.ctx, tc.err); got != tc.want {
				t.Fatalf("definitiveSchemaError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
