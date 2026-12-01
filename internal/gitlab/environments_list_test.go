package gitlab

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// gitlabEnvServer answers the environments query the way gitlab.com does: the
// fields that are limited to one parent per request, and statuses outside
// supported, fail the whole query. It records the queries.
type gitlabEnvServer struct {
	mu        sync.Mutex
	queries   []string
	supported string
	errText   string // when set, every query fails with it
}

func (s *gitlabEnvServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/graphql" {
		_, _ = io.WriteString(w, "[]")
		return
	}
	var req gqlRequest
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries = append(s.queries, req.Query)
	fail := func(m string) { _, _ = io.WriteString(w, `{"errors":[{"message":`+mustJSON(m)+`}]}`) }
	for _, limited := range []string{"deployments", "approvals"} {
		if strings.Contains(req.Query, limited) {
			fail(`"` + limited + `" field can be requested only for 1 Environment(s) at a time.`)
			return
		}
	}
	var fields []string
	for _, st := range []string{"CREATED", "RUNNING", "SUCCESS", "FAILED", "CANCELED", "SKIPPED", "BLOCKED"} {
		if !strings.Contains(req.Query, "lastDeployment(status: "+st+")") {
			continue
		}
		if !strings.Contains(s.supported, st) {
			fail(`"` + strings.ToLower(st) + `" status is not supported.`)
			return
		}
		fields = append(fields, `"`+strings.ToLower(st)+`":{"id":"gid://gitlab/Deployment/1","iid":"1","status":"`+st+`","createdAt":"2026-12-01T00:00:00Z"}`)
	}
	if s.errText != "" {
		fail(s.errText)
		return
	}
	one := `{"id":"gid://gitlab/Environment/1","name":"a","tier":"OTHER","state":"AVAILABLE",` + strings.Join(fields, ",") + `}`
	_, _ = io.WriteString(w, `{"data":{"project":{"environments":{"pageInfo":{"hasNextPage":false},"nodes":[`+one+`,`+one+`]}}}}`)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

const gitlabComStatuses = "CREATED RUNNING SUCCESS FAILED CANCELED BLOCKED"

func envServer(t *testing.T, s *gitlabEnvServer) Client {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return newTestClient(t, srv)
}

// Two environments: the list query of v0.8.0 and v0.9.0 fails here, as it did
// on every server.
func TestListEnvironmentsWithTwoEnvironments(t *testing.T) {
	s := &gitlabEnvServer{supported: gitlabComStatuses}
	envs, err := envServer(t, s).ListEnvironments(context.Background(), testProject)
	if err != nil || len(envs) != 2 || envs[1].Last == nil {
		t.Fatalf("envs = %+v, err = %v", envs, err)
	}
	if len(s.queries) != 1 {
		t.Fatalf("%d queries, want 1", len(s.queries))
	}
	for _, st := range strings.Fields(gitlabComStatuses) {
		if !strings.Contains(s.queries[0], "lastDeployment(status: "+st+")") {
			t.Errorf("status %s is not asked", st)
		}
	}
}

// A server that refuses a status still gives the last success, and is asked for
// the full query again only after envFallbackTTL.
func TestListEnvironmentsFallsBackToTheLastSuccess(t *testing.T) {
	s := &gitlabEnvServer{supported: "SUCCESS FAILED"}
	c := envServer(t, s)
	now := time.Now()
	raw(c).now = func() time.Time { return now }
	for i, want := range []int{2, 3, 4} {
		envs, err := c.ListEnvironments(context.Background(), testProject)
		if err != nil || len(envs) != 2 || envs[0].Last == nil || envs[0].Last.Status != "success" {
			t.Fatalf("call %d: envs = %+v, err = %v", i, envs, err)
		}
		if len(s.queries) != want {
			t.Fatalf("call %d: %d queries, want %d", i, len(s.queries), want)
		}
	}
	s.supported = gitlabComStatuses
	now = now.Add(envFallbackTTL)
	if _, err := c.ListEnvironments(context.Background(), testProject); err != nil || len(s.queries) != 5 || !strings.Contains(s.queries[4], "BLOCKED") {
		t.Fatalf("after the TTL: %d queries, err = %v", len(s.queries), err)
	}
}

// Any other error is returned after one request: the smaller answer would hide
// a blocked or failed deployment. It is not remembered.
func TestListEnvironmentsOtherErrorsDoNotFallBack(t *testing.T) {
	for _, msg := range []string{"Internal server error", "Timeout on validation of query", "the status is not supported. Sorry"} {
		s := &gitlabEnvServer{supported: gitlabComStatuses, errText: msg}
		c := envServer(t, s)
		if _, err := c.ListEnvironments(context.Background(), testProject); err == nil || !strings.Contains(err.Error(), msg) || len(s.queries) != 1 {
			t.Fatalf("%q: err = %v, %d queries", msg, err, len(s.queries))
		}
		s.errText = ""
		if _, err := c.ListEnvironments(context.Background(), testProject); err != nil || !strings.Contains(s.queries[len(s.queries)-1], "BLOCKED") {
			t.Fatalf("%q was remembered (err %v)", msg, err)
		}
	}
}

// The refusal of one project does not shorten the answer of another.
func TestEnvironmentFallbackIsPerProject(t *testing.T) {
	s := &gitlabEnvServer{supported: "SUCCESS"}
	c := envServer(t, s)
	if _, err := c.ListEnvironments(context.Background(), "a/a"); err != nil {
		t.Fatal(err)
	}
	s.supported = gitlabComStatuses
	if _, err := c.ListEnvironments(context.Background(), "b/b"); err != nil || !strings.Contains(s.queries[len(s.queries)-1], "BLOCKED") {
		t.Fatalf("b/b got the short query (err %v)", err)
	}
	if _, err := c.ListEnvironments(context.Background(), "a/a"); err != nil || strings.Contains(s.queries[len(s.queries)-1], "BLOCKED") {
		t.Fatalf("a/a got the full query again (err %v)", err)
	}
}

func TestStatusesRefused(t *testing.T) {
	for msg, want := range map[string]bool{
		`"skipped" status is not supported.`:                                                                      true,
		"Query has complexity of 260, which exceeds max complexity of 250":                                        true,
		"Argument 'status' on Field 'blocked' has an invalid value (BLOCKED). Expected type 'DeploymentStatus!'.": true,
		"Internal server error": false,
		"DeploymentStatus":      false,
	} {
		if got := statusesRefused(&GraphQLError{Messages: []string{"other", msg}}); got != want {
			t.Errorf("%q: %v, want %v", msg, got, want)
		}
	}
	if statusesRefused(nil) || statusesRefused(&HTTPError{StatusCode: 500, Message: "status is not supported."}) {
		t.Error("only a GraphQL error is a refusal")
	}
}

func TestNewestDeployment(t *testing.T) {
	d := func(id, at string) *envDeploymentNode {
		return &envDeploymentNode{ID: "gid://gitlab/Deployment/" + id, CreatedAt: at}
	}
	const early, late = "2026-11-30T10:00:00Z", "2026-12-01T10:00:00Z"
	for name, tc := range map[string]struct {
		n    environmentNode
		want string
	}{
		"none":              {environmentNode{}, ""},
		"only one":          {environmentNode{Failed: d("3", early)}, "3"},
		"blocked is newer":  {environmentNode{Success: d("1", early), Blocked: d("2", late)}, "2"},
		"success is newer":  {environmentNode{Success: d("9", late), Blocked: d("2", early)}, "9"},
		"created is newer":  {environmentNode{Created: d("5", late), Running: d("4", early)}, "5"},
		"canceled is newer": {environmentNode{Canceled: d("6", late), Running: d("4", early)}, "6"},
		"same time, by id":  {environmentNode{Success: d("9", late), Failed: d("10", late)}, "10"},
		"no time, by id":    {environmentNode{Running: d("1", ""), Success: d("2", "")}, "2"},
	} {
		got := ""
		if n := tc.n.newest(); n != nil {
			got = strings.TrimPrefix(n.ID, "gid://gitlab/Deployment/")
		}
		if got != tc.want {
			t.Errorf("%s: newest = %q, want %q", name, got, tc.want)
		}
	}
}

// Only the server's own GraphQL answer starts the smaller query.
func TestListEnvironmentsDoesNotRetryAnHTTPError(t *testing.T) {
	requests := 0
	c := fastEnvClient(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusBadGateway)
	})
	if _, err := c.ListEnvironments(context.Background(), testProject); err == nil || requests != 1 {
		t.Fatalf("%d requests, err = %v; want 1 and an error", requests, err)
	}
}

func fastEnvClient(t *testing.T, h http.HandlerFunc) Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return newTestClient(t, srv)
}
