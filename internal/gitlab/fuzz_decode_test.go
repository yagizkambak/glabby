package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/safecheck"
)

// fuzzCallMax bounds one call. A body at the limits takes about 3 s with -race
// and coverage on a CI runner; a quadratic decoder would take minutes.
const fuzzCallMax = 15 * time.Second

// The limits of jsonguard.go, written out here and not read
// from the package, so that loosening one of them fails a seed.
var (
	oracleREST    = jsonLimits{depth: 64, array: 1000, elems: 20_000, members: 100_000}
	oracleGraphQL = jsonLimits{depth: 64, array: 5000, elems: 100_000, members: 250_000}
)

// unsafeString walks a decoded model and returns the first string that holds a
// bad character, with its path. The promise under test: every decoder cleans
// text with textsafe at decode time (Text for prose, Ident for identifiers),
// so what the model holds is already safe to draw. The exceptions are values
// that go back to the API unchanged: the cases leave out ref names and the
// Default and Options of an input (drawn with textsafe.Value), and page cursors
// are skipped here (never drawn).
func unsafeString(v reflect.Value, path string) (string, string) {
	switch v.Kind() {
	case reflect.String:
		if b := safecheck.Text(v.String()); b != "" {
			return path + " = " + fmt.Sprintf("%q", v.String()), b
		}
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			return unsafeString(v.Elem(), path)
		}
	case reflect.Slice, reflect.Array:
		return unsafeElems(v, path)
	case reflect.Map:
		return unsafeMap(v, path)
	case reflect.Struct:
		return unsafeFields(v, path)
	}
	return "", ""
}

func unsafeElems(v reflect.Value, path string) (string, string) {
	for i := range v.Len() {
		if p, b := unsafeString(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); b != "" {
			return p, b
		}
	}
	return "", ""
}

func unsafeMap(v reflect.Value, path string) (string, string) {
	for _, k := range v.MapKeys() {
		if p, b := unsafeString(k, path+"{key}"); b != "" {
			return p, b
		}
		if p, b := unsafeString(v.MapIndex(k), path+"{"+k.String()+"}"); b != "" {
			return p, b
		}
	}
	return "", ""
}

func unsafeFields(v reflect.Value, path string) (string, string) {
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if !f.IsExported() || f.Name == "Next" { // a page cursor is sent back raw and never drawn
			continue
		}
		if p, b := unsafeString(v.Field(i), path+"."+v.Type().Field(i).Name); b != "" {
			return p, b
		}
	}
	return "", ""
}

// answers are the bodies of the fake server by kind of request.
type answers struct {
	gql, prot, rest []byte
	status          int
}

// answersFor puts body where tc reads it; the environment list, which reads two
// answers, gets its fixture for the other one.
func answersFor(tc sanitiseCase, status int, body, envs, prot []byte) *answers {
	a := &answers{gql: envs, prot: prot, rest: []byte("[]"), status: status}
	switch {
	case tc.gql != "":
		a.gql = body
	case tc.prot != "":
		a.prot = body
	default:
		a.rest = body
	}
	return a
}

// fuzzServer answers with the bodies in cur; the function makes a fresh client
// for it.
func fuzzServer(f *testing.F) (func() Client, *atomic.Pointer[answers]) {
	var cur atomic.Pointer[answers]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := cur.Load()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(a.status)
		switch {
		case r.URL.Path == "/api/graphql":
			_, _ = w.Write(a.gql)
		case strings.HasSuffix(r.URL.Path, "/protected_environments"):
			_, _ = w.Write(a.prot)
		default:
			_, _ = w.Write(a.rest)
		}
	}))
	f.Cleanup(srv.Close)
	return func() Client {
		c, err := New(srv.URL, "fuzz-token", WithHTTPClient(srv.Client()))
		if err != nil {
			panic(err)
		}
		raw(c).transport.Limiter = rate.NewLimiter(rate.Inf, 0) // the 5/s bucket would make each seed wait
		return c
	}, &cur
}

func fuzzFixture(f *testing.F, name string) []byte {
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		f.Fatal(err)
	}
	return b
}

// poisoned is a fixture whose strings end in the hostile suffix of sanitise_test.go.
func poisoned(f *testing.F, name string, enums bool) []byte {
	var doc any
	dec := json.NewDecoder(bytes.NewReader(fuzzFixture(f, name)))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		f.Fatal(err)
	}
	out, err := json.Marshal(poison(doc, "", hostileSuffix, enums))
	if err != nil {
		f.Fatal(err)
	}
	return out
}

// withExtra is the fixture with one unknown member of the given JSON in its
// first object: it decodes like the fixture, so only the limits can refuse it.
func withExtra(f *testing.F, name, extra string) []byte {
	b := fuzzFixture(f, name)
	i := bytes.IndexByte(b, '{') + 1
	return slices.Concat(b[:i], []byte(`"zz":`+extra+`,`), b[i:])
}

// overLimits are JSON values just past one limit each; the others stay within.
func overLimits(lim jsonLimits) []string {
	list := func(item string, n int) string { return "[" + strings.Repeat(item+",", n-1) + item + "]" }
	rows := lim.elems/(lim.array-100) + 1
	return []string{
		strings.Repeat("[", lim.depth) + strings.Repeat("]", lim.depth),
		strings.Repeat(`{"a":`, lim.depth) + "0" + strings.Repeat("}", lim.depth),
		list("0", lim.array+1),
		list(list("0", lim.array-100), rows),
		`{"":0` + strings.Repeat(`,"":0`, lim.members) + `}`,
	}
}

func nested(open, shut string, n int) []byte {
	return []byte(strings.Repeat(open, n) + strings.Repeat(shut, n))
}

// hostileEdits put hostile text where poison does not: in fields that the
// fixtures leave empty, and in one field alone while its siblings stay clean.
var hostileEdits = [][2]string{
	{`"access_level_description":"`, `"access_level_description":"\u001b]52;c;x\u0007\u202e`},
	{`"statusMessage":null`, `"statusMessage":"\u001b]52;c;x\u0007\u202e"`},
	{`"tags":{"nodes":[]}`, `"tags":{"nodes":[{"name":"\u001b]52;c;x\u0007\u202e"}]}`},
	{`"fileMetadata":null`, `"fileMetadata":{"channel":"\u001b]52;c;x\u0007\u202e"}`},
	{`"path":"`, `"path":"\u001b]52;c;x\u0007\u202e`},
	{`"id":"`, `"id":"\u202e`},
	{`"hasNextPage":false,"endCursor":"`, `"hasNextPage":true,"endCursor":"\u001b]52;c;x\u0007`},
	{`"id":"gid://gitlab/ContainerRepository/`, `"id":"gid://gitlab/ContainerRepository/\u202e`},
}

// edited is the compacted fixture after each edit that changes it.
func edited(f *testing.F, name string) [][]byte {
	var b bytes.Buffer
	if err := json.Compact(&b, fuzzFixture(f, name)); err != nil {
		f.Fatal(err)
	}
	var out [][]byte
	for _, e := range hostileEdits {
		if c := bytes.ReplaceAll(b.Bytes(), []byte(e[0]), []byte(e[1])); !bytes.Equal(c, b.Bytes()) {
			out = append(out, c)
		}
	}
	return out
}

// hostileBodies are shapes that stress a JSON decoder rather than a field.
func hostileBodies() [][]byte {
	return [][]byte{
		nil, []byte(`{"id":1,"scopes":["api","\u001b]52;c;x\u0007"]}`), []byte("null"), []byte("{}"), []byte("[]"), []byte(`""`), []byte("0"), []byte(`{"data":null}`), []byte(`{"data":{"project":null}}`),
		[]byte(`{"errors":[{"message":"\u001b]52;c;x\u0007\u202e"}]}`),
		[]byte(`{"errors":[` + strings.Repeat(`{"message":"`+strings.Repeat("m", 600)+`"},`, 30) + `{}]}`), []byte(`{"data":{"project":{"pipelines":{"nodes":null,"pageInfo":{}}}}}`),
		[]byte(`{"data":{"project":{"pipelines":{"nodes":[`), []byte(`[{"id":1,"name":"a`), []byte("\xff\xfe\x00{"),
		nested("[", "]", 40), nested("[", "]", 200), nested(`{"a":`, "}", 100),
		[]byte("[" + strings.Repeat("{},", 1200) + "{}]"), []byte("[" + strings.Repeat("{},", 5200) + "{}]"),
		[]byte(`[{"id":99999999999999999999999999,"iid":-1,"size":1e999,"created_at":"9999-99-99"}]`),
		[]byte(`{"id":1,"id":2,"name":"a","name":"b","status":"x","status":"y"}`),
		[]byte(`{"data":{"project":{"id":"gid://gitlab/Project/1","id":"\u0000"}}}`),
		[]byte(`[{"name":"\ud800","description":"\udc00\ud800x"}]`), []byte(`[{"name":"` + strings.Repeat("\\u202e", 2000) + `"}]`),
	}
}

// fuzzCases is every client call that decodes a JSON body into a model.
func fuzzCases() []sanitiseCase {
	ctx := context.Background()
	return append(sanitiseCases(),
		sanitiseCase{name: "refs", rest: "projects.json", call: func(c Client) (any, error) {
			refs, err := c.ListRefs(ctx, testProject, "x") // raw: sent back, drawn with textsafe.Value
			return len(refs), err
		}},
		sanitiseCase{name: "artifacts", gql: "job_artifacts.json", call: func(c Client) (any, error) { return c.ListJobArtifacts(ctx, testProject, 7) }},
		sanitiseCase{name: "image repositories", gql: "registry_repos_project.json", call: func(c Client) (any, error) {
			return c.ListImageRepositories(ctx, model.Scope{Path: testProject}, "", "")
		}},
		sanitiseCase{name: "image tags", gql: "registry_tags.json", call: func(c Client) (any, error) {
			return c.ListImageTags(ctx, "gid://gitlab/ContainerRepository/1", ListTagsOptions{})
		}},
		sanitiseCase{name: "packages", gql: "packages_project.json", call: func(c Client) (any, error) {
			return c.ListPackages(ctx, model.Scope{Path: testProject}, ListPackagesOptions{})
		}},
		sanitiseCase{name: "group packages", gql: "packages_group.json", call: func(c Client) (any, error) {
			return c.ListPackages(ctx, model.Scope{Path: "acme", Group: true}, ListPackagesOptions{})
		}},
		sanitiseCase{name: "group image repositories", gql: "registry_repos_group.json", call: func(c Client) (any, error) {
			return c.ListImageRepositories(ctx, model.Scope{Path: "acme", Group: true}, "", "")
		}},
		sanitiseCase{name: "package", gql: "package_details.json", call: func(c Client) (any, error) { return c.GetPackage(ctx, "gid://gitlab/Packages::Package/1") }},
		sanitiseCase{name: "server info", gql: "server_info.json", call: func(c Client) (any, error) { return c.ServerInfo(ctx) }},
		sanitiseCase{name: "token scopes", rest: "user_rest.json", call: func(c Client) (any, error) {
			scopes, err := c.TokenScopes(ctx) // compared with fixed words, never drawn
			return len(scopes), err
		}},
		sanitiseCase{name: "subgroups", rest: "groups.json", call: func(c Client) (any, error) { return c.ListGroups(ctx, "g", "") }},
		sanitiseCase{name: "protected environments", prot: "protected_environments.json", call: func(c Client) (any, error) { return c.ListEnvironments(ctx, testProject) }},
		sanitiseCase{name: "rollback", rest: "job_rest.json", call: func(c Client) (any, error) {
			return c.RollbackDeployment(ctx, testProject, model.Deployment{DeployableJobID: 7})
		}},
	)
}

// TestFuzzCasesReachEveryDecoder: the fixture of each case decodes, so the
// fuzzer starts from bodies that get past the first check.
func TestFuzzCasesReachEveryDecoder(t *testing.T) {
	for _, tc := range fuzzCases() {
		c := routeClient(t, loadOrNil(t, firstNonEmpty(tc.gql, "environments.json"), false, false), loadOrNil(t, tc.prot, false, false), loadOrNil(t, tc.rest, false, false))
		got, err := tc.call(c)
		if v := reflect.ValueOf(got); err != nil || (tc.name != "token scopes" && (v.IsZero() || v.Kind() == reflect.Slice && v.Len() == 0)) {
			t.Errorf("%s: %+v, %v", tc.name, got, err)
		}
		if f := reflect.ValueOf(got).Kind() == reflect.Struct && reflect.ValueOf(got).FieldByName("Items").IsValid(); f && reflect.ValueOf(got).FieldByName("Items").Len() == 0 {
			t.Errorf("%s: an empty page", tc.name)
		}
	}
}

// FuzzDecoders feeds one body to one public client call: nothing panics, the
// call returns within the time bound, a body over the JSON limits is refused,
// a model holds only text that is safe to draw, and an error text is bounded.
func FuzzDecoders(f *testing.F) {
	cases := fuzzCases()
	newClient, cur := fuzzServer(f)
	envs, prot := fuzzFixture(f, "environments.json"), fuzzFixture(f, "protected_environments.json")
	for _, tc := range cases {
		name := firstNonEmpty(tc.gql, firstNonEmpty(tc.prot, tc.rest))
		f.Add(tc.name, uint8(0), fuzzFixture(f, name))
		f.Add(tc.name, uint8(0), poisoned(f, name, false))
		f.Add(tc.name, uint8(0), poisoned(f, name, true))
		for _, b := range edited(f, name) {
			f.Add(tc.name, uint8(0), b)
		}
		for _, b := range hostileBodies() {
			f.Add(tc.name, uint8(0), b)
		}
		lim := oracleREST
		if tc.gql != "" {
			lim = oracleGraphQL
		}
		for i := range fuzzStatuses {
			f.Add(tc.name, uint8(i), []byte(`{"message":"\u001b]52;c;x\u0007`+strings.Repeat("m", 70<<10)+`","error":{"a":["b"]}}`))
		}
		for _, x := range overLimits(lim) {
			f.Add(tc.name, uint8(0), withExtra(f, name, x))
		}
	}
	f.Fuzz(func(t *testing.T, name string, sel uint8, body []byte) {
		i := slices.IndexFunc(cases, func(tc sanitiseCase) bool { return tc.name == name })
		if i < 0 {
			t.Skip("no such call")
		}
		tc := cases[i]
		cur.Store(answersFor(tc, fuzzStatuses[int(sel)%len(fuzzStatuses)], body, envs, prot))
		c := newClient() // a client learns from answers; one input must not change the next
		start := time.Now()
		got, err := tc.call(c)
		if el := time.Since(start); el > fuzzCallMax {
			t.Fatalf("%s: %d bytes took %v", tc.name, len(body), el)
		}
		checkDecoded(t, tc, body, got, err)
	})
}

var fuzzStatuses = []int{200, 201, 400, 401, 403, 404, 422, 500}

// checkDecoded holds what every decoder owes its caller: a body past the JSON
// limits is refused, an error stays within its text bound, and a model holds
// only text that is safe to draw.
func checkDecoded(t *testing.T, tc sanitiseCase, body []byte, got any, err error) {
	t.Helper()
	lim := oracleREST
	if tc.gql != "" {
		lim = oracleGraphQL
	}
	// The decoders read the first value of the body.
	var value json.RawMessage
	if json.NewDecoder(bytes.NewReader(body)).Decode(&value) != nil {
		value = nil
	}
	ref, ok := refCounts(value)
	if over := ref.depth > lim.depth || ref.array > lim.array || ref.elems > lim.elems || ref.members > lim.members; ok && over && err == nil {
		t.Fatalf("%s: a body past the limits %+v (%+v) was decoded", tc.name, lim, ref)
	}
	if err != nil {
		// Error text is bounded here and made safe where it is drawn (toast,
		// list status line: textsafe.Text), so only the bound is promised:
		// 2 KiB, written out, and the ellipsis.
		if len(err.Error()) > 2<<10+len("\u2026") {
			t.Fatalf("%s: error of %d bytes after a %d byte body", tc.name, len(err.Error()), len(body))
		}
		return
	}
	if p, b := unsafeString(reflect.ValueOf(got), tc.name); b != "" {
		t.Fatalf("decoded text is unsafe: %s holds %s", p, b)
	}
}
