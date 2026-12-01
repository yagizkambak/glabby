package gitlab

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// ListPackagesOptions filters one page of packages. Type is a lower-case
// package type ("npm"); Name matches package names on the server.
type ListPackagesOptions struct{ Type, Name, After string }

const (
	// packagesPageSize is the page size asked for, and the cap on what is read:
	// GitLab clamps larger pages to 100.
	packagesPageSize = 100
	maxPackageTags   = 20
)

var (
	// packageIDRE is the global id of a package of any format: digits only
	// after the last slash, short enough for an int64.
	packageIDRE     = regexp.MustCompile(`^gid://gitlab/Packages::(?:[A-Za-z0-9]+::)*Package/[0-9]{1,18}$`)
	packageFileIDRE = regexp.MustCompile(`^gid://gitlab/Packages::PackageFile/([0-9]{1,18})$`)
	projectIDRE     = regexp.MustCompile(`^gid://gitlab/Project/([0-9]{1,18})$`)
	packageTypeRE   = regexp.MustCompile(`^[A-Za-z][A-Za-z_]{0,31}$`)

	errBadPackage = errors.New("download package file: invalid package or file")
)

// packagesQueryTemplate has {{root}} (project or group) and {{optional}}, the
// package fields an older server may lack.
const packagesQueryTemplate = `query($p: ID!, $after: String, $type: PackageTypeEnum, $name: String) {
  {{root}}(fullPath: $p) {
    packages(first: {{first}}, after: $after, sort: CREATED_DESC, packageType: $type, packageName: $name) {
      count
      pageInfo { hasNextPage endCursor }
      nodes { id name version packageType createdAt project { id fullPath } {{optional}} }
    }
  }
}`

// packageOptional maps a field of Package (and PackageDetailsType) to its selection.
var packageOptional = [][2]string{
	{"status", "status"},
	{"statusMessage", "statusMessage"},
	{"tags", "tags { nodes { name } }"},
	{"pipelines", "pipelines(first: 1) { nodes { iid ref user { username } } }"},
}

func optionalSelection(fields [][2]string, has func(string) bool) string {
	var sel []string
	for _, f := range fields {
		if has(f[0]) {
			sel = append(sel, f[1])
		}
	}
	return strings.Join(sel, " ")
}

func buildPackagesQuery(group bool, has func(string) bool) string {
	root := "project"
	if group {
		root = "group"
	}
	r := strings.NewReplacer("{{root}}", root, "{{first}}", strconv.Itoa(packagesPageSize),
		"{{optional}}", optionalSelection(packageOptional, has))
	return r.Replace(packagesQueryTemplate)
}

// packageSchemaTypes are introspected together, in one request, by the first
// package call so later ones hit the cache.
var packageSchemaTypes = []string{"Package", "PackageDetailsType", "PackageFile", "HelmFileMetadata"}

// fieldFilter says which optional fields of a server type to select: those
// the server has, or all when its schema cannot be read, without those it
// answered do not exist (see learnMissing). A permission or a transient failure
// narrows nothing, so it cannot be mistaken for an older server.
func (c *client) fieldFilter(ctx context.Context, typ string) func(string) bool {
	fields, ok := c.typeFields(ctx, typ)
	return func(f string) bool { return (!ok || fields[f]) && !c.isMissing(typ, f) }
}

type gqlPackage struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Version       *string `json:"version"`
	PackageType   string  `json:"packageType"`
	Status        string  `json:"status"`
	StatusMessage *string `json:"statusMessage"`
	CreatedAt     string  `json:"createdAt"`
	Project       *struct {
		ID       string `json:"id"`
		FullPath string `json:"fullPath"`
	} `json:"project"`
	Tags *struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"tags"`
	Pipelines *struct {
		Nodes []struct {
			IID  string `json:"iid"`
			Ref  string `json:"ref"`
			User *struct {
				Username string `json:"username"`
			} `json:"user"`
		} `json:"nodes"`
	} `json:"pipelines"`
}

type gqlPackageScope struct {
	Packages *struct {
		Count    int          `json:"count"`
		PageInfo pageInfo     `json:"pageInfo"`
		Nodes    []gqlPackage `json:"nodes"`
	} `json:"packages"`
}

func (c *client) ListPackages(ctx context.Context, s model.Scope, opt ListPackagesOptions) (model.Page[model.Package], error) {
	vars := map[string]any{"p": s.Path}
	if opt.Type != "" {
		if !packageTypeRE.MatchString(opt.Type) {
			return model.Page[model.Package]{}, fmt.Errorf("list packages: invalid package type %q", textsafe.Ident(opt.Type))
		}
		vars["type"] = strings.ToUpper(opt.Type)
	}
	if opt.Name != "" {
		vars["name"] = opt.Name
	}
	if opt.After != "" {
		vars["after"] = opt.After
	}
	var data struct {
		Project *gqlPackageScope `json:"project"`
		Group   *gqlPackageScope `json:"group"`
	}
	c.typeFieldsMany(ctx, packageSchemaTypes...)
	build := func() string { return buildPackagesQuery(s.Group, c.fieldFilter(ctx, "Package")) }
	if err := c.graphqlOptional(ctx, build, vars, &data); err != nil {
		return model.Page[model.Package]{}, err
	}
	scope, kind := data.Project, "project"
	if s.Group {
		scope, kind = data.Group, "group"
	}
	if scope == nil {
		return model.Page[model.Package]{}, notFound("%s %q not found or not accessible", kind, s.Path)
	}
	if scope.Packages == nil {
		return model.Page[model.Package]{}, nil
	}
	nodes := scope.Packages.Nodes
	if len(nodes) > packagesPageSize {
		nodes = nodes[:packagesPageSize]
	}
	page := model.Page[model.Package]{Total: max(scope.Packages.Count, 0)}
	for _, n := range nodes {
		if p, ok := toPackage(n); ok {
			page.Items = append(page.Items, p)
		}
	}
	if scope.Packages.PageInfo.HasNextPage {
		page.Next = scope.Packages.PageInfo.EndCursor
	}
	return page, nil
}

// toPackage decodes one package; ok is false for a node whose id is not a
// package id, which could not be opened or downloaded.
func toPackage(n gqlPackage) (model.Package, bool) {
	if !packageIDRE.MatchString(n.ID) {
		return model.Package{}, false
	}
	p := model.Package{
		ID:        n.ID,
		Name:      textsafe.Ident(n.Name),
		Type:      enumText(n.PackageType),
		Status:    enumText(n.Status),
		CreatedAt: parseTime(n.CreatedAt),
	}
	if n.Version != nil {
		p.Version = textsafe.Ident(*n.Version)
	}
	if n.StatusMessage != nil {
		p.StatusText = textsafe.Text(*n.StatusMessage)
	}
	if n.Project != nil {
		p.ProjectPath = textsafe.Ident(n.Project.FullPath)
		if m := projectIDRE.FindStringSubmatch(n.Project.ID); m != nil {
			p.ProjectID, _ = strconv.Atoi(m[1])
		}
	}
	p.Tags = packageTags(n)
	if n.Pipelines != nil && len(n.Pipelines.Nodes) > 0 {
		pl := n.Pipelines.Nodes[0]
		p.PipelineIID, _ = strconv.Atoi(pl.IID)
		p.PipelineIID = max(p.PipelineIID, 0)
		p.Ref = textsafe.Ident(pl.Ref)
		if pl.User != nil {
			p.Author = textsafe.Ident(pl.User.Username)
		}
	}
	return p, true
}

func packageTags(n gqlPackage) []string {
	if n.Tags == nil {
		return nil
	}
	var tags []string
	for _, t := range n.Tags.Nodes {
		if name := textsafe.Ident(t.Name); name != "" && len(tags) < maxPackageTags {
			tags = append(tags, name)
		}
	}
	return tags
}
