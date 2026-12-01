package gitlab

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// ErrRegistryDisabled is returned for a project whose container registry is off.
var ErrRegistryDisabled = errors.New("container registry is disabled for this project")

// ErrNoAccess is returned when GitLab answers a registry query with null: the
// token's user may not read container images there. GitLab answers 200 with
// null instead of 403 and gives no reason, so the text says only what is known.
var ErrNoAccess = errors.New("insufficient permissions")

// ListTagsOptions filters and sorts one page of image tags. The default order
// is newest first; ByName asks for NAME_ASC.
type ListTagsOptions struct {
	Name, After string
	ByName      bool
}

const (
	repositoriesPageSize = 100
	// tagsPageSize is 20, not 100: gitlab.com returns at most 20 tags per page
	// and, when more than 20 are asked for, reports hasNextPage false on a page
	// that has more (checked live 2026-11-29), which would lose the cursor.
	tagsPageSize = 20

	repositoryGIDPrefix = "gid://gitlab/ContainerRepository/"
	sortPublished       = "PUBLISHED_AT_DESC"
	sortByName          = "NAME_ASC"
)

// repositoriesQueryTemplate has {{root}} (project or group) and {{enabled}}
// (Project.containerRegistryEnabled, which groups and older servers lack).
const repositoriesQueryTemplate = `query($p: ID!, $after: String, $name: String) {
  {{root}}(fullPath: $p) {
    {{enabled}}
    containerRepositoriesCount
    containerRepositories(first: {{first}}, after: $after, name: $name, sort: UPDATED_DESC) {
      pageInfo { hasNextPage endCursor }
      nodes { id name path location tagsCount expirationPolicyCleanupStatus createdAt updatedAt project { fullPath } }
    }
  }
}`

// tagsQueryTemplate has {{optional}} for the fields older servers lack.
const tagsQueryTemplate = `query($id: ContainerRepositoryID!, $after: String, $name: String, $sort: ContainerRepositoryTagSort) {
  containerRepository(id: $id) {
    tags(first: {{first}}, after: $after, name: $name, sort: $sort) {
      pageInfo { hasNextPage endCursor }
      nodes { name digest shortRevision totalSize createdAt {{optional}} }
    }
  }
}`

// tagOptionalFields maps a ContainerRepositoryTag field to its selection.
var tagOptionalFields = [][2]string{{"mediaType", "mediaType"}, {"publishedAt", "publishedAt"}}

// buildRepositoriesQuery fills the template for a project or a group; has says
// whether Project has containerRegistryEnabled.
func buildRepositoriesQuery(group, hasEnabled bool) string {
	root, enabled := "project", ""
	if group {
		root = "group"
	} else if hasEnabled {
		enabled = "containerRegistryEnabled"
	}
	r := strings.NewReplacer("{{root}}", root, "{{enabled}}", enabled, "{{first}}", strconv.Itoa(repositoriesPageSize))
	return r.Replace(repositoriesQueryTemplate)
}

// buildTagsQuery selects only the optional tag fields has accepts.
func buildTagsQuery(has func(string) bool) string {
	var sel []string
	for _, f := range tagOptionalFields {
		if has(f[0]) {
			sel = append(sel, f[1])
		}
	}
	r := strings.NewReplacer("{{optional}}", strings.Join(sel, " "), "{{first}}", strconv.Itoa(tagsPageSize))
	return r.Replace(tagsQueryTemplate)
}

type gqlRepositoryScope struct {
	Enabled      *bool `json:"containerRegistryEnabled"`
	Count        int   `json:"containerRepositoriesCount"`
	Repositories *struct {
		PageInfo pageInfo        `json:"pageInfo"`
		Nodes    []gqlRepository `json:"nodes"`
	} `json:"containerRepositories"`
}

type gqlRepository struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Location  string `json:"location"`
	TagsCount int    `json:"tagsCount"`
	Cleanup   string `json:"expirationPolicyCleanupStatus"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	Project   *struct {
		FullPath string `json:"fullPath"`
	} `json:"project"`
}

func (c *client) ListImageRepositories(ctx context.Context, s model.Scope, name, after string) (model.Page[model.ImageRepository], error) {
	if !s.Group {
		c.typeFieldsMany(ctx, "Project", "ContainerRepositoryTag")
	}
	vars := map[string]any{"p": s.Path}
	if name != "" {
		vars["name"] = name
	}
	if after != "" {
		vars["after"] = after
	}
	var data struct {
		Project *gqlRepositoryScope `json:"project"`
		Group   *gqlRepositoryScope `json:"group"`
	}
	build := func() string {
		hasEnabled := !s.Group && c.fieldFilter(ctx, "Project")("containerRegistryEnabled")
		return buildRepositoriesQuery(s.Group, hasEnabled)
	}
	if err := c.graphqlOptional(ctx, build, vars, &data); err != nil {
		return model.Page[model.ImageRepository]{}, err
	}
	scope, kind := data.Project, "project"
	if s.Group {
		scope, kind = data.Group, "group"
	}
	if scope == nil {
		return model.Page[model.ImageRepository]{}, notFound("%s %q not found or not accessible", kind, s.Path)
	}
	if scope.Enabled != nil && !*scope.Enabled {
		return model.Page[model.ImageRepository]{}, ErrRegistryDisabled
	}
	if scope.Repositories == nil {
		return model.Page[model.ImageRepository]{}, ErrNoAccess
	}
	nodes := scope.Repositories.Nodes
	if len(nodes) > repositoriesPageSize {
		nodes = nodes[:repositoriesPageSize]
	}
	page := model.Page[model.ImageRepository]{Total: max(scope.Count, 0)}
	for _, n := range nodes {
		page.Items = append(page.Items, toImageRepository(n))
	}
	if scope.Repositories.PageInfo.HasNextPage {
		page.Next = scope.Repositories.PageInfo.EndCursor
	}
	return page, nil
}

func toImageRepository(n gqlRepository) model.ImageRepository {
	r := model.ImageRepository{
		ID:        textsafe.Ident(n.ID),
		Location:  textsafe.Ident(n.Location),
		Cleanup:   enumText(n.Cleanup),
		Tags:      max(n.TagsCount, 0),
		CreatedAt: parseTime(n.CreatedAt),
		UpdatedAt: parseTime(n.UpdatedAt),
	}
	project := ""
	if n.Project != nil {
		project = n.Project.FullPath
	}
	r.ProjectPath = textsafe.Ident(project)
	r.Name = textsafe.Ident(repositoryName(n.Path, project))
	return r
}

// repositoryName is the repository path below its project. The root
// repository has the project's path itself; it is named after the project's
// last segment.
func repositoryName(path, project string) string {
	if project == "" {
		return path
	}
	if path == project {
		return project[strings.LastIndex(project, "/")+1:]
	}
	return strings.TrimPrefix(path, project+"/")
}

type gqlTag struct {
	Name          string  `json:"name"`
	Digest        string  `json:"digest"`
	ShortRevision string  `json:"shortRevision"`
	TotalSize     *string `json:"totalSize"`
	MediaType     string  `json:"mediaType"`
	CreatedAt     string  `json:"createdAt"`
	PublishedAt   string  `json:"publishedAt"`
}

var digestRE = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func (c *client) ListImageTags(ctx context.Context, repositoryID string, opt ListTagsOptions) (model.Page[model.ImageTag], error) {
	if !validRepositoryID(repositoryID) {
		return model.Page[model.ImageTag]{}, notFound("image repository %q not found", textsafe.Ident(repositoryID))
	}
	has := c.tagFieldFilter(ctx)
	query, sort := tagsQuery(has, opt)
	data, err := c.queryTags(ctx, repositoryID, opt, query, sort)
	if opt.After == "" && c.learnMissing(query, err) {
		// Without publishedAt the order changes too, so the first page is asked
		// again; on a later page the cursor would not fit and the error stays.
		query, sort = tagsQuery(has, opt)
		data, err = c.queryTags(ctx, repositoryID, opt, query, sort)
	}
	if err != nil && sort == sortPublished && tagSortRejectedBy(err) {
		// This server does not know the sort value. Remember it, so later
		// pages sort by name from the start. A cursor made for the published
		// order is not valid for the name order: return the error then.
		c.tagSortRejected.Store(true)
		if opt.After != "" {
			return model.Page[model.ImageTag]{}, err
		}
		query, sort = tagsQuery(has, opt)
		data, err = c.queryTags(ctx, repositoryID, opt, query, sort)
	}
	if err != nil {
		return model.Page[model.ImageTag]{}, err
	}
	if data.Repository == nil {
		return model.Page[model.ImageTag]{}, ErrNoAccess
	}
	conn := data.Repository.Tags
	nodes := conn.Nodes
	if len(nodes) > tagsPageSize {
		nodes = nodes[:tagsPageSize]
	}
	page := model.Page[model.ImageTag]{}
	for _, n := range nodes {
		page.Items = append(page.Items, toImageTag(n))
	}
	if conn.PageInfo.HasNextPage {
		page.Next = conn.PageInfo.EndCursor
	}
	return page, nil
}

// tagFieldFilter says which optional tag fields to select: those this server
// has, and never publishedAt once the server has refused its sort.
func (c *client) tagFieldFilter(ctx context.Context) func(string) bool {
	has := c.fieldFilter(ctx, "ContainerRepositoryTag")
	return func(f string) bool {
		if f == "publishedAt" && c.tagSortRejected.Load() {
			return false
		}
		return has(f)
	}
}

// tagSortRejectedBy reports whether err says the server does not know the tag
// sort enum or its PUBLISHED_AT_DESC value. Other errors (permissions, server
// faults) would not clear by sorting differently.
func tagSortRejectedBy(err error) bool {
	var gqlErr *GraphQLError
	if !errors.As(err, &gqlErr) {
		return false
	}
	for _, msg := range gqlErr.Messages {
		if strings.Contains(msg, "ContainerRepositoryTagSort") || strings.Contains(msg, sortPublished) {
			return true
		}
	}
	return false
}

// validRepositoryID accepts only the global id of a container repository.
func validRepositoryID(id string) bool {
	n, ok := strings.CutPrefix(id, repositoryGIDPrefix)
	if !ok || n == "" {
		return false
	}
	for _, r := range n {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

type tagsData struct {
	Repository *struct {
		Tags struct {
			PageInfo pageInfo `json:"pageInfo"`
			Nodes    []gqlTag `json:"nodes"`
		} `json:"tags"`
	} `json:"containerRepository"`
}

// tagsQuery is the query for the fields this server has, and the order that
// goes with it.
func tagsQuery(has func(string) bool, opt ListTagsOptions) (query, sort string) {
	sort = sortPublished
	if opt.ByName || !has("publishedAt") {
		sort = sortByName
	}
	return buildTagsQuery(has), sort
}

func (c *client) queryTags(ctx context.Context, id string, opt ListTagsOptions, query, sort string) (tagsData, error) {
	vars := map[string]any{"id": id, "sort": sort}
	if opt.Name != "" {
		vars["name"] = opt.Name
	}
	if opt.After != "" {
		vars["after"] = opt.After
	}
	var data tagsData
	err := c.graphql(ctx, query, vars, &data)
	return data, err
}

func toImageTag(n gqlTag) model.ImageTag {
	t := model.ImageTag{
		Name:        textsafe.Ident(n.Name),
		Revision:    hexOnly(textsafe.Text(n.ShortRevision)),
		Kind:        tagKind(n.MediaType),
		Size:        tagSize(n.TotalSize),
		PublishedAt: parseTime(n.PublishedAt),
	}
	if t.PublishedAt.IsZero() {
		t.PublishedAt = parseTime(n.CreatedAt)
	}
	if digestRE.MatchString(n.Digest) {
		t.Digest = n.Digest
	}
	return t
}

// tagSize parses the BigInt string totalSize; anything else is unknown (-1).
func tagSize(s *string) int64 {
	if s == nil {
		return -1
	}
	n, err := strconv.ParseInt(*s, 10, 64)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

// hexOnly keeps lower-case hex characters, so a revision is safe to draw.
func hexOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'f' {
			return r
		}
		return -1
	}, strings.ToLower(s))
}

// tagKind names the manifest: an index or manifest list holds several
// platforms, other known manifests one image.
func tagKind(mediaType string) string {
	switch mediaType {
	case "application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json":
		return "multi-arch"
	case "application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
		"application/vnd.docker.distribution.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v1+prettyjws":
		return "image"
	}
	return "-"
}
