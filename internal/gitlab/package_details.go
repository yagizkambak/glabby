package gitlab

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// maxSHA256Text bounds a listed checksum. A real one has 64 characters; a
// longer or malformed one is kept (so the download fails) but never unbounded.
const maxSHA256Text = 128

// packageQueryTemplate has {{optional}} (see packageOptional) and
// {{fileOptional}}, the PackageFile fields an older server may lack.
const packageQueryTemplate = `query($id: PackagesPackageID!) {
  package(id: $id) {
    id name version packageType createdAt project { id fullPath } {{optional}}
    versions(first: {{first}}) {
      pageInfo { hasNextPage }
      nodes { id version createdAt }
    }
    packageFiles(first: {{first}}) {
      pageInfo { hasNextPage }
      nodes { id fileName size {{fileOptional}} }
    }
  }
}`

// packageFileFields says which optional PackageFile selections the server has.
type packageFileFields struct{ sha256, helmChannel bool }

func (f packageFileFields) selection() string {
	var sel []string
	if f.sha256 {
		sel = append(sel, "fileSha256")
	}
	if f.helmChannel {
		sel = append(sel, "fileMetadata { ... on HelmFileMetadata { channel } }")
	}
	return strings.Join(sel, " ")
}

func buildPackageQuery(has func(string) bool, file packageFileFields) string {
	r := strings.NewReplacer("{{first}}", strconv.Itoa(packagesPageSize),
		"{{optional}}", optionalSelection(packageOptional, has),
		"{{fileOptional}}", file.selection())
	return r.Replace(packageQueryTemplate)
}

// fileFields asks the schema about PackageFile and HelmFileMetadata. The Helm
// fragment is left out when the schema is readable and lacks the type or its
// channel (a fragment on an unknown type fails the whole query). With no
// readable schema it stays: without it a beta chart would look stable.
func (c *client) fileFields(ctx context.Context) packageFileFields {
	has := c.fieldFilter(ctx, "PackageFile")
	_, readable := c.typeFields(ctx, "PackageFile")
	helm, known := c.typeFields(ctx, "HelmFileMetadata")
	channel := !readable
	if known {
		channel = helm["channel"]
	}
	channel = channel && !c.isMissing("HelmFileMetadata", "channel")
	return packageFileFields{sha256: has("fileSha256"), helmChannel: channel && has("fileMetadata")}
}

type gqlVersions struct {
	PageInfo pageInfo `json:"pageInfo"`
	Nodes    []struct {
		ID        string  `json:"id"`
		Version   *string `json:"version"`
		CreatedAt string  `json:"createdAt"`
	} `json:"nodes"`
}

type gqlPackageFiles struct {
	PageInfo pageInfo `json:"pageInfo"`
	Nodes    []struct {
		ID           string `json:"id"`
		FileName     string `json:"fileName"`
		Size         string `json:"size"`
		FileSha256   string `json:"fileSha256"`
		FileMetadata *struct {
			Channel string `json:"channel"`
		} `json:"fileMetadata"`
	} `json:"nodes"`
}

type gqlPackageDetails struct {
	gqlPackage
	Versions     *gqlVersions     `json:"versions"`
	PackageFiles *gqlPackageFiles `json:"packageFiles"`
}

func (c *client) GetPackage(ctx context.Context, id string) (model.PackageDetails, error) {
	if !packageIDRE.MatchString(id) {
		return model.PackageDetails{}, notFound("package %q not found", textsafe.Ident(id))
	}
	c.typeFieldsMany(ctx, packageSchemaTypes...)
	build := func() string {
		return buildPackageQuery(c.fieldFilter(ctx, "PackageDetailsType"), c.fileFields(ctx))
	}
	var data struct {
		Package *gqlPackageDetails `json:"package"`
	}
	if err := c.graphqlOptional(ctx, build, map[string]any{"id": id}, &data); err != nil {
		return model.PackageDetails{}, err
	}
	if data.Package == nil {
		return model.PackageDetails{}, notFound("package %q not found or not accessible", id)
	}
	p, ok := toPackage(data.Package.gqlPackage)
	if !ok {
		return model.PackageDetails{}, notFound("package %q not found", textsafe.Ident(id))
	}
	d := model.PackageDetails{Package: p}
	d.Versions, d.MoreVersions = packageVersions(p, data.Package.Versions)
	d.Files, d.MoreFiles = packageFiles(data.Package.PackageFiles)
	return d, nil
}

// packageVersions is the package itself plus the server's other versions,
// newest first by creation time, then by numeric id (the server's order is
// arbitrary and leaves the package out). The others are sorted and cut to
// packagesPageSize-1 before the package is added, so neither the newest nor
// the opened package is dropped; more reports a cut.
func packageVersions(self model.Package, v *gqlVersions) ([]model.PackageVersion, bool) {
	own := model.PackageVersion{ID: self.ID, Version: self.Version, CreatedAt: self.CreatedAt}
	if v == nil {
		return []model.PackageVersion{own}, false
	}
	var out []model.PackageVersion
	seen := map[string]bool{self.ID: true}
	for _, n := range v.Nodes {
		if !packageIDRE.MatchString(n.ID) || seen[n.ID] {
			continue
		}
		seen[n.ID] = true
		pv := model.PackageVersion{ID: n.ID, CreatedAt: parseTime(n.CreatedAt)}
		if n.Version != nil {
			pv.Version = textsafe.Ident(*n.Version)
		}
		out = append(out, pv)
	}
	slices.SortFunc(out, newerFirst)
	cut := min(len(out), packagesPageSize-1)
	more := v.PageInfo.HasNextPage || cut < len(out)
	out = append(out[:cut:cut], own)
	slices.SortFunc(out, newerFirst)
	return out, more
}

func newerFirst(a, b model.PackageVersion) int {
	if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
		return c
	}
	return compareIDs(b.ID, a.ID)
}

// compareIDs orders package ids by their number. Ids are validated digits of
// at most 18 characters, so they fit an int64.
func compareIDs(a, b string) int {
	na, _ := strconv.ParseInt(a[strings.LastIndex(a, "/")+1:], 10, 64)
	nb, _ := strconv.ParseInt(b[strings.LastIndex(b, "/")+1:], 10, 64)
	if na != nb {
		return int(min(max(na-nb, -1), 1))
	}
	return strings.Compare(a, b)
}

// packageFiles decodes the files in server order, at most packagesPageSize.
// A SHA-256 is trimmed, lower-cased, made safe to draw and cut to
// maxSHA256Text bytes, and kept even when it is not 64 hex characters:
// dropping it would skip the check, so the download fails with a checksum
// mismatch instead. The Helm channel defaults to "stable".
func packageFiles(f *gqlPackageFiles) ([]model.PackageFile, bool) {
	if f == nil {
		return nil, false
	}
	more := f.PageInfo.HasNextPage || len(f.Nodes) > packagesPageSize
	var out []model.PackageFile
	for _, n := range f.Nodes[:min(len(f.Nodes), packagesPageSize)] {
		m := packageFileIDRE.FindStringSubmatch(n.ID)
		if m == nil {
			continue
		}
		id, _ := strconv.Atoi(m[1])
		size, err := strconv.ParseInt(n.Size, 10, 64)
		if err != nil {
			size = 0
		}
		file := model.PackageFile{
			ID:      id,
			Name:    textsafe.Ident(n.FileName),
			Size:    max(size, 0),
			SHA256:  clipBytes(textsafe.Ident(strings.ToLower(strings.TrimSpace(n.FileSha256))), maxSHA256Text),
			Channel: "stable",
		}
		if n.FileMetadata != nil {
			if ch := textsafe.Ident(n.FileMetadata.Channel); ch != "" {
				file.Channel = ch
			}
		}
		out = append(out, file)
	}
	return out, more
}

// clipBytes cuts s to at most n bytes without splitting a character.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// packageNumericID is the digits after the last slash of a package id.
func packageNumericID(id string) (string, bool) {
	if !packageIDRE.MatchString(id) {
		return "", false
	}
	return id[strings.LastIndex(id, "/")+1:], true
}

// DownloadPackageFile streams one package file. An unknown length with no
// listed size is reported as -1 (unknown), not 0: the receiver reads 0 as a
// known empty file.
func (c *client) DownloadPackageFile(ctx context.Context, p model.Package, f model.PackageFile, limit int64) (ArtifactStream, error) {
	pid, ok := packageNumericID(p.ID)
	if !ok || p.ProjectID <= 0 || f.ID <= 0 {
		return ArtifactStream{}, errBadPackage
	}
	u := fmt.Sprintf("%s/api/v4/projects/%d/packages/%s/package_files/%d/download", c.baseURL, p.ProjectID, pid, f.ID)
	listed := max(f.Size, 0)
	unknown := listed
	if listed == 0 {
		unknown = -1
	}
	return c.streamFile(ctx, "download package file", u, listed, unknown, limit)
}
