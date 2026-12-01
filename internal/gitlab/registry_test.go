package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// registryServer answers GraphQL requests: introspection with introspect
// (an empty string is a GraphQL error, so the full query is used), the rest
// with body. Every non-introspection request is appended to *reqs.
func registryServer(t *testing.T, introspect string, reqs *[]gqlRequest, body func(gqlRequest) string) Client {
	t.Helper()
	return traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if strings.Contains(req.Query, "__type") {
			if introspect == "" {
				_, _ = w.Write([]byte(`{"errors":[{"message":"introspection disabled"}]}`))
				return
			}
			_, _ = w.Write([]byte(batchAnswer(t, req.Query, introspect)))
			return
		}
		*reqs = append(*reqs, req)
		_, _ = w.Write([]byte(body(req)))
	})
}

func fixtureBody(t *testing.T, name string) func(gqlRequest) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return func(gqlRequest) string { return string(raw) }
}

func constBody(s string) func(gqlRequest) string { return func(gqlRequest) string { return s } }

func TestListImageRepositoriesProjectAndGroup(t *testing.T) {
	for _, tc := range []struct {
		name, fixture string
		scope         model.Scope
		root          string
	}{
		{"project", "registry_repos_project.json", model.Scope{Path: "acme/tools/app"}, "project(fullPath"},
		{"group", "registry_repos_group.json", model.Scope{Path: "acme", Group: true}, "group(fullPath"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reqs []gqlRequest
			c := registryServer(t, "", &reqs, fixtureBody(t, tc.fixture))
			page, err := c.ListImageRepositories(context.Background(), tc.scope, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if len(reqs) != 1 || !strings.Contains(reqs[0].Query, tc.root) || reqs[0].Variables["p"] != tc.scope.Path {
				t.Fatalf("requests %+v", reqs)
			}
			checkFixtureRepositories(t, page)
		})
	}
}

func checkFixtureRepositories(t *testing.T, page model.Page[model.ImageRepository]) {
	t.Helper()
	if len(page.Items) != 5 || page.Total != 5 || page.Next != "" {
		t.Fatalf("page %d items, total %d, next %q", len(page.Items), page.Total, page.Next)
	}
	first, main := page.Items[0], page.Items[4]
	if first.Name != "release-3" || first.Cleanup != "unscheduled" || first.Tags != 1 ||
		first.ProjectPath != "acme/tools/app" || first.CreatedAt.IsZero() ||
		first.ID != "gid://gitlab/ContainerRepository/9000001" {
		t.Fatalf("first: %+v", first)
	}
	if main.Name != "main" || main.Tags != 81 || main.Location != "registry.example.com/acme/tools/app/main" {
		t.Fatalf("main: %+v", main)
	}
}

func TestListImageRepositoriesVariablesAndPaging(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(`{"data":{"project":{"containerRegistryEnabled":true,"containerRepositoriesCount":150,
	  "containerRepositories":{"pageInfo":{"hasNextPage":true,"endCursor":"c2"},"nodes":[]}}}}`))
	page, err := c.ListImageRepositories(context.Background(), model.Scope{Path: "g/p"}, `a"b`, "c1")
	if err != nil {
		t.Fatal(err)
	}
	v := reqs[0].Variables
	if v["name"] != `a"b` || v["after"] != "c1" || strings.Contains(reqs[0].Query, `a"b`) || page.Next != "c2" || page.Total != 150 {
		t.Fatalf("vars %v query %q page %+v", v, reqs[0].Query, page)
	}
	reqs = nil
	if _, err := c.ListImageRepositories(context.Background(), model.Scope{Path: "g/p"}, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := reqs[0].Variables["name"]; ok {
		t.Fatalf("empty name sent: %v", reqs[0].Variables)
	}
}

func TestListImageRepositoriesDisabled(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(`{"data":{"project":{"containerRegistryEnabled":false,"containerRepositoriesCount":0,
	  "containerRepositories":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}`))
	_, err := c.ListImageRepositories(context.Background(), model.Scope{Path: "g/p"}, "", "")
	if !errors.Is(err, ErrRegistryDisabled) {
		t.Fatalf("err = %v", err)
	}
}

func TestListImageRepositoriesMissingAndOlderServer(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, `{"data":{"__type":{"fields":[{"name":"fullPath"}]}}}`, &reqs, constBody(`{"data":{"project":null}}`))
	_, err := c.ListImageRepositories(context.Background(), model.Scope{Path: "g/p"}, "", "")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
	if strings.Contains(reqs[0].Query, "containerRegistryEnabled") {
		t.Fatalf("older server asked for containerRegistryEnabled:\n%s", reqs[0].Query)
	}
}

func TestRepositoryNames(t *testing.T) {
	for _, tc := range []struct{ path, project, want string }{
		{"g/p/main", "g/p", "main"},
		{"g/p/a/b/c", "g/p", "a/b/c"},
		{"g/p", "g/p", "p"},
		{"p", "p", "p"},
		{"other/x", "g/p", "other/x"},
		{"x", "", "x"},
	} {
		if got := repositoryName(tc.path, tc.project); got != tc.want {
			t.Errorf("repositoryName(%q, %q) = %q, want %q", tc.path, tc.project, got, tc.want)
		}
	}
	// An on-prem location with a port is kept as the server reports it.
	r := toImageRepository(gqlRepository{
		ID: "gid://gitlab/ContainerRepository/1", Path: "g/p", TagsCount: -3,
		Location: "registry.corp:5050/g/p", Project: &struct {
			FullPath string `json:"fullPath"`
		}{"g/p"},
	})
	if r.Name != "p" || r.Location != "registry.corp:5050/g/p" || r.Tags != 0 {
		t.Fatalf("%+v", r)
	}
}

const (
	tagsHead = `{"data":{"containerRepository":{"tags":{"pageInfo":{"hasNextPage":true,"endCursor":"nx"},"nodes":[`
	tagsTail = `]}}}}`
	repoGID  = "gid://gitlab/ContainerRepository/9000029"
)

func TestListImageTagsOrderAndFixture(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, fixtureBody(t, "registry_tags.json"))
	page, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{Name: "ab", After: "cur"})
	if err != nil {
		t.Fatal(err)
	}
	v := reqs[0].Variables
	if v["id"] != repoGID || v["sort"] != "PUBLISHED_AT_DESC" || v["name"] != "ab" || v["after"] != "cur" {
		t.Fatalf("vars %v", v)
	}
	if !strings.Contains(reqs[0].Query, "tags(first: 20,") {
		t.Fatalf("tags page size must stay 20 (server caps it and misreports hasNextPage above):\n%s", reqs[0].Query)
	}
	if len(page.Items) != 20 || page.Items[0].Name != "build-20" || page.Items[1].Name != "build-19" {
		t.Fatalf("server order lost: %+v", page.Items[:2])
	}
	t0 := page.Items[0]
	if t0.Size != 10000000 || t0.Revision != "431905b4c" || t0.Kind != "image" || t0.PublishedAt.IsZero() ||
		t0.Digest != "sha256:b97f5884e4afee8c2d90b5280b0687ba7d411e42241b83c115715baf178391bb" {
		t.Fatalf("tag %+v", t0)
	}
	if _, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{ByName: true}); err != nil {
		t.Fatal(err)
	}
	if reqs[1].Variables["sort"] != "NAME_ASC" {
		t.Fatalf("by name sort = %v", reqs[1].Variables["sort"])
	}
}

func TestListImageTagsKinds(t *testing.T) {
	for mt, want := range map[string]string{
		"application/vnd.oci.image.index.v1+json":                   "multi-arch",
		"application/vnd.docker.distribution.manifest.list.v2+json": "multi-arch",
		"application/vnd.oci.image.manifest.v1+json":                "image",
		"application/vnd.docker.distribution.manifest.v2+json":      "image",
		"application/vnd.something.else":                            "-",
		"":                                                          "-",
	} {
		if got := tagKind(mt); got != want {
			t.Errorf("tagKind(%q) = %q, want %q", mt, got, want)
		}
	}
}

func TestListImageTagsBadDigest(t *testing.T) {
	good := "sha256:" + strings.Repeat("a", 64)
	var reqs []gqlRequest
	body := tagsHead + strings.Join([]string{
		`{"name":"ok","digest":"` + good + `"}`,
		`{"name":"upper","digest":"sha256:` + strings.Repeat("A", 64) + `"}`,
		`{"name":"short","digest":"sha256:abc"}`,
		`{"name":"md5","digest":"md5:` + strings.Repeat("a", 64) + `"}`,
		`{"name":"inject","digest":"` + good + `; rm -rf /"}`,
		`{"name":"none","digest":null}`,
	}, ",") + tagsTail
	c := registryServer(t, "", &reqs, constBody(body))
	page, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, it := range page.Items {
		got[it.Name] = it.Digest
	}
	if got["ok"] != good {
		t.Fatalf("good digest lost: %v", got)
	}
	for _, n := range []string{"upper", "short", "md5", "inject", "none"} {
		if got[n] != "" {
			t.Errorf("%s kept digest %q", n, got[n])
		}
	}
	if page.Next != "nx" {
		t.Fatalf("next %q", page.Next)
	}
}

func TestListImageTagsSizeAndFallback(t *testing.T) {
	var reqs []gqlRequest
	body := tagsHead + `{"name":"a","totalSize":"0","createdAt":"2026-01-02T03:04:05+00:00"},
	 {"name":"b","totalSize":null},{"name":"c","totalSize":"-5"},{"name":"d","totalSize":"abc"},
	 {"name":"e","totalSize":"99999999999","createdAt":"2026-01-02T03:04:05Z","publishedAt":"2026-02-02T03:04:05Z"}` + tagsTail
	c := registryServer(t, "", &reqs, constBody(body))
	page, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sizes := []int64{0, -1, -1, -1, 99999999999}
	for i, it := range page.Items {
		if it.Size != sizes[i] {
			t.Errorf("%s size %d, want %d", it.Name, it.Size, sizes[i])
		}
	}
	if page.Items[0].PublishedAt.Year() != 2026 || page.Items[0].PublishedAt.Month() != 1 {
		t.Fatalf("publishedAt did not fall back to createdAt: %v", page.Items[0].PublishedAt)
	}
	if page.Items[4].PublishedAt.Month() != 2 {
		t.Fatalf("publishedAt ignored: %v", page.Items[4].PublishedAt)
	}
}

func TestListImageTagsOlderServer(t *testing.T) {
	t.Run("fields missing", func(t *testing.T) {
		var reqs []gqlRequest
		c := registryServer(t, `{"data":{"__type":{"fields":[{"name":"name"},{"name":"digest"},{"name":"createdAt"}]}}}`, &reqs,
			constBody(tagsHead+`{"name":"a","createdAt":"2026-01-02T03:04:05Z"}`+tagsTail))
		page, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(reqs[0].Query, "publishedAt") || strings.Contains(reqs[0].Query, "mediaType") || reqs[0].Variables["sort"] != "NAME_ASC" {
			t.Fatalf("narrow query expected: %v\n%s", reqs[0].Variables, reqs[0].Query)
		}
		if page.Items[0].Kind != "-" || page.Items[0].PublishedAt.IsZero() {
			t.Fatalf("%+v", page.Items[0])
		}
	})
	t.Run("sort rejected", func(t *testing.T) {
		var reqs []gqlRequest
		c := registryServer(t, "", &reqs, rejectingSortBody)
		page, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{})
		if err != nil || len(page.Items) != 1 || len(reqs) != 2 || reqs[1].Variables["sort"] != "NAME_ASC" {
			t.Fatalf("page %+v err %v reqs %d", page, err, len(reqs))
		}
		// The rejection is remembered: one request now, and page 2 sorts by name.
		reqs = nil
		page2, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{After: "name-cursor"})
		if err != nil || len(page2.Items) != 1 || len(reqs) != 1 ||
			reqs[0].Variables["sort"] != "NAME_ASC" || reqs[0].Variables["after"] != "name-cursor" {
			t.Fatalf("page2 %+v err %v reqs %+v", page2, err, reqs)
		}
	})
}

// rejectingSortBody is a server that does not know PUBLISHED_AT_DESC.
func rejectingSortBody(r gqlRequest) string {
	if r.Variables["sort"] == "PUBLISHED_AT_DESC" {
		return `{"errors":[{"message":"Variable $sort of type ContainerRepositoryTagSort was provided invalid value"}]}`
	}
	return tagsHead + `{"name":"a"}` + tagsTail
}

func TestListImageTagsOtherErrorsDoNotFallBack(t *testing.T) {
	for _, tc := range []struct{ name, msg, after string }{
		{"permission", "The resource that you are attempting to access does not exist or you don't have permission to perform this action", ""},
		{"generic", "Internal server error", ""},
		{"sort error with a cursor", "Variable $sort of type ContainerRepositoryTagSort was provided invalid value", "pub-cursor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reqs []gqlRequest
			c := registryServer(t, "", &reqs, constBody(`{"errors":[{"message":`+strconv.Quote(tc.msg)+`}]}`))
			_, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{After: tc.after})
			var gqlErr *GraphQLError
			if !errors.As(err, &gqlErr) || len(reqs) != 1 {
				t.Fatalf("err %v, requests %d, want the error after 1 request", err, len(reqs))
			}
		})
	}
}

func TestListImageTagsPageClamp(t *testing.T) {
	var nodes []string
	for range tagsPageSize + 5 {
		nodes = append(nodes, `{"name":"t"}`)
	}
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(tagsHead+strings.Join(nodes, ",")+tagsTail))
	page, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{})
	if err != nil || len(page.Items) != tagsPageSize {
		t.Fatalf("%d items, err %v", len(page.Items), err)
	}
	if !strings.Contains(reqs[0].Query, "first: "+strconv.Itoa(tagsPageSize)+",") {
		t.Fatalf("query first not built from the constant:\n%s", reqs[0].Query)
	}
}

func TestListImageRepositoriesDisabledWithNullList(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(`{"data":{"project":{"containerRegistryEnabled":false,"containerRepositoriesCount":0,"containerRepositories":null}}}`))
	if _, err := c.ListImageRepositories(context.Background(), model.Scope{Path: "g/p"}, "", ""); !errors.Is(err, ErrRegistryDisabled) {
		t.Fatalf("err = %v", err)
	}
	// A group has no such flag: it never reports a disabled registry; a null
	// list there is a user without access.
	c = registryServer(t, "", &reqs, constBody(`{"data":{"group":{"containerRepositoriesCount":0,"containerRepositories":null}}}`))
	if _, err := c.ListImageRepositories(context.Background(), model.Scope{Path: "g", Group: true}, "", ""); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("group: %v", err)
	}
}

func TestListImageTagsSanitises(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(tagsHead+
		`{"name":"v1\u001b]52;c;AAAA\u0007x","shortRevision":"AB\u001b[31mcd;ZZ","mediaType":"\u001b[2J"}`+tagsTail))
	page, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	it := page.Items[0]
	if strings.ContainsAny(it.Name, "\x1b\x07") || it.Name == "" || it.Revision != "abcd" || it.Kind != "-" {
		t.Fatalf("%+v", it)
	}
}

func TestListImageTagsRejectsForeignID(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(`{"data":{}}`))
	for _, id := range []string{"", "9000029", "gid://gitlab/Project/1", "gid://gitlab/ContainerRepository/", "gid://gitlab/ContainerRepository/12abc", "gid://gitlab/ContainerRepository/1/../2", "x\x1b[2J"} {
		if _, err := c.ListImageTags(context.Background(), id, ListTagsOptions{}); !errors.Is(err, ErrNotFound) {
			t.Errorf("id %q: err %v, want not found", id, err)
		}
	}
	if len(reqs) != 0 {
		t.Fatalf("sent %d requests", len(reqs))
	}
}

func TestListImageTagsMissingRepository(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(`{"data":{"containerRepository":null}}`))
	_, err := c.ListImageTags(context.Background(), repoGID, ListTagsOptions{})
	if !errors.Is(err, ErrNoAccess) || strings.Contains(err.Error(), "gid:") {
		t.Fatalf("err = %v", err)
	}
}

func TestListImageRepositoriesNoAccess(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(`{"data":{"project":{"containerRegistryEnabled":true,"containerRepositoriesCount":0,"containerRepositories":null}}}`))
	_, err := c.ListImageRepositories(context.Background(), model.Scope{Path: "g/p"}, "", "")
	if !errors.Is(err, ErrNoAccess) {
		t.Fatalf("err = %v, want no access", err)
	}
}
