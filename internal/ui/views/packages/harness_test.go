package packages

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

var epoch = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

const testProject = "shop/shop-api"

type request struct {
	Scope model.Scope
	Opt   gitlab.ListPackagesOptions
}

// harness drives one view against a fake client and records what it asked for.
type harness struct {
	*viewtest.Driver
	t    *testing.T
	v    *View
	clip *viewtest.Clip
	now  time.Time
	mu   sync.Mutex
	reqs []request
	// answer decides what the fake returns; nil returns the project fixture.
	answer func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error)
}

func newHarness(t *testing.T, canWrite bool) *harness {
	t.Helper()
	h := &harness{t: t, clip: &viewtest.Clip{}, now: epoch}
	fake := &gitlabtest.Fake{ListPackagesFn: func(_ context.Context, s model.Scope, o gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		h.mu.Lock()
		h.reqs = append(h.reqs, request{s, o})
		h.mu.Unlock()
		if h.answer != nil {
			return h.answer(s, o)
		}
		return projectPage(), nil
	}}
	deps := ui.Deps{
		Client: fake, Context: config.Context{Name: "work", Host: "GitLab.com"}, Project: testProject,
		CanWrite: canWrite, Clipboard: h.clip,
	}
	h.use(newView(deps, func() time.Time { return h.now }))
	return h
}

// use makes v the view under test.
func (h *harness) use(v *View) {
	h.v = v
	h.Driver = &viewtest.Driver{View: v}
}

// open runs Init and delivers the first page.
func (h *harness) open() *harness {
	h.Open()
	return h
}

func (h *harness) requests() []request {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]request(nil), h.reqs...)
}

func (h *harness) selectRow(i int) {
	h.t.Helper()
	h.v.list.Cur.Sel = i
}

func pkg(n int, typ, name, version string, age time.Duration) model.Package {
	return model.Package{
		ID: fmt.Sprintf("gid://gitlab/Packages::Package/%d", n), Name: name, Version: version, Type: typ,
		Status: "default", CreatedAt: epoch.Add(-age), ProjectID: 4711, ProjectPath: testProject,
	}
}

func withRun(p model.Package, iid int, ref, author string) model.Package {
	p.PipelineIID, p.Ref, p.Author = iid, ref, author
	return p
}

// projectPage is a typical project list.
func projectPage() model.Page[model.Package] {
	ui18402 := withRun(pkg(1, "npm", "@shop/ui", "1.8.0", 6*time.Minute), 18402, "main", "aylin")
	ui18402.Tags = []string{"latest"}
	crypto := withRun(pkg(8, "conan", "shop-crypto", "1.0", 90*time.Hour), 0, "", "deniz")
	crypto.Status, crypto.StatusText = "error", "upload interrupted"
	return model.Page[model.Package]{Total: 214, Items: []model.Package{
		ui18402,
		withRun(pkg(2, "nuget", "Shop.Contracts", "4.2.0", 41*time.Minute), 18399, "main", "deniz"),
		withRun(pkg(3, "maven", "com/shop/billing", "1.4.2", 3*time.Hour), 18377, "release/1.4", "mert"),
		withRun(pkg(4, "pypi", "shop-client", "2.3.1", 9*time.Hour), 18360, "main", "aylin"),
		withRun(pkg(5, "generic", "shop-cli", "3.0.1", 26*time.Hour), 18351, "v3.0.1", "deniz"),
		withRun(pkg(6, "helm", "shop-api", "0.9.0", 50*time.Hour), 18340, "main", "mert"),
		withRun(pkg(7, "npm", "@shop/tokens", "0.3.0", 74*time.Hour), 18322, "main", "aylin"),
		crypto,
	}}
}

// groupPage is the group list: the same packages plus one of another project.
func groupPage() model.Page[model.Package] {
	pg := projectPage()
	web := withRun(pkg(9, "npm", "@shop/checkout", "5.2.0", 18*time.Minute), 9120, "main", "selin")
	web.ProjectID, web.ProjectPath = 4902, "shop/shop-web"
	pg.Items = append([]model.Package{pg.Items[0], web}, pg.Items[1:]...)
	pg.Total = 1038
	return pg
}

// answerByScope serves the project list for a project scope and the group list for a group.
func answerByScope(s model.Scope, _ gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
	if s.Group {
		return groupPage(), nil
	}
	return projectPage(), nil
}

func lines(s string) []string { return strings.Split(s, "\n") }

func lineWith(s, sub string) string {
	for _, l := range lines(s) {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}
