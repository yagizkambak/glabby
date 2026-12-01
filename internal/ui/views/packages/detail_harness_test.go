package packages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

// dharness drives one package screen against a fake client.
type dharness struct {
	*viewtest.Driver
	t     *testing.T
	v     *Detail
	clip  *viewtest.Clip
	fake  *gitlabtest.Fake
	dir   string
	mu    sync.Mutex
	asked []string // GetPackage ids
	got   []downloadCall
	// details answers GetPackage by id; getErr fails an id.
	details map[string]model.PackageDetails
	getErr  map[string]error
	// body is what a file download serves, by file name; "" serves "data".
	body func(f model.PackageFile) string
}

type downloadCall struct {
	P model.Package
	F model.PackageFile
}

func newDetailHarness(t *testing.T, row model.Package, details map[string]model.PackageDetails, canWrite bool) *dharness {
	t.Helper()
	h := &dharness{t: t, clip: &viewtest.Clip{}, details: details, getErr: map[string]error{}, dir: t.TempDir()}
	h.fake = &gitlabtest.Fake{
		GetPackageFn: func(_ context.Context, id string) (model.PackageDetails, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.asked = append(h.asked, id)
			if err := h.getErr[id]; err != nil {
				return model.PackageDetails{}, err
			}
			return h.details[id], nil
		},
		DownloadPackageFileFn: func(_ context.Context, p model.Package, f model.PackageFile, _ int64) (gitlab.ArtifactStream, error) {
			h.mu.Lock()
			h.got = append(h.got, downloadCall{p, f})
			h.mu.Unlock()
			body := "data"
			if h.body != nil {
				body = h.body(f)
			}
			return gitlab.ArtifactStream{Body: io.NopCloser(strings.NewReader(body)), Size: int64(len(body))}, nil
		},
	}
	deps := ui.Deps{
		Client: h.fake, Context: config.Context{Name: "work", Host: "GitLab.com"}, Project: testProject,
		CanWrite: canWrite, Clipboard: h.clip, Downloads: download.New(h.dir, true, 1<<30),
	}
	h.v = newDetail(deps, row, func() time.Time { return epoch })
	h.v.delay = 0
	h.Driver = &viewtest.Driver{View: h.v}
	return h
}

func (h *dharness) open() *dharness {
	h.Open()
	return h
}

func (h *dharness) requests() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.asked...)
}

const (
	npmID     = "gid://gitlab/Packages::Package/1"
	genericID = "gid://gitlab/Packages::Package/5"
)

func pkgID(n int) string { return pkg(n, "", "", "", 0).ID }

func file(id int, name string, size int64, sum string) model.PackageFile {
	return model.PackageFile{ID: id, Name: name, Size: size, SHA256: sum}
}

func sumOf(s string) string { return sha256hex(s) }

// npmRow is the list's first row.
func npmRow() model.Package { return projectPage().Items[0] }

// npmDetails: four versions of @shop/ui, one file each.
func npmDetails() map[string]model.PackageDetails {
	row := npmRow()
	vers := []model.PackageVersion{
		{ID: pkgID(1), Version: "1.8.0", CreatedAt: epoch.Add(-6 * time.Minute)},
		{ID: pkgID(11), Version: "1.7.2", CreatedAt: epoch.Add(-4 * 24 * time.Hour)},
		{ID: pkgID(12), Version: "1.7.1", CreatedAt: epoch.Add(-9 * 24 * time.Hour)},
		{ID: pkgID(13), Version: "1.7.0", CreatedAt: epoch.Add(-21 * 24 * time.Hour)},
	}
	out := map[string]model.PackageDetails{}
	for i, ver := range vers {
		p := row
		p.ID, p.Version, p.CreatedAt = ver.ID, ver.Version, ver.CreatedAt
		if i > 0 {
			p.Tags = nil
		}
		out[ver.ID] = model.PackageDetails{
			Package: p, Versions: vers,
			Files: []model.PackageFile{file(100+i, "shop-ui-"+ver.Version+".tgz", 422502+int64(i), sumOf("ui"+ver.Version))},
		}
	}
	return out
}

// genericRow is the list's generic package, shop-cli 3.0.1.
func genericRow() model.Package { return projectPage().Items[4] }

// genericDetails: two versions of shop-cli, four files in the newest.
func genericDetails() map[string]model.PackageDetails {
	row := genericRow()
	vers := []model.PackageVersion{
		{ID: row.ID, Version: "3.0.1", CreatedAt: row.CreatedAt},
		{ID: pkgID(51), Version: "3.0.0", CreatedAt: epoch.Add(-12 * 24 * time.Hour)},
	}
	older := row
	older.ID, older.Version, older.CreatedAt = vers[1].ID, "3.0.0", vers[1].CreatedAt
	return map[string]model.PackageDetails{
		row.ID: {Package: row, Versions: vers, Files: []model.PackageFile{
			file(1, "shop-cli_linux_amd64.tar.gz", 4_800_000, sumOf("linux")),
			file(2, "shop-cli_darwin_arm64.tar.gz", 4_500_000, sumOf("darwin")),
			file(3, "shop-cli_windows_amd64.zip", 5_000_000, sumOf("windows")),
			file(4, "checksums.txt", 714, ""),
		}},
		older.ID: {Package: older, Versions: vers, Files: []model.PackageFile{file(9, "shop-cli_linux_amd64.tar.gz", 4_700_000, sumOf("old"))}},
	}
}

func sha256hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
