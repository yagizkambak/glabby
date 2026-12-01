package registry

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

const (
	testProject = "shop/shop-api"
	digestA     = "sha256:a1db7d252af1ecd2c369e228d5503be7521bf428cfd2800271531e6312f7fbd4"
	digestB     = "sha256:d40c88e1b0a9ecd2c369e228d5503be7521bf428cfd2800271531e6312f7fbd4"
)

type tagReq struct {
	ID  string
	Opt gitlab.ListTagsOptions
}

type repoReq struct {
	Scope       model.Scope
	Name, After string
}

// harness drives the repositories view against a fake client.
type harness struct {
	*viewtest.Driver
	t     *testing.T
	v     *View
	clip  *viewtest.Clip
	now   time.Time
	ctx   config.Context
	mu    sync.Mutex
	repos []repoReq
	tags  []tagReq
	// answers; nil serves the fixtures.
	answerRepos func(model.Scope, string, string) (model.Page[model.ImageRepository], error)
	answerTags  func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error)
}

func newHarness(t *testing.T, canWrite bool) *harness {
	t.Helper()
	return newHarnessCtx(t, canWrite, config.Context{Name: "work", Host: "gitlab.com"})
}

func newHarnessCtx(t *testing.T, canWrite bool, cx config.Context) *harness {
	t.Helper()
	h := &harness{t: t, clip: &viewtest.Clip{}, now: epoch, ctx: cx}
	fake := &gitlabtest.Fake{
		ListImageRepositoriesFn: func(_ context.Context, s model.Scope, name, after string) (model.Page[model.ImageRepository], error) {
			h.mu.Lock()
			h.repos = append(h.repos, repoReq{s, name, after})
			h.mu.Unlock()
			if h.answerRepos != nil {
				return h.answerRepos(s, name, after)
			}
			if s.Group {
				return groupRepos(), nil
			}
			return projectRepos(), nil
		},
		ListImageTagsFn: func(_ context.Context, id string, o gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
			h.mu.Lock()
			h.tags = append(h.tags, tagReq{id, o})
			h.mu.Unlock()
			if h.answerTags != nil {
				return h.answerTags(id, o)
			}
			return tagPage(), nil
		},
	}
	deps := ui.Deps{Client: fake, Context: cx, Project: testProject, CanWrite: canWrite, Clipboard: h.clip}
	h.v = newView(deps, func() time.Time { return h.now })
	h.Driver = &viewtest.Driver{View: h.v}
	return h
}

func (h *harness) open() *harness { h.Open(); return h }

// tagsHarness opens the tags screen of the first repository.
func (h *harness) tagsScreen() *Tags {
	h.open()
	r, _ := h.v.list.Selected()
	tg := newTags(h.v.deps, r, func() time.Time { return h.now })
	h.Driver = &viewtest.Driver{View: tg}
	h.Open()
	return tg
}

func (h *harness) tagReqs() []tagReq {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]tagReq(nil), h.tags...)
}

func (h *harness) repoReqs() []repoReq {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]repoReq(nil), h.repos...)
}

func repo(n int, name, loc string, tags int, cleanup string, age time.Duration) model.ImageRepository {
	return model.ImageRepository{
		ID: fmt.Sprintf("gid://gitlab/ContainerRepository/%d", n), Name: name, Location: loc, Tags: tags,
		Cleanup: cleanup, ProjectPath: testProject, CreatedAt: time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC), UpdatedAt: epoch.Add(-age),
	}
}

const loc = "registry.gitlab.com/shop/shop-api"

func projectRepos() model.Page[model.ImageRepository] {
	return model.Page[model.ImageRepository]{Total: 5, Items: []model.ImageRepository{
		repo(1, "shop-api", loc, 148, "unscheduled", 6*time.Minute),
		repo(2, "shop-api/worker", loc+"/shop-api/worker", 96, "unscheduled", 6*time.Minute),
		repo(3, "go-ci", loc+"/go-ci", 1, "unscheduled", 19*time.Hour),
		repo(4, "shop-web", loc+"/shop-web", 211, "scheduled", 48*time.Hour),
		repo(5, "legacy-import", loc+"/legacy-import", 4, "unscheduled", 8760*time.Hour),
	}}
}

func groupRepos() model.Page[model.ImageRepository] {
	pg := projectRepos()
	web := repo(6, "shop-web", "registry.gitlab.com/shop/shop-web", 64, "unscheduled", 18*time.Minute)
	web.ProjectPath = "shop/shop-web"
	pg.Items = append([]model.ImageRepository{pg.Items[0], web}, pg.Items[1:]...)
	pg.Total = 6
	return pg
}

func tag(name, digest, kind string, size int64, rev string, age time.Duration) model.ImageTag {
	return model.ImageTag{Name: name, Digest: digest, Kind: kind, Size: size, Revision: rev, PublishedAt: epoch.Add(-age)}
}

func tagPage() model.Page[model.ImageTag] {
	const mib = 1 << 20
	return model.Page[model.ImageTag]{Next: "c2", Items: []model.ImageTag{
		tag("latest", digestA, "multi-arch", 14*mib, "26eb48229", 6*time.Minute),
		tag("2.14.0", digestA, "multi-arch", 14*mib, "26eb48229", 6*time.Minute),
		tag("main-7c1e90ab", digestB, "image", 14*mib, "90fe13c7a", 22*time.Minute),
		tag("cache", "", "-", -1, "", 504*time.Hour),
	}}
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
