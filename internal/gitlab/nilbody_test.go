package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// qnode is one field of a GraphQL selection.
type qnode struct {
	key      string
	children []*qnode
}

var qtoken = regexp.MustCompile(`\.\.\.|[A-Za-z_][A-Za-z0-9_]*|[{}():]|@[A-Za-z_]+`)

// selParser reads the field tree of a query: aliases honoured, inline
// fragments merged into their parent, arguments and directives skipped.
type selParser struct {
	toks []string
	pos  int
}

func parseSelection(q string) *qnode {
	p := &selParser{toks: qtoken.FindAllString(q, -1)}
	root := &qnode{}
	p.fields(root)
	return root
}

func (p *selParser) peek() string {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return ""
}

// skipParens skips a parenthesised argument list when one starts here.
func (p *selParser) skipParens() {
	if p.peek() != "(" {
		return
	}
	for depth := 0; p.pos < len(p.toks); p.pos++ {
		switch p.toks[p.pos] {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				p.pos++
				return
			}
		}
	}
}

// fields reads fields into parent up to the closing brace.
func (p *selParser) fields(parent *qnode) {
	for p.pos < len(p.toks) {
		tk := p.toks[p.pos]
		p.pos++
		switch {
		case tk == "}":
			return
		case tk == "(":
			p.pos--
			p.skipParens()
		case tk == "...":
			p.fragment(parent)
		case tk == "query" || tk == "mutation" || tk == "{" || tk == ")" || tk == ":" || tk[0] == '@':
		default:
			p.field(tk, parent)
		}
	}
}

func (p *selParser) fragment(parent *qnode) {
	for p.pos < len(p.toks) && p.toks[p.pos] != "{" {
		p.pos++
	}
	if p.pos < len(p.toks) {
		p.pos++
		p.fields(parent)
	}
}

func (p *selParser) field(key string, parent *qnode) {
	n := &qnode{key: key}
	if p.peek() == ":" { // alias: the response key is key, the field name follows
		p.pos += 2
	}
	p.skipParens()
	if p.peek() == "{" {
		p.pos++
		p.fields(n)
	}
	parent.children = append(parent.children, n)
}

// shape builds a response value for n: a field at depth nullAt is null, a
// list ("nodes", "edges") holds one element, itself null or an empty object.
func shape(n *qnode, depth, nullAt int, elem any) any {
	if len(n.children) == 0 || depth == nullAt {
		return nil
	}
	if n.key == "nodes" || n.key == "edges" {
		return []any{elem}
	}
	obj := map[string]any{}
	for _, c := range n.children {
		obj[c.key] = shape(c, depth+1, nullAt, elem)
	}
	return obj
}

// nilBodies drives every method of Client against answers of the wrong shape.
type nilBodies struct {
	mu   sync.Mutex
	rest string
	gql  func(query string) string
}

func (b *nilBodies) set(rest string, gql func(string) string) {
	b.mu.Lock()
	b.rest, b.gql = rest, gql
	b.mu.Unlock()
}

func (b *nilBodies) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	rest, gql := b.rest, b.gql
	b.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api/graphql" {
		var req gqlRequest
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &req)
		_, _ = io.WriteString(w, gql(req.Query))
		return
	}
	_, _ = io.WriteString(w, rest)
}

func gqlShaped(nullAt int, elem any) func(string) string {
	return func(q string) string {
		out, _ := json.Marshal(map[string]any{"data": shape(parseSelection(q), 0, nullAt, elem)})
		return string(out)
	}
}

func fixedBody(s string) func(string) string { return func(string) string { return s } }

// driveCalls is one call per method of Client.
func driveCalls() map[string]func(ctx context.Context, c Client) {
	scope := model.Scope{Path: "g/p"}
	group := model.Scope{Path: "g", Group: true}
	art := model.Artifact{Type: "archive", Size: 5}
	pkg := model.Package{ID: "gid://gitlab/Packages::Package/7", ProjectID: 3}
	drain := func(st ArtifactStream, err error) {
		if err == nil {
			_, _ = io.ReadAll(st.Body)
			_ = st.Body.Close()
		}
	}
	return map[string]func(ctx context.Context, c Client){
		"ListPipelines": func(ctx context.Context, c Client) { _, _ = c.ListPipelines(ctx, "g/p", ListPipelinesOptions{}) },
		"ListGroups": func(ctx context.Context, c Client) {
			_, _ = c.ListGroups(ctx, "", "")
			_, _ = c.ListGroups(ctx, "g", "")
		},
		"ListGroupProjects": func(ctx context.Context, c Client) { _, _ = c.ListGroupProjects(ctx, "g", "") },
		"ListUserProjects":  func(ctx context.Context, c Client) { _, _ = c.ListUserProjects(ctx, 1, "") },
		"SearchProjects":    func(ctx context.Context, c Client) { _, _ = c.SearchProjects(ctx, "x") },
		"GetPipelineGraph":  func(ctx context.Context, c Client) { _, _ = c.GetPipelineGraph(ctx, "g/p", 1) },
		"GetJob":            func(ctx context.Context, c Client) { _, _ = c.GetJob(ctx, "g/p", 1) },
		"JobTrace":          func(ctx context.Context, c Client) { _, _, _ = c.JobTrace(ctx, "g/p", 1, 0) },
		"RetryPipeline":     func(ctx context.Context, c Client) { _, _ = c.RetryPipeline(ctx, "g/p", 1) },
		"CancelPipeline":    func(ctx context.Context, c Client) { _, _ = c.CancelPipeline(ctx, "g/p", 1) },
		"CreatePipeline": func(ctx context.Context, c Client) {
			_, _ = c.CreatePipeline(ctx, "g/p", model.CreatePipelineRequest{Ref: "main"})
		},
		"RetryJob":       func(ctx context.Context, c Client) { _, _ = c.RetryJob(ctx, "g/p", 1) },
		"CancelJob":      func(ctx context.Context, c Client) { _, _ = c.CancelJob(ctx, "g/p", 1) },
		"PlayJob":        func(ctx context.Context, c Client) { _, _ = c.PlayJob(ctx, "g/p", 1, nil) },
		"ListRefs":       func(ctx context.Context, c Client) { _, _ = c.ListRefs(ctx, "g/p", "") },
		"PipelineInputs": func(ctx context.Context, c Client) { _, _ = c.PipelineInputs(ctx, "g/p", "main") },
		"ListMergeRequests": func(ctx context.Context, c Client) {
			_, _ = c.ListMergeRequests(ctx, "g/p", ListMergeRequestsOptions{})
		},
		"ApproveMergeRequest":   func(ctx context.Context, c Client) { _ = c.ApproveMergeRequest(ctx, "g/p", 1) },
		"UnapproveMergeRequest": func(ctx context.Context, c Client) { _ = c.UnapproveMergeRequest(ctx, "g/p", 1) },
		"MergeMergeRequest":     func(ctx context.Context, c Client) { _ = c.MergeMergeRequest(ctx, "g/p", 1, MergeOptions{}) },
		"RebaseMergeRequest":    func(ctx context.Context, c Client) { _ = c.RebaseMergeRequest(ctx, "g/p", 1) },
		"SetMergeRequestDraft":  func(ctx context.Context, c Client) { _ = c.SetMergeRequestDraft(ctx, "g/p", 1, true) },
		"ListEnvironments":      func(ctx context.Context, c Client) { _, _ = c.ListEnvironments(ctx, "g/p") },
		"ListDeployments":       func(ctx context.Context, c Client) { _, _ = c.ListDeployments(ctx, "g/p", "prod", 5) },
		"ApproveDeployment":     func(ctx context.Context, c Client) { _ = c.ApproveDeployment(ctx, "g/p", 1, true, "") },
		"StopEnvironment":       func(ctx context.Context, c Client) { _ = c.StopEnvironment(ctx, "g/p", 1) },
		"RollbackDeployment": func(ctx context.Context, c Client) {
			_, _ = c.RollbackDeployment(ctx, "g/p", model.Deployment{ID: 1, DeployableJobID: 2})
		},
		"ListProjectJobs":   func(ctx context.Context, c Client) { _, _ = c.ListProjectJobs(ctx, "g/p", nil, 5) },
		"ListSchedules":     func(ctx context.Context, c Client) { _, _ = c.ListSchedules(ctx, "g/p") },
		"PlaySchedule":      func(ctx context.Context, c Client) { _ = c.PlaySchedule(ctx, "g/p", 1) },
		"SetScheduleActive": func(ctx context.Context, c Client) { _ = c.SetScheduleActive(ctx, "g/p", 1, true) },
		"ListRunners":       func(ctx context.Context, c Client) { _, _ = c.ListRunners(ctx, "g/p") },
		"RunnerJobs":        func(ctx context.Context, c Client) { _, _ = c.RunnerJobs(ctx, 1, 5) },
		"SetRunnerPaused":   func(ctx context.Context, c Client) { _ = c.SetRunnerPaused(ctx, 1, true) },
		"ListJobArtifacts":  func(ctx context.Context, c Client) { _, _ = c.ListJobArtifacts(ctx, "g/p", 1) },
		"DownloadArtifact":  func(ctx context.Context, c Client) { drain(c.DownloadArtifact(ctx, "g/p", 1, art, 1<<20)) },
		"ListImageRepositories": func(ctx context.Context, c Client) {
			_, _ = c.ListImageRepositories(ctx, scope, "", "")
			_, _ = c.ListImageRepositories(ctx, group, "", "")
		},
		"ListImageTags": func(ctx context.Context, c Client) {
			_, _ = c.ListImageTags(ctx, "gid://gitlab/ContainerRepository/1", ListTagsOptions{})
		},
		"ListPackages": func(ctx context.Context, c Client) {
			_, _ = c.ListPackages(ctx, scope, ListPackagesOptions{})
			_, _ = c.ListPackages(ctx, group, ListPackagesOptions{})
		},
		"GetPackage": func(ctx context.Context, c Client) { _, _ = c.GetPackage(ctx, pkg.ID) },
		"DownloadPackageFile": func(ctx context.Context, c Client) {
			drain(c.DownloadPackageFile(ctx, pkg, model.PackageFile{ID: 9, Size: 5}, 1<<20))
		},
		"CurrentUser": func(ctx context.Context, c Client) { _, _ = c.CurrentUser(ctx) },
		"ServerInfo":  func(ctx context.Context, c Client) { _, _ = c.ServerInfo(ctx) },
		"TokenScopes": func(ctx context.Context, c Client) { _, _ = c.TokenScopes(ctx) },
		"RateLimit":   func(_ context.Context, c Client) { _ = c.RateLimit() },
	}
}

// nilRestBodies are the wrongly shaped answers of a REST endpoint.
var nilRestBodies = []string{`null`, `[null]`, `{}`, `[]`, `"x"`, `0`, `[{}]`, `[[null]]`, `{"id":null,"scopes":null,"scope":null}`}

// nilGraphQLShapes are the wrongly shaped answers of GraphQL, by name.
func nilGraphQLShapes() map[string]func(string) string {
	shapes := map[string]func(string) string{
		"null": fixedBody(`null`), "[]": fixedBody(`[]`), `"x"`: fixedBody(`"x"`), "0": fixedBody(`0`),
		"data null": fixedBody(`{"data":null}`), "project null": fixedBody(`{"data":{"project":null}}`),
		"group null": fixedBody(`{"data":{"group":null,"project":{"pipelines":null}}}`),
	}
	for nullAt := range 5 {
		shapes[fmt.Sprintf("null at %d, null node", nullAt)] = gqlShaped(nullAt, nil)
		shapes[fmt.Sprintf("null at %d, empty node", nullAt)] = gqlShaped(nullAt, map[string]any{})
	}
	return shapes
}

// callAll calls every method once against the server's current answers: none
// panics and none runs into the context's end (a loop on a hostile answer).
func callAll(t *testing.T, c Client, calls map[string]func(context.Context, Client), what string) {
	t.Helper()
	for name, call := range calls {
		func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("%s panics on %s: %v", name, what, p)
				}
			}()
			call(ctx, c)
			if ctx.Err() != nil {
				t.Errorf("%s did not end on %s: %v", name, what, ctx.Err())
			}
		}()
	}
}

func TestEveryMethodSurvivesWronglyShapedAnswers(t *testing.T) {
	calls := driveCalls()
	typ := reflect.TypeOf((*Client)(nil)).Elem()
	for i := range typ.NumMethod() {
		if _, ok := calls[typ.Method(i).Name]; !ok {
			t.Errorf("method %s is not driven", typ.Method(i).Name)
		}
	}
	if len(calls) != typ.NumMethod() {
		t.Errorf("%d calls for %d methods", len(calls), typ.NumMethod())
	}
	bodies := &nilBodies{}
	srv := httptest.NewServer(bodies)
	t.Cleanup(srv.Close)
	newClient := func() Client {
		c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
		if err != nil {
			t.Fatal(err)
		}
		raw(c).transport.Limiter = rate.NewLimiter(rate.Inf, 0)
		return c
	}
	// every REST shape against one GraphQL shape, every GraphQL shape against one REST shape
	for _, rb := range nilRestBodies {
		bodies.set(rb, gqlShaped(1, nil))
		callAll(t, newClient(), calls, "rest "+rb)
	}
	for name, gb := range nilGraphQLShapes() {
		bodies.set(`{}`, gb)
		callAll(t, newClient(), calls, "graphql "+name)
	}
}
