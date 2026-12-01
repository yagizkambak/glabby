package gitlab

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func fixtureFile(t *testing.T, name string) func() []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return func() []byte { return b }
}

func TestListGroupsTopLevel(t *testing.T) {
	var got *http.Request
	c := serve(t, fixtureFile(t, "groups.json"), func(r *http.Request, _ []byte) { got = r })
	p, err := c.ListGroups(t.Context(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/api/v4/groups" {
		t.Fatalf("path %q", got.URL.Path)
	}
	q := got.URL.Query()
	if q.Get("top_level_only") != "true" || q.Get("min_access_level") != "10" || q.Get("per_page") != "50" {
		t.Fatalf("query %v", q)
	}
	if len(p.Items) != 2 || p.Items[0].FullPath != "acme/shop" || p.Items[0].ID != 10 || p.Items[0].Name != "Tools" {
		t.Fatalf("items %+v", p.Items)
	}
	if p.Next != "" {
		t.Fatalf("next %q", p.Next)
	}
}

func TestListGroupsSubgroups(t *testing.T) {
	var got *http.Request
	c := serve(t, fixtureFile(t, "groups.json"), func(r *http.Request, _ []byte) { got = r })
	if _, err := c.ListGroups(t.Context(), "acme/shop", "3"); err != nil {
		t.Fatal(err)
	}
	if got.URL.EscapedPath() != "/api/v4/groups/acme%2Fshop/subgroups" {
		t.Fatalf("path %q", got.URL.EscapedPath())
	}
	if got.URL.Query().Get("page") != "3" {
		t.Fatalf("query %v", got.URL.Query())
	}
}

func TestListGroupsPaginates(t *testing.T) {
	srv := newHeaderServer(t, "groups.json", "X-Next-Page", "2")
	p, err := srv.ListGroups(t.Context(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Next != "2" {
		t.Fatalf("next %q", p.Next)
	}
}

func TestListGroupProjects(t *testing.T) {
	var got *http.Request
	c := serve(t, fixtureFile(t, "projects.json"), func(r *http.Request, _ []byte) { got = r })
	p, err := c.ListGroupProjects(t.Context(), "acme/shop", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.EscapedPath() != "/api/v4/groups/acme%2Fshop/projects" {
		t.Fatalf("path %q", got.URL.EscapedPath())
	}
	q := got.URL.Query()
	if q.Get("include_subgroups") != "false" || q.Get("order_by") != "last_activity_at" || q.Get("archived") != "false" || q.Get("per_page") != "50" {
		t.Fatalf("query %v", q)
	}
	if len(p.Items) != 2 || p.Items[0].FullPath != testProject || p.Items[0].Description != "TUI" ||
		!p.Items[0].LastActivity.Equal(time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("items %+v", p.Items)
	}
}

func TestListUserProjects(t *testing.T) {
	var got *http.Request
	c := serve(t, fixtureFile(t, "projects.json"), func(r *http.Request, _ []byte) { got = r })
	p, err := c.ListUserProjects(t.Context(), 42, "2")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/api/v4/users/42/projects" {
		t.Fatalf("path %q", got.URL.Path)
	}
	q := got.URL.Query()
	if q.Get("order_by") != "last_activity_at" || q.Get("archived") != "false" || q.Get("per_page") != "50" || q.Get("page") != "2" {
		t.Fatalf("query %v", q)
	}
	if len(p.Items) != 2 || p.Items[0].FullPath != testProject {
		t.Fatalf("items %+v", p.Items)
	}
}

func TestSearchProjects(t *testing.T) {
	var got *http.Request
	c := serve(t, fixtureFile(t, "projects.json"), func(r *http.Request, _ []byte) { got = r })
	ps, err := c.SearchProjects(t.Context(), "tui")
	if err != nil {
		t.Fatal(err)
	}
	q := got.URL.Query()
	if got.URL.Path != "/api/v4/projects" || q.Get("search") != "tui" || q.Get("search_namespaces") != "true" ||
		q.Get("membership") != "true" || q.Get("simple") != "true" || q.Get("order_by") != "last_activity_at" || q.Get("per_page") != "20" {
		t.Fatalf("req %s %v", got.URL.Path, q)
	}
	if len(ps) != 2 || ps[1].Name != "other" {
		t.Fatalf("projects %+v", ps)
	}
}

func newHeaderServer(t *testing.T, file, key, val string) Client {
	t.Helper()
	body := fixtureFile(t, file)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(key, val)
		_, _ = w.Write(body())
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-x", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}
