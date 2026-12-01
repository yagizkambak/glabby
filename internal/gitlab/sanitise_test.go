package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// hostileSuffix carries an OSC 52 clipboard write, CSI 2J, a C1 CSI
// introducer and a bidi override.
const hostileSuffix = "\u001b]52;c;aGk=\u0007\u001b[2J\u009b\u202e"

// plainKeys are JSON keys whose strings are IDs, timestamps and URLs. Add
// only those: enums are charset-restricted and listed in enumKeys.
var plainKeys = map[string]bool{
	"id": true, "iid": true, "createdAt": true, "updatedAt": true,
	"startedAt": true, "nextRunAt": true, "contactedAt": true, "path": true,
	"webUrl": true, "web_url": true, "created_at": true, "started_at": true,
	"finished_at": true, "last_activity_at": true, "endCursor": true,
}

// enumKeys are server enums and SHAs. They keep only [a-z0-9_-] (SHAs only
// hex), so their poisoned form is checked for leaks, not for equality.
var enumKeys = map[string]bool{
	"status": true, "state": true, "tier": true, "sha": true, "kind": true,
	"runnerType": true, "jobExecutionStatus": true, "failure_reason": true,
	"type": true, "detailedMergeStatus": true, "source": true,
}

// poison appends suffix to the strings whose key is in the wanted set (enum
// keys when enums is true, free-text keys otherwise). Strings in arrays
// inherit the key of the array.
func poison(v any, key, suffix string, enums bool) any {
	switch x := v.(type) {
	case string:
		if plainKeys[key] || enumKeys[key] != enums {
			return x
		}
		return x + suffix
	case []any:
		for i := range x {
			x[i] = poison(x[i], key, suffix, enums)
		}
	case map[string]any:
		for k := range x {
			x[k] = poison(x[k], k, suffix, enums)
		}
	}
	return v
}

func fixtureWithSuffix(t *testing.T, name, suffix string, enums bool) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(poison(doc, "", suffix, enums))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(bytes.TrimSpace(raw), out) {
		t.Fatalf("poison left %s unchanged", name)
	}
	return out
}

func hostileFixture(t *testing.T, name string, enums bool) []byte {
	t.Helper()
	return fixtureWithSuffix(t, name, hostileSuffix, enums)
}

// leakedText walks v and returns the first string that still carries hostile
// content.
func leakedText(v reflect.Value) (string, bool) {
	switch v.Kind() {
	case reflect.String:
		s := v.String()
		bad := strings.ContainsAny(s, "\x1b\x07\u009b\u202e") || strings.Contains(s, "aGk=") || strings.Contains(s, "[2J")
		return s, bad
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return "", false
		}
		return leakedText(v.Elem())
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if s, bad := leakedText(v.Index(i)); bad {
				return s, true
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if s, bad := leakedText(v.Field(i)); bad {
				return s, true
			}
		}
	}
	return "", false
}

// routeClient serves gql for /api/graphql, prot for protected environments
// and rest for every other path.
func routeClient(t *testing.T, gql, prot, rest []byte) Client {
	t.Helper()
	return traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/graphql":
			_, _ = w.Write(gql)
		case strings.HasSuffix(r.URL.EscapedPath(), "/protected_environments"):
			_, _ = w.Write(prot)
		default:
			_, _ = w.Write(rest)
		}
	})
}

// sanitiseCase names the fixtures a decoder reads. Empty names are unused.
type sanitiseCase struct {
	name            string
	gql, prot, rest string
	call            func(Client) (any, error)
}

func sanitiseCases() []sanitiseCase {
	ctx := context.Background()
	return []sanitiseCase{
		{name: "pipelines", gql: "pipelines.json", call: func(c Client) (any, error) {
			return c.ListPipelines(ctx, testProject, ListPipelinesOptions{})
		}},
		{name: "graph", gql: "graph.json", call: func(c Client) (any, error) {
			return c.GetPipelineGraph(ctx, testProject, 212)
		}},
		{name: "jobs", gql: "project_jobs.json", call: func(c Client) (any, error) {
			return c.ListProjectJobs(ctx, testProject, nil, 50)
		}},
		{name: "merge requests", gql: "mergerequests.json", call: func(c Client) (any, error) {
			return c.ListMergeRequests(ctx, testProject, ListMergeRequestsOptions{})
		}},
		{name: "environments", gql: "environments.json", prot: "protected_environments.json", call: func(c Client) (any, error) {
			return c.ListEnvironments(ctx, testProject)
		}},
		{name: "deployments", rest: "deployments.json", call: func(c Client) (any, error) {
			return c.ListDeployments(ctx, testProject, "production", 5)
		}},
		{name: "schedules", gql: "schedules.json", call: func(c Client) (any, error) {
			return c.ListSchedules(ctx, testProject)
		}},
		{name: "runners", gql: "runners_graphql.json", call: func(c Client) (any, error) {
			return c.ListRunners(ctx, testProject)
		}},
		{name: "runner jobs", rest: "runner_jobs.json", call: func(c Client) (any, error) {
			return c.RunnerJobs(ctx, 1, 10)
		}},
		{name: "projects", rest: "projects.json", call: func(c Client) (any, error) {
			return c.SearchProjects(ctx, "x")
		}},
		{name: "groups", rest: "groups.json", call: func(c Client) (any, error) {
			return c.ListGroups(ctx, "", "")
		}},
		{name: "get job", rest: "job_rest.json", call: func(c Client) (any, error) {
			return c.GetJob(ctx, testProject, 7)
		}},
		{name: "retry job", rest: "job_rest.json", call: func(c Client) (any, error) {
			return c.RetryJob(ctx, testProject, 7)
		}},
		{name: "cancel job", rest: "job_rest.json", call: func(c Client) (any, error) {
			return c.CancelJob(ctx, testProject, 7)
		}},
		{name: "play job", rest: "job_rest.json", call: func(c Client) (any, error) {
			return c.PlayJob(ctx, testProject, 7, nil)
		}},
		{name: "retry pipeline", rest: "pipeline_rest.json", call: func(c Client) (any, error) {
			return c.RetryPipeline(ctx, testProject, 9)
		}},
		{name: "cancel pipeline", rest: "pipeline_rest.json", call: func(c Client) (any, error) {
			return c.CancelPipeline(ctx, testProject, 9)
		}},
		{name: "create pipeline", rest: "pipeline_rest.json", call: func(c Client) (any, error) {
			return c.CreatePipeline(ctx, testProject, model.CreatePipelineRequest{Ref: "main"})
		}},
		{name: "current user", rest: "user_rest.json", call: func(c Client) (any, error) {
			return c.CurrentUser(ctx)
		}},
		{name: "group projects", rest: "projects.json", call: func(c Client) (any, error) {
			return c.ListGroupProjects(ctx, "g", "")
		}},
		{name: "user projects", rest: "projects.json", call: func(c Client) (any, error) {
			return c.ListUserProjects(ctx, 1, "")
		}},
		{name: "pipeline inputs", gql: "inputs.json", call: func(c Client) (any, error) {
			// Default and Options are raw values that are sent back; views
			// sanitise them when drawing (see TestRawValuesRoundTrip).
			ins, err := c.PipelineInputs(ctx, testProject, "main")
			for i := range ins {
				ins[i].Default, ins[i].Options = nil, nil
			}
			return ins, err
		}},
	}
}

func loadOrNil(t *testing.T, name string, hostile, enums bool) []byte {
	t.Helper()
	if name == "" {
		return []byte("[]")
	}
	if hostile {
		return hostileFixture(t, name, enums)
	}
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var testServerURL = regexp.MustCompile(`http://127\.0\.0\.1:\d+`)

// normalised renders v as JSON with the test server's random port masked, so
// two decodes through different servers compare equal.
func normalised(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	// Identifier fields turn hidden characters into U+FFFD (textsafe.Ident)
	// where prose fields drop them; ignore that one rune when comparing.
	return strings.ReplaceAll(testServerURL.ReplaceAllString(string(b), "http://srv"), "\ufffd", "")
}

func decodeWith(t *testing.T, tc sanitiseCase, hostile, enums bool) any {
	t.Helper()
	c := routeClient(t, loadOrNil(t, tc.gql, hostile, enums), loadOrNil(t, tc.prot, hostile, enums), loadOrNil(t, tc.rest, hostile, enums))
	got, err := tc.call(c)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestDecodersSanitiseText feeds every decoder a fixture whose free-text
// fields end in an OSC 52, a CSI 2J, a C1 CSI and a bidi override. The model
// must equal the one decoded from the clean fixture, so the visible text is
// kept and nothing hostile survives. A second pass poisons only the enum and
// SHA fields and checks that nothing hostile survives in them either.
func TestDecodersSanitiseText(t *testing.T) {
	for _, tc := range sanitiseCases() {
		t.Run(tc.name, func(t *testing.T) {
			hostile := decodeWith(t, tc, true, false)
			if s, bad := leakedText(reflect.ValueOf(hostile)); bad {
				t.Fatalf("hostile text leaked: %q", s)
			}
			if got, want := normalised(t, hostile), normalised(t, decodeWith(t, tc, false, false)); got != want {
				t.Fatalf("hostile decode differs from clean decode:\n got %s\nwant %s", got, want)
			}
		})
	}
}

func TestDecodersSanitiseEnums(t *testing.T) {
	for _, tc := range sanitiseCases() {
		t.Run(tc.name, func(t *testing.T) {
			if s, bad := leakedText(reflect.ValueOf(decodeWith(t, tc, true, true))); bad {
				t.Fatalf("hostile enum text leaked: %q", s)
			}
		})
	}
}

const (
	hiddenSuffix    = "\u200b\u200d"
	wantIdentSuffix = "\ufffd\ufffd"
)

func hiddenClient(t *testing.T, gql, prot, rest string) Client {
	t.Helper()
	load := func(name string) []byte {
		if name == "" {
			return []byte("[]")
		}
		return fixtureWithSuffix(t, name, hiddenSuffix, false)
	}
	return routeClient(t, load(gql), load(prot), load(rest))
}

func requireNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func assertIdentFields(t *testing.T, fields map[string]string) {
	t.Helper()
	for name, got := range fields {
		if !strings.HasSuffix(got, wantIdentSuffix) || strings.ContainsAny(got, hiddenSuffix) {
			t.Errorf("%s = %q, want suffix %q with no raw hidden chars", name, got, wantIdentSuffix)
		}
	}
}

func assertProseNoFFFD(t *testing.T, name, got string) {
	t.Helper()
	if strings.ContainsRune(got, '\ufffd') {
		t.Errorf("prose %s = %q must use Text, not Ident", name, got)
	}
}

func assertIdentTrue(t *testing.T, what string, ok bool) {
	t.Helper()
	if !ok {
		t.Errorf("%s = false, want true", what)
	}
}

func identDecoderCases(ctx context.Context) []struct {
	name            string
	gql, prot, rest string
	fields          func(t *testing.T, c Client) map[string]string
} {
	return []struct {
		name            string
		gql, prot, rest string
		fields          func(t *testing.T, c Client) map[string]string
	}{
		{name: "pipelines", gql: "pipelines.json", fields: func(t *testing.T, c Client) map[string]string {
			page, err := c.ListPipelines(ctx, testProject, ListPipelinesOptions{})
			requireNoErr(t, err)
			p := page.Items[0]
			assertProseNoFFFD(t, "Title", p.Title)
			return map[string]string{"Ref": p.Ref, "Author": p.Author}
		}},
		{name: "graph", gql: "graph.json", fields: func(t *testing.T, c Client) map[string]string {
			g, err := c.GetPipelineGraph(ctx, testProject, 212)
			requireNoErr(t, err)
			return map[string]string{"Pipeline.Ref": g.Pipeline.Ref, "Pipeline.Author": g.Pipeline.Author}
		}},
		{name: "project jobs", gql: "project_jobs.json", fields: func(t *testing.T, c Client) map[string]string {
			jobs, err := c.ListProjectJobs(ctx, testProject, nil, 50)
			requireNoErr(t, err)
			return map[string]string{"Ref": jobs[0].Ref}
		}},
		{name: "merge requests", gql: "mergerequests.json", fields: func(t *testing.T, c Client) map[string]string {
			page, err := c.ListMergeRequests(ctx, testProject, ListMergeRequestsOptions{})
			requireNoErr(t, err)
			mr := page.Items[0]
			assertIdentTrue(t, "ApprovedByMe", mr.ApprovedByMe)
			return map[string]string{
				"Source": mr.Source, "Target": mr.Target, "Author": mr.Author,
				"ApprovedBy[0]": mr.ApprovedBy[0], "Pipeline.Ref": mr.Pipeline.Ref,
			}
		}},
		{name: "environments", gql: "environments.json", prot: "protected_environments.json", fields: func(t *testing.T, c Client) map[string]string {
			envs, err := c.ListEnvironments(ctx, testProject)
			requireNoErr(t, err)
			env := envs[0]
			assertIdentTrue(t, "ApprovalsNeeded > 0", env.ApprovalsNeeded > 0)
			return map[string]string{"Name": env.Name, "Last.Ref": env.Last.Ref, "Last.User": env.Last.User}
		}},
		{name: "deployments", rest: "deployments.json", fields: func(t *testing.T, c Client) map[string]string {
			ds, err := c.ListDeployments(ctx, testProject, "production", 5)
			requireNoErr(t, err)
			return map[string]string{"Ref": ds[0].Ref, "User": ds[0].User}
		}},
		{name: "schedules", gql: "schedules.json", fields: func(t *testing.T, c Client) map[string]string {
			ss, err := c.ListSchedules(ctx, testProject)
			requireNoErr(t, err)
			return map[string]string{"Ref": ss[0].Ref, "Owner": ss[0].Owner}
		}},
		{name: "runner jobs", rest: "runner_jobs.json", fields: func(t *testing.T, c Client) map[string]string {
			rjs, err := c.RunnerJobs(ctx, 1, 10)
			requireNoErr(t, err)
			return map[string]string{"Ref": rjs[0].Ref}
		}},
		{name: "rest pipeline", rest: "pipeline_rest.json", fields: func(t *testing.T, c Client) map[string]string {
			p, err := c.RetryPipeline(ctx, testProject, 9)
			requireNoErr(t, err)
			return map[string]string{"Ref": p.Ref, "Author": p.Author}
		}},
		{name: "current user", rest: "user_rest.json", fields: func(t *testing.T, c Client) map[string]string {
			u, err := c.CurrentUser(ctx)
			requireNoErr(t, err)
			assertProseNoFFFD(t, "Name", u.Name)
			return map[string]string{"Username": u.Username}
		}},
	}
}

// TestIdentifiersShowHiddenCharacters checks that every decoder decodes its
// identifier fields with textsafe.Ident (hidden chars become U+FFFD) rather
// than textsafe.Text (which drops ZWSP and keeps ZWJ).
func TestIdentifiersShowHiddenCharacters(t *testing.T) {
	for _, tc := range identDecoderCases(context.Background()) {
		t.Run(tc.name, func(t *testing.T) {
			c := hiddenClient(t, tc.gql, tc.prot, tc.rest)
			assertIdentFields(t, tc.fields(t, c))
		})
	}
}
