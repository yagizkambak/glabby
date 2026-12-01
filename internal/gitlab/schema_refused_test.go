package gitlab

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

// wholeSchema is the shape of gitlab.com's answer to an unnamed __type query:
// more members than the limits allow.
func wholeSchema() string {
	field := `{"name":"f","description":"d","args":[],"type":{"kind":"SCALAR","name":"Int"}},`
	typ := `{"name":"T","fields":[` + strings.Repeat(field, 100) + strings.TrimSuffix(field, ",") + `]},`
	return `{"data":{"__schema":{"types":[` + strings.Repeat(typ, 500) + strings.TrimSuffix(typ, ",") + `]}}}`
}

// A server that refuses introspection (a body over the JSON or byte limits, or no __type
// field) is asked once per schemaRetry, however many types a list needs, and
// the list still works with its full query.
func TestRefusedIntrospectionIsAskedOncePerRetry(t *testing.T) {
	answers := map[string]string{
		"whole schema": wholeSchema(),
		"over 16 MiB":  strings.Repeat(" ", ratelimit.MaxBodyBytes+1),
		"no __type":    `{"errors":[{"message":"Field '__type' doesn't exist on type 'Query'"}]}`,
	}
	ctx, scope := context.Background(), model.Scope{Path: "g/p"}
	lists := map[string]func(Client) error{
		"mrs": func(c Client) error {
			_, err := c.ListMergeRequests(ctx, "g/p", ListMergeRequestsOptions{})
			return err
		},
		"runners":  func(c Client) error { _, err := c.ListRunners(ctx, "g/p"); return err },
		"images":   func(c Client) error { _, err := c.ListImageRepositories(ctx, scope, "", ""); return err },
		"packages": func(c Client) error { _, err := c.ListPackages(ctx, scope, ListPackagesOptions{}); return err },
		"package":  func(c Client) error { _, err := c.GetPackage(ctx, "gid://gitlab/Packages::Package/1"); return err },
	}
	for name, answer := range answers {
		for list, call := range lists {
			t.Run(name+"/"+list, func(t *testing.T) { checkAskedOnce(t, answer, list, call) })
		}
	}
}

func checkAskedOnce(t *testing.T, answer, list string, call func(Client) error) {
	t.Helper()
	var asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		if !strings.Contains(req.Query, "__type(") {
			_, _ = io.WriteString(w, `{"data":{"project":{"mergeRequests":{"nodes":[]},"packages":{"nodes":[]},"runners":{"nodes":[]},"containerRepositories":{"nodes":[]}},"package":null}}`)
			return
		}
		asked.Add(1)
		if req.OperationName != "schemaFields" || !strings.HasPrefix(req.Query, "query schemaFields") {
			t.Errorf("operationName %q, query %.40q: gitlab.com sends its whole schema unless both name the operation", req.OperationName, req.Query)
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	c := newTestClient(t, srv)
	now := time.Now()
	raw(c).now = func() time.Time { return now }
	for round := int64(1); round <= 2; round++ {
		for range 5 {
			if err := call(c); err != nil && list != "package" {
				t.Fatal(err)
			}
		}
		if got := asked.Load(); got != round {
			t.Fatalf("round %d: introspection asked %d times, want %d", round, got, round)
		}
		now = now.Add(schemaRetry + time.Second)
	}
}

// One bad alias is not a refusal: the batch is not cached, and each type is
// asked on its own.
func TestOneBadAliasIsNotARefusal(t *testing.T) {
	for msg, want := range map[string]bool{
		"Field '__type' doesn't exist on type 'Query'": true,
		"Cannot query field x near '__type'":           false,
		"Query has complexity of 300":                  false,
	} {
		if got := introspectionRefused(&GraphQLError{Messages: []string{"other", msg}}); got != want {
			t.Errorf("%q: refused = %v, want %v", msg, got, want)
		}
	}
	if introspectionRefused(io.ErrUnexpectedEOF) || !introspectionRefused(&hopError{err: errTooManyItems}) {
		t.Error("only a limit error or a missing __type is a refusal")
	}
}
