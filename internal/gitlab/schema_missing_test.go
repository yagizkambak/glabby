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

	"golang.org/x/time/rate"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// oldServer refuses introspection and answers like graphql-ruby when a query
// names a field in missing ("Type.field") or the type in noType. It records
// the queries that are not introspection.
type oldServer struct {
	t       *testing.T
	missing []string
	noType  string
	schema  string // the answer to a schema query
	queries []string
}

func (s *oldServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req gqlRequest
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	if strings.Contains(req.Query, "__type(") {
		_, _ = io.WriteString(w, s.schema)
		return
	}
	s.queries = append(s.queries, req.Query)
	var errs []string
	for _, m := range s.missing {
		typ, field, _ := strings.Cut(m, ".")
		if strings.Contains(req.Query, field) {
			errs = append(errs, `{"message":"Field '`+field+`' doesn't exist on type '`+typ+`' (Did you mean `+"`x`"+`?)"}`)
		}
	}
	if s.noType != "" && strings.Contains(req.Query, s.noType) {
		errs = append(errs, `{"message":"No such type `+s.noType+`, so it can't be a fragment condition"}`)
	}
	if len(errs) > 0 {
		_, _ = io.WriteString(w, `{"errors":[`+strings.Join(errs, ",")+`]}`)
		return
	}
	_, _ = io.WriteString(w, `{"data":{"project":{"mergeRequests":{"nodes":[]},"packages":{"nodes":[]},"containerRepositories":{"nodes":[]},"projectRunners":{"nodes":[]},"groupRunners":{"nodes":[]}},
		"package":{"id":"gid://gitlab/Packages::Package/1","name":"n","packageType":"GENERIC","project":{"id":"gid://gitlab/Project/1","fullPath":"g/p"}},
		"containerRepository":{"tags":{"nodes":[]}}}}`)
}

const refusedSchema = `{"errors":[{"message":"Field '__type' doesn't exist on type 'Query'"}]}`

// Every list with optional fields opens on a server that lacks them and refuses
// introspection (a self-managed CE answered approvalsRequired with an error):
// the missing fields are dropped in one more request, and stay dropped.
func TestListsDropFieldsTheServerLacks(t *testing.T) {
	ctx, scope := context.Background(), model.Scope{Path: "g/p"}
	e := func(_ any, err error) error { return err }
	mrs := func(c Client) error { return e(c.ListMergeRequests(ctx, "g/p", ListMergeRequestsOptions{})) }
	for name, tc := range map[string]struct {
		missing []string
		noType  string
		call    func(Client) error
	}{
		"mrs":      {[]string{"MergeRequest.approvalsRequired"}, "", mrs},
		"mrs, all": {missingAll("MergeRequest"), "", mrs},
		"runners":  {missingAll("CiRunner"), "", func(c Client) error { return e(c.ListRunners(ctx, "g/p")) }},
		"images":   {missingAll("Project"), "", func(c Client) error { return e(c.ListImageRepositories(ctx, scope, "", "")) }},
		"tags": {missingAll("ContainerRepositoryTag"), "", func(c Client) error {
			return e(c.ListImageTags(ctx, "gid://gitlab/ContainerRepository/1", ListTagsOptions{}))
		}},
		"packages":             {[]string{"Package.statusMessage", "Package.tags"}, "", func(c Client) error { return e(c.ListPackages(ctx, scope, ListPackagesOptions{})) }},
		"package":              {[]string{"PackageDetailsType.statusMessage", "PackageFile.fileSha256"}, "", func(c Client) error { return e(c.GetPackage(ctx, "gid://gitlab/Packages::Package/1")) }},
		"package, no metadata": {[]string{"PackageFile.fileMetadata"}, "", func(c Client) error { return e(c.GetPackage(ctx, "gid://gitlab/Packages::Package/1")) }},
		"package, no helm":     {nil, "HelmFileMetadata", func(c Client) error { return e(c.GetPackage(ctx, "gid://gitlab/Packages::Package/1")) }},
	} {
		t.Run(name, func(t *testing.T) {
			s := &oldServer{t: t, missing: tc.missing, noType: tc.noType, schema: refusedSchema}
			srv := httptest.NewServer(s)
			t.Cleanup(srv.Close)
			c := newTestClient(t, srv)
			for i, want := range []int{2, 3, 4} {
				if err := tc.call(c); err != nil {
					t.Fatalf("call %d: %v", i, err)
				}
				if len(s.queries) != want {
					t.Fatalf("call %d: %d queries, want %d", i, len(s.queries), want)
				}
			}
		})
	}
}

func missingAll(typ string) []string {
	var out []string
	for _, f := range optionalFields()[typ] {
		out = append(out, typ+"."+f)
	}
	return out
}

// A schema answer that claims a field the server does not have is corrected by
// the server's error.
func TestMissingFieldBeatsTheSchemaAnswer(t *testing.T) {
	s := &oldServer{t: t, missing: []string{"MergeRequest.approvalsRequired"}, schema: `{"data":{"__type":{"fields":[{"name":"approvalsRequired"},{"name":"approvedBy"}]}}}`}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	if _, err := newTestClient(t, srv).ListMergeRequests(context.Background(), "g/p", ListMergeRequestsOptions{}); err != nil || len(s.queries) != 2 {
		t.Fatalf("%d queries, err = %v", len(s.queries), err)
	}
	if !strings.Contains(s.queries[0], "approvalsRequired") || strings.Contains(s.queries[1], "approvalsRequired") || !strings.Contains(s.queries[1], "approvedBy") {
		t.Fatalf("queries:\n%s", strings.Join(s.queries, "\n----\n"))
	}
}

// Only the exact server texts about optional fields teach anything; every other
// error is returned after one request.
func TestOtherErrorsTeachNothing(t *testing.T) {
	for _, msg := range []string{
		"Field 'title' doesn't exist on type 'MergeRequest'",
		"Field 'approvalsRequired' doesn't exist on type 'Other'",
		"x Field 'approvalsRequired' doesn't exist on type 'MergeRequest'",
		"approvalsRequired: you don't have permission",
		"x No such type HelmFileMetadata, so it can't be a fragment condition",
		"No such type User, so it can't be a fragment condition",
		"Timeout on MergeRequest.approvalsRequired",
	} {
		requests := 0
		c := fastEnvClient(t, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "__type(") {
				_, _ = io.WriteString(w, refusedSchema)
				return
			}
			requests++
			_, _ = io.WriteString(w, `{"errors":[{"message":`+mustJSON(msg)+`}]}`)
		})
		_, err := c.ListMergeRequests(context.Background(), "g/p", ListMergeRequestsOptions{})
		if err == nil || requests != 1 || len(raw(c).missing) != 0 {
			t.Errorf("%q: %d requests, missing %v, err = %v", msg, requests, raw(c).missing, err)
		}
	}
}

// A server that keeps naming new fields gets one more request per call.
func TestMissingFieldsAreAskedOnceMorePerCall(t *testing.T) {
	requests, fields := 0, optionalFields()["MergeRequest"]
	c := fastEnvClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "__type(") {
			_, _ = io.WriteString(w, refusedSchema)
			return
		}
		f := fields[requests%len(fields)]
		requests++
		_, _ = io.WriteString(w, `{"errors":[{"message":"Field '`+f+`' doesn't exist on type 'MergeRequest'"}]}`)
	})
	if _, err := c.ListMergeRequests(context.Background(), "g/p", ListMergeRequestsOptions{}); err == nil || requests != 2 {
		t.Fatalf("%d requests, err = %v", requests, err)
	}
	for range 50 {
		_, _ = c.ListMergeRequests(context.Background(), "g/p", ListMergeRequestsOptions{})
	}
	if got := len(raw(c).missing); got != len(fields) {
		t.Fatalf("%d fields remembered, want %d", got, len(fields))
	}
	requests = 0
	if _, _ = c.ListMergeRequests(context.Background(), "g/p", ListMergeRequestsOptions{}); requests != 1 {
		t.Fatalf("a known missing field was asked again: %d requests, want 1", requests)
	}
}

// An answer about a field the query did not name teaches nothing: a runner
// list cannot hide the fields of merge requests.
func TestAnswersTeachOnlyAboutTheirOwnQuery(t *testing.T) {
	c := fastEnvClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "__type(") {
			_, _ = io.WriteString(w, refusedSchema)
			return
		}
		_, _ = io.WriteString(w, `{"errors":[{"message":"Field 'detailedMergeStatus' doesn't exist on type 'MergeRequest'"},{"message":"No such type HelmFileMetadata, so it can't be a fragment condition"},{"message":"Field 'managers' doesn't exist on type 'CiRunner'"}]}`)
	})
	_, _ = c.ListRunners(context.Background(), "g/p")
	if got := raw(c).missing; len(got) != 1 || !got[[2]string{"CiRunner", "managers"}] {
		t.Fatalf("learned %v, want only CiRunner.managers", got)
	}
	if selects("a { fileSha256 }", "file") || !selects("a{status}", "status") || selects("a { x_status }", "status") {
		t.Error("selects must match whole words")
	}
}

// Without publishedAt the tags are ordered by name in the same retry, and a
// later page is never asked again with a cursor of the other order.
func TestTagsRetryChangesTheOrderToo(t *testing.T) {
	var sorts []string
	c := fastEnvClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		switch {
		case strings.Contains(req.Query, "__type("):
			_, _ = io.WriteString(w, refusedSchema)
		case strings.Contains(req.Query, "publishedAt"):
			sorts = append(sorts, req.Variables["sort"].(string))
			_, _ = io.WriteString(w, `{"errors":[{"message":"Field 'publishedAt' doesn't exist on type 'ContainerRepositoryTag'"}]}`)
		default:
			sorts = append(sorts, req.Variables["sort"].(string))
			_, _ = io.WriteString(w, `{"data":{"containerRepository":{"tags":{"nodes":[]}}}}`)
		}
	})
	const id = "gid://gitlab/ContainerRepository/1"
	if _, err := c.ListImageTags(context.Background(), id, ListTagsOptions{After: "CUR"}); err == nil || len(sorts) != 1 {
		t.Fatalf("page 2: sorts %v, err %v; want the error after one request", sorts, err)
	}
	if _, err := c.ListImageTags(context.Background(), id, ListTagsOptions{}); err != nil || len(sorts) != 3 || sorts[1] != sortPublished || sorts[2] != sortByName {
		t.Fatalf("page 1: sorts %v, err %v", sorts, err)
	}
}

// The runner pages share one query: a schema answer that cannot be cached is
// asked for once per call, not once per page.
func TestRunnerPagesShareOneQuery(t *testing.T) {
	schema, pages := 0, 0
	c := fastEnvClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "__type(") {
			schema++
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		pages++
		more := `"pageInfo":{"hasNextPage":` + strings.ToLower(mustJSON(pages < 5)) + `,"endCursor":"c` + mustJSON(pages) + `"}`
		_, _ = io.WriteString(w, `{"data":{"project":{"projectRunners":{`+more+`,"nodes":[]},"groupRunners":{"nodes":[]}}}}`)
	})
	if _, err := c.ListRunners(context.Background(), "g/p"); err != nil || pages != 5 || schema != 1 {
		t.Fatalf("%d pages, %d schema requests, err = %v", pages, schema, err)
	}
}

// A list that lost approvalsRequired shows the needed approvals as unknown (-1),
// not as none.
func TestMissingApprovalsAreUnknownAfterTheRetry(t *testing.T) {
	c := fastEnvClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(string(body), "__type("):
			_, _ = io.WriteString(w, refusedSchema)
		case strings.Contains(string(body), "approvalsRequired"):
			_, _ = io.WriteString(w, `{"errors":[{"message":"Field 'approvalsRequired' doesn't exist on type 'MergeRequest'"}]}`)
		default:
			_, _ = io.WriteString(w, mrWithoutApprovalsRequired)
		}
	})
	page, err := c.ListMergeRequests(context.Background(), "g/p", ListMergeRequestsOptions{})
	if err != nil || len(page.Items) != 1 || page.Items[0].ApprovalsNeeded != -1 || page.Items[0].ApprovalsGiven != 2 {
		t.Fatalf("%+v, err = %v", page.Items, err)
	}
}

// Two requests that fail on the same field at the same time both succeed: the
// second does not lose its retry because the first learned the field.
func TestConcurrentListsBothRetry(t *testing.T) {
	var mu sync.Mutex
	failed, both := 0, make(chan struct{})
	c := fastEnvClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(string(body), "__type("):
			_, _ = io.WriteString(w, refusedSchema)
		case strings.Contains(string(body), "approvalsRequired"):
			mu.Lock()
			if failed++; failed == 2 {
				close(both)
			}
			mu.Unlock()
			<-both
			_, _ = io.WriteString(w, `{"errors":[{"message":"Field 'approvalsRequired' doesn't exist on type 'MergeRequest'"}]}`)
		default:
			_, _ = io.WriteString(w, mrWithoutApprovalsRequired)
		}
	})
	raw(c).transport.Limiter = rate.NewLimiter(rate.Inf, 0)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.ListMergeRequests(context.Background(), "g/p", ListMergeRequestsOptions{}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

// Both server texts are matched from their start.
func TestMissingTextsAreAnchored(t *testing.T) {
	const query = "... on HelmFileMetadata { channel } approvalsRequired"
	for msg, want := range map[string]int{
		"No such type HelmFileMetadata, so it can't be a fragment condition":           1,
		"x No such type HelmFileMetadata, so it can't be a fragment condition":         0,
		"Field 'approvalsRequired' doesn't exist on type 'MergeRequest'":               1,
		"title: Field 'approvalsRequired' doesn't exist on type 'MergeRequest'":        0,
		"\nNo such type HelmFileMetadata, so it can't be a fragment condition":         0,
		"Field 'approvalsRequired' doesn't exist on type 'MergeRequest' (Did you ...)": 1,
	} {
		c := &client{}
		learned := c.learnMissing(query, &GraphQLError{Messages: []string{msg}})
		if learned != (want > 0) || len(c.missing) != want {
			t.Errorf("%q: learned %v, %v", msg, learned, c.missing)
		}
	}
}
