package gitlab

import (
	"context"
	"strconv"
	"strings"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const pipelinesQuery = `query($p: ID!, $n: Int, $ref: String, $st: PipelineStatusEnum, $src: String, $u: String, $after: String) {
  project(fullPath: $p) {
    pipelines(first: $n, ref: $ref, status: $st, source: $src, username: $u, after: $after) {
      nodes {
        id iid status ref sha source duration createdAt
        commit { title }
        user { username }
        stages { nodes { name status } }
      }
      pageInfo { endCursor hasNextPage }
    }
  }
}`

type pipelinesData struct {
	Project *struct {
		Pipelines struct {
			Nodes    []pipelineNode `json:"nodes"`
			PageInfo pageInfo       `json:"pageInfo"`
		} `json:"pipelines"`
	} `json:"project"`
}

type pipelineNode struct {
	ID        string                     `json:"id"`
	IID       string                     `json:"iid"`
	Status    string                     `json:"status"`
	Ref       string                     `json:"ref"`
	SHA       string                     `json:"sha"`
	Source    string                     `json:"source"`
	Duration  *int                       `json:"duration"`
	CreatedAt string                     `json:"createdAt"`
	Commit    *struct{ Title string }    `json:"commit"`
	User      *struct{ Username string } `json:"user"`
	Stages    struct {
		Nodes []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"nodes"`
	} `json:"stages"`
}

func (c *client) ListPipelines(ctx context.Context, project string, opt ListPipelinesOptions) (model.Page[model.Pipeline], error) {
	n := opt.First
	if n == 0 {
		n = 20
	}
	vars := map[string]any{"p": project, "n": n}
	if opt.Ref != "" {
		vars["ref"] = opt.Ref
	}
	if opt.Status != "" {
		vars["st"] = strings.ToUpper(string(opt.Status))
	}
	if opt.Source != "" {
		vars["src"] = opt.Source
	}
	if opt.Username != "" {
		vars["u"] = opt.Username
	}
	if opt.After != "" {
		vars["after"] = opt.After
	}
	var data pipelinesData
	if err := c.graphql(ctx, pipelinesQuery, vars, &data); err != nil {
		return model.Page[model.Pipeline]{}, err
	}
	if data.Project == nil {
		return model.Page[model.Pipeline]{}, notFound("project %q not found or not accessible", project)
	}
	out := make([]model.Pipeline, 0, len(data.Project.Pipelines.Nodes))
	for _, nd := range data.Project.Pipelines.Nodes {
		out = append(out, c.toPipeline(nd))
	}
	page := model.Page[model.Pipeline]{Items: out}
	if pi := data.Project.Pipelines.PageInfo; pi.HasNextPage {
		page.Next = pi.EndCursor
	}
	return page, nil
}

func (*client) toPipeline(nd pipelineNode) model.Pipeline {
	p := model.Pipeline{
		ID:     gidNumber(nd.ID),
		Status: toStatus(nd.Status),
		Ref:    textsafe.Ident(nd.Ref),
		SHA:    nd.SHA,
		Source: enumText(nd.Source),
	}
	p.IID, _ = strconv.Atoi(nd.IID)
	p.SHA = shortSHA(p.SHA)
	if nd.Duration != nil {
		p.Duration = time.Duration(*nd.Duration) * time.Second
	}
	p.CreatedAt = parseTime(nd.CreatedAt)
	if nd.Commit != nil {
		p.Title = textsafe.Text(nd.Commit.Title)
	}
	if nd.User != nil {
		p.Author = textsafe.Ident(nd.User.Username)
	}
	for _, s := range nd.Stages.Nodes {
		p.Stages = append(p.Stages, model.StageSummary{Name: textsafe.Text(s.Name), Status: toStatus(s.Status)})
	}
	return p
}

// gidNumber extracts the trailing integer of a GraphQL global ID.
func gidNumber(gid string) int {
	i := strings.LastIndex(gid, "/")
	n, _ := strconv.Atoi(gid[i+1:])
	return n
}
