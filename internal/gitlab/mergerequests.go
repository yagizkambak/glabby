package gitlab

import (
	"context"
	"strconv"
	"strings"

	gl "gitlab.com/gitlab-org/api/client-go"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const defaultMergeRequestsPageSize = 50

// mergeRequestsQueryTemplate lists MRs; {{optional}} is replaced by the fields
// the server's schema has (see mergeRequestsQuery).
const mergeRequestsQueryTemplate = `query($p: ID!, $state: MergeRequestState, $author: String, $reviewer: String, $labels: [String!], $search: String, $first: Int, $after: String) {
  currentUser { username }
  project(fullPath: $p) {
    mergeRequests(state: $state, authorUsername: $author, reviewerUsername: $reviewer, labels: $labels, search: $search, sort: UPDATED_DESC, first: $first, after: $after) {
      nodes {
        iid title draft
        author { username }
        sourceBranch targetBranch
        headPipeline {
          id iid status ref sha source duration createdAt
          stages { nodes { name status } }
        }
        {{optional}}
        diffStatsSummary { additions deletions fileCount }
        labels { nodes { title } }
        updatedAt
      }
      pageInfo { endCursor hasNextPage }
    }
  }
}`

type mergeRequestsData struct {
	CurrentUser *struct{ Username string } `json:"currentUser"`
	Project     *struct {
		MergeRequests struct {
			Nodes    []mergeRequestNode `json:"nodes"`
			PageInfo pageInfo           `json:"pageInfo"`
		} `json:"mergeRequests"`
	} `json:"project"`
}

type mergeRequestNode struct {
	IID               string                     `json:"iid"`
	Title             string                     `json:"title"`
	Draft             bool                       `json:"draft"`
	Author            *struct{ Username string } `json:"author"`
	SourceBranch      string                     `json:"sourceBranch"`
	TargetBranch      string                     `json:"targetBranch"`
	HeadPipeline      *pipelineNode              `json:"headPipeline"`
	ApprovalsRequired int                        `json:"approvalsRequired"`
	ApprovedBy        *struct {
		Count int `json:"count"`
		Nodes []struct {
			Username string `json:"username"`
		} `json:"nodes"`
	} `json:"approvedBy"`
	DetailedMergeStatus        string `json:"detailedMergeStatus"`
	ResolvableDiscussionsCount *int   `json:"resolvableDiscussionsCount"`
	ResolvedDiscussionsCount   *int   `json:"resolvedDiscussionsCount"`
	SquashOnMerge              bool   `json:"squashOnMerge"`
	SquashReadOnly             bool   `json:"squashReadOnly"`
	ShouldRemoveSourceBranch   *bool  `json:"shouldRemoveSourceBranch"`
	ForceRemoveSourceBranch    *bool  `json:"forceRemoveSourceBranch"`
	DiffStatsSummary           *struct {
		Additions int `json:"additions"`
		Deletions int `json:"deletions"`
		FileCount int `json:"fileCount"`
	} `json:"diffStatsSummary"`
	Labels struct {
		Nodes []struct {
			Title string `json:"title"`
		} `json:"nodes"`
	} `json:"labels"`
	UpdatedAt string `json:"updatedAt"`
}

func (c *client) ListMergeRequests(ctx context.Context, project string, opt ListMergeRequestsOptions) (model.Page[model.MergeRequest], error) {
	first := opt.First
	if first <= 0 {
		first = defaultMergeRequestsPageSize
	}
	vars := mergeRequestVars(project, first, opt)

	var selected map[string]bool
	build := func() (query string) {
		query, selected = c.mergeRequestsQuery(ctx)
		return query
	}
	var data mergeRequestsData
	if err := c.graphqlOptional(ctx, build, vars, &data); err != nil {
		return model.Page[model.MergeRequest]{}, err
	}
	if data.Project == nil {
		return model.Page[model.MergeRequest]{}, notFound("project %q not found or not accessible", project)
	}

	var me string
	if data.CurrentUser != nil {
		me = textsafe.Ident(data.CurrentUser.Username)
	}
	out := make([]model.MergeRequest, 0, len(data.Project.MergeRequests.Nodes))
	for _, nd := range data.Project.MergeRequests.Nodes {
		out = append(out, c.toMergeRequest(nd, me, selected))
	}
	page := model.Page[model.MergeRequest]{Items: out}
	if pi := data.Project.MergeRequests.PageInfo; pi.HasNextPage {
		page.Next = pi.EndCursor
	}
	return page, nil
}

func mergeRequestVars(project string, first int, opt ListMergeRequestsOptions) map[string]any {
	vars := map[string]any{"p": project, "first": first}
	if opt.State != "" {
		st := strings.ToLower(opt.State)
		if st == "open" {
			st = "opened"
		}
		vars["state"] = st
	}
	for key, val := range map[string]string{
		"author":   opt.Author,
		"reviewer": opt.Reviewer,
		"search":   opt.Search,
		"after":    opt.After,
	} {
		if val != "" {
			vars[key] = val
		}
	}
	if opt.Label != "" {
		vars["labels"] = []string{opt.Label}
	}
	return vars
}

func (c *client) toMergeRequest(nd mergeRequestNode, me string, selected map[string]bool) model.MergeRequest {
	approvalsNeeded := -1
	if selected["approvalsRequired"] {
		approvalsNeeded = nd.ApprovalsRequired
	}
	var mergeStatus string
	if selected["detailedMergeStatus"] {
		mergeStatus = enumText(nd.DetailedMergeStatus)
	}
	mr := model.MergeRequest{
		Title:           textsafe.Text(nd.Title),
		Source:          textsafe.Ident(nd.SourceBranch),
		Target:          textsafe.Ident(nd.TargetBranch),
		Draft:           nd.Draft,
		ApprovalsNeeded: approvalsNeeded,
		MergeStatus:     mergeStatus,
		SquashOnMerge:   nd.SquashOnMerge,
		SquashReadOnly:  nd.SquashReadOnly,
	}
	mr.IID, _ = strconv.Atoi(nd.IID)
	if nd.ResolvableDiscussionsCount != nil && nd.ResolvedDiscussionsCount != nil {
		mr.UnresolvedThreads = max(*nd.ResolvableDiscussionsCount-*nd.ResolvedDiscussionsCount, 0)
	}
	if nd.Author != nil {
		mr.Author = textsafe.Ident(nd.Author.Username)
	}
	if nd.HeadPipeline != nil {
		p := c.toPipeline(*nd.HeadPipeline)
		mr.Pipeline = &p
	}
	applyApprovals(&mr, nd, me)
	if nd.ForceRemoveSourceBranch != nil {
		mr.ForceRemoveSourceBranch = *nd.ForceRemoveSourceBranch
	}
	mr.RemoveSourceBranch = mr.ForceRemoveSourceBranch
	if nd.ShouldRemoveSourceBranch != nil && *nd.ShouldRemoveSourceBranch {
		mr.RemoveSourceBranch = true
	}
	if nd.DiffStatsSummary != nil {
		mr.Additions = nd.DiffStatsSummary.Additions
		mr.Deletions = nd.DiffStatsSummary.Deletions
		mr.Files = nd.DiffStatsSummary.FileCount
	}
	for _, l := range nd.Labels.Nodes {
		mr.Labels = append(mr.Labels, textsafe.Text(l.Title))
	}
	mr.UpdatedAt = parseTime(nd.UpdatedAt)
	return mr
}

// applyApprovals fills the approval fields of mr; me marks ApprovedByMe.
func applyApprovals(mr *model.MergeRequest, nd mergeRequestNode, me string) {
	if nd.ApprovedBy == nil {
		return
	}
	mr.ApprovalsGiven = max(nd.ApprovedBy.Count, len(nd.ApprovedBy.Nodes))
	for _, a := range nd.ApprovedBy.Nodes {
		user := textsafe.Ident(a.Username)
		mr.ApprovedBy = append(mr.ApprovedBy, user)
		if me != "" && user == me {
			mr.ApprovedByMe = true
		}
	}
}

func (c *client) ApproveMergeRequest(ctx context.Context, project string, iid int) error {
	_, _, err := c.rest.MergeRequestApprovals.ApproveMergeRequest(project, int64(iid), &gl.ApproveMergeRequestOptions{}, gl.WithContext(ctx))
	return wrapWriteError("approve merge request", err)
}

func (c *client) UnapproveMergeRequest(ctx context.Context, project string, iid int) error {
	_, err := c.rest.MergeRequestApprovals.UnapproveMergeRequest(project, int64(iid), gl.WithContext(ctx))
	return wrapWriteError("unapprove merge request", err)
}

func (c *client) MergeMergeRequest(ctx context.Context, project string, iid int, opt MergeOptions) error {
	req := &gl.AcceptMergeRequestOptions{
		Squash:                   gl.Ptr(opt.Squash),
		ShouldRemoveSourceBranch: gl.Ptr(opt.RemoveSourceBranch),
		//nolint:staticcheck // merge_when_pipeline_succeeds also works on older servers.
		MergeWhenPipelineSucceeds: gl.Ptr(opt.WhenPipelineSucceeds),
	}
	_, _, err := c.rest.MergeRequests.AcceptMergeRequest(project, int64(iid), req, gl.WithContext(ctx))
	return wrapWriteError("merge merge request", err)
}

func (c *client) RebaseMergeRequest(ctx context.Context, project string, iid int) error {
	_, err := c.rest.MergeRequests.RebaseMergeRequest(project, int64(iid), &gl.RebaseMergeRequestOptions{}, gl.WithContext(ctx))
	return wrapWriteError("rebase merge request", err)
}

func (c *client) SetMergeRequestDraft(ctx context.Context, project string, iid int, draft bool) error {
	mr, _, err := c.rest.MergeRequests.GetMergeRequest(project, int64(iid), nil, gl.WithContext(ctx))
	if err != nil {
		return wrapWriteError("get merge request", err)
	}
	// the answer must be the merge request asked for, with a title to keep: an
	// answer of another shape would be written back as an empty or foreign title
	if mr == nil || int(mr.IID) != iid || stripDraftPrefix(mr.Title) == "" {
		return invalidResponse("get merge request")
	}
	title := applyDraftTitle(mr.Title, draft)
	_, _, err = c.rest.MergeRequests.UpdateMergeRequest(project, int64(iid), &gl.UpdateMergeRequestOptions{
		Title: gl.Ptr(title),
	}, gl.WithContext(ctx))
	return wrapWriteError("update merge request", err)
}

func applyDraftTitle(title string, draft bool) string {
	clean := stripDraftPrefix(title)
	if draft {
		return "Draft: " + clean
	}
	return clean
}

func stripDraftPrefix(title string) string {
	s := strings.TrimSpace(title)
	for {
		lower := strings.ToLower(s)
		switch {
		case strings.HasPrefix(lower, "draft:"):
			s = strings.TrimSpace(s[len("draft:"):])
		case strings.HasPrefix(lower, "wip:"):
			s = strings.TrimSpace(s[len("wip:"):])
		case strings.HasPrefix(lower, "[draft]"):
			s = strings.TrimSpace(s[len("[draft]"):])
		case strings.HasPrefix(lower, "[wip]"):
			s = strings.TrimSpace(s[len("[wip]"):])
		default:
			return s
		}
	}
}

// mrOptionalFields are MergeRequest fields that not every GitLab has:
// approvalsRequired is EE-only, and approvedBy, detailedMergeStatus, the
// discussion counts and the squash/remove-branch defaults are missing on older
// self-managed versions. Selecting a field the schema lacks fails the
// whole query, so they are only selected when the schema has them.
func mrOptionalFields() [][2]string {
	return [][2]string{
		{"approvalsRequired", "approvalsRequired"},
		{"approvedBy", "approvedBy { count nodes { username } }"},
		{"detailedMergeStatus", "detailedMergeStatus"},
		{"resolvableDiscussionsCount", "resolvableDiscussionsCount"},
		{"resolvedDiscussionsCount", "resolvedDiscussionsCount"},
		{"squashOnMerge", "squashOnMerge"},
		{"squashReadOnly", "squashReadOnly"},
		{"shouldRemoveSourceBranch", "shouldRemoveSourceBranch"},
		{"forceRemoveSourceBranch", "forceRemoveSourceBranch"},
	}
}

// mergeRequestsQuery builds the MR list query for this server and returns the
// optional fields that were selected. When the schema cannot be read
// (introspection disabled or failing) it selects every field the server has
// not answered to be missing.
func (c *client) mergeRequestsQuery(ctx context.Context) (string, map[string]bool) {
	return buildMRQuery(c.fieldFilter(ctx, "MergeRequest"))
}

// buildMRQuery fills the MR template with the optional fields has accepts and
// reports which ones it selected.
func buildMRQuery(has func(string) bool) (string, map[string]bool) {
	var sel []string
	selected := make(map[string]bool, len(mrOptionalFields()))
	for _, f := range mrOptionalFields() {
		if has(f[0]) {
			sel = append(sel, f[1])
			selected[f[0]] = true
		}
	}
	return strings.Replace(mergeRequestsQueryTemplate, "{{optional}}", strings.Join(sel, "\n        "), 1), selected
}
