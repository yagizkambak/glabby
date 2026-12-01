package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const (
	runnersPageSize        = 100
	defaultRunnerJobsLimit = 20
)

// InstanceRunnerCounter counts online instance runners on demand.
type InstanceRunnerCounter interface {
	CountInstanceRunners(ctx context.Context, project string) (int, error)
}

// runnersQueryTemplate has {{optional}} for fields older servers lack
// (CiRunner.managers, CiRunner.jobExecutionStatus). The @skip flags let one
// connection finish while the other keeps paging.
const runnersQueryTemplate = `query($path: ID!, $first: Int = 100, $pAfter: String, $gAfter: String, $pDone: Boolean = false, $gDone: Boolean = false) {
  project(fullPath: $path) {
    projectRunners: runners(type: PROJECT_TYPE, first: $first, after: $pAfter) @skip(if: $pDone) {
      pageInfo { hasNextPage endCursor }
      nodes { ...RunnerFields }
    }
    groupRunners: runners(type: GROUP_TYPE, first: $first, after: $gAfter) @skip(if: $gDone) {
      pageInfo { hasNextPage endCursor }
      nodes { ...RunnerFields }
    }
  }
}
fragment RunnerFields on CiRunner {
  id description tagList contactedAt paused status runnerType
  {{optional}}
}`

func runnerOptionalFields() [][2]string {
	return [][2]string{
		{"jobExecutionStatus", "jobExecutionStatus"},
		{"managers", "managers { nodes { status version platformName architectureName executorName } }"},
	}
}

// runnersQuery selects only the CiRunner fields this server has; when the
// schema cannot be read it selects all of them.
func (c *client) runnersQuery(ctx context.Context) string {
	return buildRunnersQuery(c.fieldFilter(ctx, "CiRunner"))
}

// buildRunnersQuery fills the runners template with the optional fields has accepts.
func buildRunnersQuery(has func(string) bool) string {
	var sel []string
	for _, f := range runnerOptionalFields() {
		if has(f[0]) {
			sel = append(sel, f[1])
		}
	}
	return strings.Replace(runnersQueryTemplate, "{{optional}}", strings.Join(sel, "\n  "), 1)
}

// maxRunnerRequests caps ListRunners paging; past it the call returns an error.
const maxRunnerRequests = 50

type gqlRunnerPage struct {
	PageInfo pageInfo    `json:"pageInfo"`
	Nodes    []gqlRunner `json:"nodes"`
}

type gqlRunner struct {
	ID                 string     `json:"id"`
	Description        string     `json:"description"`
	TagList            []string   `json:"tagList"`
	ContactedAt        *time.Time `json:"contactedAt"`
	Paused             bool       `json:"paused"`
	Status             string     `json:"status"`
	JobExecutionStatus string     `json:"jobExecutionStatus"`
	RunnerType         string     `json:"runnerType"`
	Managers           struct {
		Nodes []struct {
			Status           string `json:"status"`
			Version          string `json:"version"`
			PlatformName     string `json:"platformName"`
			ArchitectureName string `json:"architectureName"`
			ExecutorName     string `json:"executorName"`
		} `json:"nodes"`
	} `json:"managers"`
}

// ListRunners returns the project and group runners with one GraphQL request
// (two aliased connections). A connection with another page is paged on its
// own; a finished one is skipped in later requests.
func (c *client) ListRunners(ctx context.Context, project string) ([]model.Runner, error) {
	build := func() string { return c.runnersQuery(ctx) }
	query := build()
	p := &runnerPager{
		vars: map[string]any{"path": project, "first": runnersPageSize},
		seen: make(map[int]struct{}),
	}
	pDone, gDone := false, false
	for req := 0; !pDone || !gDone; req++ {
		if req >= maxRunnerRequests {
			return nil, fmt.Errorf("list runners: more than %d pages", maxRunnerRequests)
		}
		var data struct {
			Project *struct {
				ProjectRunners *gqlRunnerPage `json:"projectRunners"`
				GroupRunners   *gqlRunnerPage `json:"groupRunners"`
			} `json:"project"`
		}
		if err := c.graphqlOptionalPage(ctx, &query, build, p.vars, &data); err != nil {
			return nil, fmt.Errorf("list runners: %w", err)
		}
		if data.Project == nil {
			return nil, notFound("list runners: project %q not found", project)
		}
		p.advance(data.Project.ProjectRunners, &pDone, "pAfter", "pDone")
		p.advance(data.Project.GroupRunners, &gDone, "gAfter", "gDone")
	}
	return p.result(), nil
}

// runnerPager collects runners from the two aliased connections, deduplicated
// by ID, and tracks the cursor variables for the next request.
type runnerPager struct {
	vars      map[string]any
	seen      map[int]struct{}
	out       []model.Runner
	truncated bool
}

// advance adds one connection's page and either sets its next cursor or marks
// it done.
func (p *runnerPager) advance(page *gqlRunnerPage, done *bool, cursorVar, doneVar string) {
	if *done {
		return
	}
	if page == nil {
		p.finish(done, doneVar)
		return
	}
	p.add(page.Nodes)
	// An empty or repeated cursor would loop forever: treat it as the end.
	if cur := page.PageInfo.EndCursor; page.PageInfo.HasNextPage && cur != "" && p.vars[cursorVar] != cur {
		p.vars[cursorVar] = cur
		return
	}
	// hasNextPage with no usable cursor: the rest cannot be fetched.
	p.truncated = p.truncated || page.PageInfo.HasNextPage
	p.finish(done, doneVar)
}

func (p *runnerPager) finish(done *bool, doneVar string) {
	*done = true
	p.vars[doneVar] = true
}

func (p *runnerPager) add(nodes []gqlRunner) {
	for _, n := range nodes {
		r, ok := mapGQLRunner(n)
		if !ok {
			continue
		}
		if _, dup := p.seen[r.ID]; dup {
			continue
		}
		p.seen[r.ID] = struct{}{}
		p.out = append(p.out, r)
	}
}

// result returns the runners, each flagged when the list was cut short.
func (p *runnerPager) result() []model.Runner {
	if p.truncated {
		for i := range p.out {
			p.out[i].Truncated = true
		}
	}
	return p.out
}

// mapGQLRunner converts a node; ok is false when its global ID has no
// numeric tail.
func mapGQLRunner(n gqlRunner) (model.Runner, bool) {
	id, err := strconv.Atoi(n.ID[strings.LastIndex(n.ID, "/")+1:])
	if err != nil {
		return model.Runner{}, false
	}
	r := model.Runner{
		ID:          id,
		Description: textsafe.Text(n.Description),
		Type:        enumText(n.RunnerType),
		Status:      enumText(n.Status),
		Paused:      n.Paused,
		// Older servers report RUNNING where current ones report ACTIVE.
		Busy: n.JobExecutionStatus == "ACTIVE" || n.JobExecutionStatus == "RUNNING",
		Tags: sanitizeAll(n.TagList),
	}
	if n.ContactedAt != nil {
		r.ContactedAt = *n.ContactedAt
	}
	if len(n.Managers.Nodes) > 0 {
		m := n.Managers.Nodes[0]
		for _, cand := range n.Managers.Nodes {
			if cand.Status == "ONLINE" {
				m = cand
				break
			}
		}
		r.Version, r.Executor = textsafe.Text(m.Version), textsafe.Text(m.ExecutorName)
		r.Platform = textsafe.Text(m.PlatformName)
		if m.PlatformName != "" && m.ArchitectureName != "" {
			r.Platform += "/" + textsafe.Text(m.ArchitectureName)
		}
	}
	return r, true
}

// CountInstanceRunners counts online instance runners via the X-Total header.
// Uses the project-scoped endpoint when project is set because /runners/all is
// admin-only (403 for regular members on gitlab.com).
func (c *client) CountInstanceRunners(ctx context.Context, project string) (int, error) {
	opt := struct {
		Type    string `url:"type"`
		Status  string `url:"status"`
		PerPage int    `url:"per_page"`
	}{
		Type:    "instance_type",
		Status:  "online",
		PerPage: 1,
	}
	endpoint := "runners/all"
	if project != "" {
		endpoint = fmt.Sprintf("projects/%s/runners", gl.PathEscape(project))
	}
	req, err := c.rest.NewRequest(
		http.MethodGet,
		endpoint,
		opt,
		[]gl.RequestOptionFunc{gl.WithContext(ctx)},
	)
	if err != nil {
		return 0, fmt.Errorf("count instance runners: %w", err)
	}
	var discard []jsonRaw
	resp, err := c.rest.Do(req, &discard)
	if err != nil {
		return 0, fmt.Errorf("count instance runners: %w", err)
	}
	if resp == nil || resp.Response == nil {
		return 0, nil
	}
	hdr := resp.Header.Get("X-Total")
	if hdr == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(hdr)
	if err != nil {
		return 0, fmt.Errorf("count instance runners: invalid X-Total %q: %w", hdr, err)
	}
	return n, nil
}

type jsonRaw struct{}

func (c *client) RunnerJobs(ctx context.Context, runnerID int, limit int) ([]model.ProjectJob, error) {
	if limit <= 0 {
		limit = defaultRunnerJobsLimit
	}
	opt := struct {
		PerPage int    `url:"per_page"`
		OrderBy string `url:"order_by"`
		Sort    string `url:"sort"`
	}{
		PerPage: limit,
		OrderBy: "id",
		Sort:    "desc",
	}
	req, err := c.rest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("runners/%d/jobs", runnerID),
		opt,
		[]gl.RequestOptionFunc{gl.WithContext(ctx)},
	)
	if err != nil {
		return nil, fmt.Errorf("runner jobs: %w", err)
	}

	var raw []struct {
		ID             int      `json:"id"`
		Name           string   `json:"name"`
		Stage          string   `json:"stage"`
		Status         string   `json:"status"`
		Ref            string   `json:"ref"`
		Duration       float64  `json:"duration"`
		QueuedDuration float64  `json:"queued_duration"`
		Coverage       *float64 `json:"coverage"`
		AllowFailure   bool     `json:"allow_failure"`
		FailureReason  string   `json:"failure_reason"`
		CreatedAt      string   `json:"created_at"`
		StartedAt      string   `json:"started_at"`
		Pipeline       *struct {
			IID int `json:"iid"`
		} `json:"pipeline"`
	}
	if _, err := c.rest.Do(req, &raw); err != nil {
		return nil, fmt.Errorf("runner jobs: %w", err)
	}

	out := make([]model.ProjectJob, 0, len(raw))
	for _, r := range raw {
		pj := model.ProjectJob{
			Job: model.Job{
				ID:             r.ID,
				Name:           textsafe.Text(r.Name),
				Stage:          textsafe.Text(r.Stage),
				Status:         toStatus(r.Status),
				Duration:       time.Duration(r.Duration * float64(time.Second)),
				QueuedDuration: time.Duration(r.QueuedDuration * float64(time.Second)),
				AllowFailure:   r.AllowFailure,
			},
			Ref:           textsafe.Ident(r.Ref),
			FailureReason: enumText(r.FailureReason),
		}
		if r.Coverage != nil {
			pj.Coverage = *r.Coverage
			pj.HasCoverage = true
		}
		pj.StartedAt = parseTime(r.StartedAt)
		pj.CreatedAt = parseTime(r.CreatedAt)
		if r.Pipeline != nil {
			pj.PipelineIID = r.Pipeline.IID
		}
		out = append(out, pj)
	}
	return out, nil
}

func (c *client) SetRunnerPaused(ctx context.Context, runnerID int, paused bool) error {
	_, _, err := c.rest.Runners.UpdateRunnerDetails(int64(runnerID), &gl.UpdateRunnerDetailsOptions{
		Paused: gl.Ptr(paused),
	}, gl.WithContext(ctx))
	return wrapWriteError("update runner", err)
}
