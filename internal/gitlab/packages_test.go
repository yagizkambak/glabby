package gitlab

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

const (
	pkgGID  = "gid://gitlab/Packages::Generic::Package/7000003"
	pkgHead = `{"data":{"project":{"packages":{"count":1,"pageInfo":{"hasNextPage":false,"endCursor":"c"},"nodes":[`
	pkgTail = `]}}}}`
)

func listPackages(t *testing.T, body func(gqlRequest) string, s model.Scope, opt ListPackagesOptions) (model.Page[model.Package], []gqlRequest, error) {
	t.Helper()
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, body)
	page, err := c.ListPackages(context.Background(), s, opt)
	return page, reqs, err
}

func TestListPackagesProjectAndGroup(t *testing.T) {
	for _, tc := range []struct {
		name, fixture string
		scope         model.Scope
		root          string
		n             int
	}{
		{"project", "packages_project.json", model.Scope{Path: "acme/tools/app"}, "project(fullPath", 3},
		{"group", "packages_group.json", model.Scope{Path: "acme", Group: true}, "group(fullPath", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, reqs, err := listPackages(t, fixtureBody(t, tc.fixture), tc.scope, ListPackagesOptions{})
			if err != nil {
				t.Fatal(err)
			}
			checkPackageRequest(t, reqs, tc.root, tc.scope.Path)
			if len(page.Items) != tc.n || page.Total != tc.n || page.Next != "" {
				t.Fatalf("%d items, total %d, next %q", len(page.Items), page.Total, page.Next)
			}
			if tc.scope.Group {
				checkGroupPackages(t, page.Items)
			} else {
				checkProjectPackage(t, page.Items[0])
			}
		})
	}
}

func checkPackageRequest(t *testing.T, reqs []gqlRequest, root, path string) {
	t.Helper()
	if len(reqs) != 1 || !strings.Contains(reqs[0].Query, root) || reqs[0].Variables["p"] != path ||
		!strings.Contains(reqs[0].Query, "first: 100,") || !strings.Contains(reqs[0].Query, "pipelines(first: 1)") || !strings.Contains(reqs[0].Query, "statusMessage") || !strings.Contains(reqs[0].Query, "sort: CREATED_DESC") {
		t.Fatalf("requests %+v", reqs)
	}
}

func checkProjectPackage(t *testing.T, p model.Package) {
	t.Helper()
	if p.ID != pkgGID || p.Name != "app-cli" || p.Version != "1.2.0" || p.Type != "generic" || p.Status != "default" ||
		p.PipelineIID != 120 || p.Ref != "v1.2.0" || p.Author != "dev-ann" ||
		p.ProjectID != 4100200 || p.ProjectPath != "acme/tools/app" || p.CreatedAt.Year() != 2026 || len(p.Tags) != 0 {
		t.Fatalf("%+v", p)
	}
}

func checkGroupPackages(t *testing.T, items []model.Package) {
	t.Helper()
	npm, py, helm := items[0], items[1], items[3]
	if npm.Name != "@acme/ui" || npm.Type != "npm" || strings.Join(npm.Tags, ",") != "latest,next" || npm.ProjectID != 4100201 {
		t.Fatalf("npm %+v", npm)
	}
	if py.Status != "error" || py.StatusText != "Package file is corrupt" {
		t.Fatalf("pypi %+v", py)
	}
	if helm.Type != "helm" || helm.PipelineIID != 0 || helm.Ref != "" || helm.Author != "" || helm.ProjectPath != "acme/deploy/charts" {
		t.Fatalf("helm %+v", helm)
	}
}

func TestListPackagesFilters(t *testing.T) {
	page, reqs, err := listPackages(t, constBody(strings.Replace(pkgHead, `"hasNextPage":false`, `"hasNextPage":true`, 1)+pkgTail),
		model.Scope{Path: "acme/tools/app"}, ListPackagesOptions{Type: "terraform_module", Name: `x") { id } #`, After: "cur"})
	if err != nil || page.Next != "c" || len(reqs) != 1 {
		t.Fatalf("page %+v err %v reqs %d", page, err, len(reqs))
	}
	v := reqs[0].Variables
	if v["type"] != "TERRAFORM_MODULE" || v["name"] != `x") { id } #` || v["after"] != "cur" || strings.Contains(reqs[0].Query, "#") {
		t.Fatalf("variables %v\n%s", v, reqs[0].Query)
	}
	_, reqs, _ = listPackages(t, constBody(pkgHead+pkgTail), model.Scope{Path: "a/b"}, ListPackagesOptions{})
	for _, k := range []string{"type", "name", "after"} {
		if _, set := reqs[0].Variables[k]; set {
			t.Errorf("variable %s set without a filter", k)
		}
	}
}

func TestListPackagesRejectsBadType(t *testing.T) {
	for _, typ := range []string{"npm; drop", "NPM)", "1npm", "a b", "x\x1b[2J", strings.Repeat("a", 40)} {
		_, reqs, err := listPackages(t, constBody(pkgHead+pkgTail), model.Scope{Path: "a/b"}, ListPackagesOptions{Type: typ})
		if err == nil || len(reqs) != 0 {
			t.Errorf("type %q: err %v, %d requests", typ, err, len(reqs))
		}
	}
}

func TestListPackagesSanitises(t *testing.T) {
	node := `{"id":"gid://gitlab/Packages::Npm::Package/12","name":"ev\u001b]52;c;AAAA\u0007il","version":"1\u001b[2J.0","packageType":"NPM\u001b[0m",
	 "status":"DEFAULT","statusMessage":"bad\u001b[31m\nmsg","createdAt":"2026-01-02T03:04:05Z","project":{"id":"gid://gitlab/Project/9","fullPath":"a/\u001b[2Jb"},
	 "tags":{"nodes":[{"name":"t\u001b[2J"},{"name":""}]},"pipelines":{"nodes":[{"iid":"-4","ref":"r\u001b]0;x\u0007","user":{"username":"u\u001b[2J"}}]}}`
	page, _, err := listPackages(t, constBody(pkgHead+node+pkgTail), model.Scope{Path: "a/b"}, ListPackagesOptions{})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	p := page.Items[0]
	all := strings.Join(append([]string{p.Name, p.Version, p.Type, p.StatusText, p.ProjectPath, p.Ref, p.Author}, p.Tags...), "|")
	if strings.ContainsAny(all, "\x1b\x07\n") || p.Name == "" || p.PipelineIID != 0 || len(p.Tags) != 1 {
		t.Fatalf("%+v", p)
	}
}

func TestListPackagesSkipsForeignIDs(t *testing.T) {
	var nodes []string
	for _, id := range []string{"gid://gitlab/Project/1", "gid://gitlab/Packages::Generic::Package/12x", "gid://gitlab/Packages::Generic::Package/", "gid://gitlab/Packages::Generic::Package/1/../2", "7"} {
		nodes = append(nodes, `{"id":"`+id+`","name":"x"}`)
	}
	nodes = append(nodes, `{"id":"gid://gitlab/Packages::Package/5","name":"ok"}`)
	page, _, err := listPackages(t, constBody(pkgHead+strings.Join(nodes, ",")+pkgTail), model.Scope{Path: "a/b"}, ListPackagesOptions{})
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "ok" {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestListPackagesPageClampAndMissing(t *testing.T) {
	var nodes []string
	for i := range packagesPageSize + 5 {
		nodes = append(nodes, `{"id":"gid://gitlab/Packages::Package/`+strconv.Itoa(i+1)+`","name":"p"}`)
	}
	page, reqs, err := listPackages(t, constBody(strings.Replace(pkgHead, `"count":1`, `"count":-3`, 1)+strings.Join(nodes, ",")+pkgTail), model.Scope{Path: "a/b"}, ListPackagesOptions{})
	if err != nil || len(page.Items) != packagesPageSize || page.Total != 0 {
		t.Fatalf("%d items, total %d, err %v", len(page.Items), page.Total, err)
	}
	if !strings.Contains(reqs[0].Query, "first: "+strconv.Itoa(packagesPageSize)+",") {
		t.Fatalf("first not built from the constant:\n%s", reqs[0].Query)
	}
	for _, s := range []model.Scope{{Path: "a/b"}, {Path: "a", Group: true}} {
		if _, _, err := listPackages(t, constBody(`{"data":{"project":null,"group":null}}`), s, ListPackagesOptions{}); !errors.Is(err, ErrNotFound) {
			t.Errorf("%+v: err %v, want not found", s, err)
		}
	}
	page, _, err = listPackages(t, constBody(`{"data":{"project":{"packages":null}}}`), model.Scope{Path: "a/b"}, ListPackagesOptions{})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("null list: %+v %v", page, err)
	}
}

func TestListPackagesOlderServer(t *testing.T) {
	old := `{"data":{"__type":{"fields":[{"name":"id"},{"name":"name"},{"name":"tags"}]}}}`
	var reqs []gqlRequest
	c := registryServer(t, old, &reqs, fixtureBody(t, "packages_project.json"))
	page, err := c.ListPackages(context.Background(), model.Scope{Path: "a/b"}, ListPackagesOptions{})
	if err != nil || len(page.Items) != 3 || len(reqs) != 1 {
		t.Fatalf("%d items, err %v, %d requests", len(page.Items), err, len(reqs))
	}
	q := reqs[0].Query
	if strings.Contains(q, "statusMessage") || strings.Contains(q, "pipelines") || strings.Contains(q, "status ") || !strings.Contains(q, "tags {") {
		t.Fatalf("narrow query expected:\n%s", q)
	}
	// An answer without the optional fields is still a usable row.
	if p := page.Items[0]; p.Name != "app-cli" || p.ID == "" {
		t.Fatalf("%+v", p)
	}
}

// Only the text about a missing optional field narrows a query (learnMissing).
func TestListPackagesErrorsDoNotNarrowTheQuery(t *testing.T) {
	for _, msg := range []string{
		"The resource that you are attempting to access does not exist or you don't have permission to perform this action",
		"Internal server error",
	} {
		var reqs []gqlRequest
		c := registryServer(t, "", &reqs, constBody(`{"errors":[{"message":`+strconv.Quote(msg)+`}]}`))
		_, err := c.ListPackages(context.Background(), model.Scope{Path: "a/b"}, ListPackagesOptions{})
		var gqlErr *GraphQLError
		if !errors.As(err, &gqlErr) || len(reqs) != 1 {
			t.Errorf("%q: err %v, requests %d, want the error after 1 request", msg, err, len(reqs))
		}
	}
}

func TestListPackagesCapsTags(t *testing.T) {
	var tags []string
	for i := range maxPackageTags + 5 {
		tags = append(tags, `{"name":"t`+strconv.Itoa(i)+`"}`)
	}
	node := `{"id":"gid://gitlab/Packages::Package/5","name":"p","tags":{"nodes":[` + strings.Join(tags, ",") + `]}}`
	page, _, err := listPackages(t, constBody(pkgHead+node+pkgTail), model.Scope{Path: "a/b"}, ListPackagesOptions{})
	if err != nil || len(page.Items[0].Tags) != maxPackageTags || page.Items[0].Tags[maxPackageTags-1] != "t"+strconv.Itoa(maxPackageTags-1) {
		t.Fatalf("%v %v", page.Items, err)
	}
}
