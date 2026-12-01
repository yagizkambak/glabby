package gitlab

import (
	"context"

	gl "gitlab.com/gitlab-org/api/client-go"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// schedulesQuery intentionally selects only variable keys (never values) so secret values
// are never requested over the network. GitLab's PipelineSchedule type does not expose a
// pipelines(first: 5) field, so Schedule.History is left empty.
const schedulesQuery = `query($p: ID!) {
  project(fullPath: $p) {
    pipelineSchedules(first: 100) {
      pageInfo { hasNextPage }
      nodes {
        id description cron cronTimezone ref active nextRunAt
        owner { username }
        lastPipeline {
          id iid status ref sha source duration createdAt
          stages { nodes { name status } }
        }
        variables { nodes { key } }
      }
    }
  }
}`

type schedulesData struct {
	Project *struct {
		PipelineSchedules struct {
			PageInfo pageInfo `json:"pageInfo"`
			Nodes    []struct {
				ID           string  `json:"id"`
				Description  string  `json:"description"`
				Cron         string  `json:"cron"`
				CronTimezone string  `json:"cronTimezone"`
				Ref          string  `json:"ref"`
				Active       bool    `json:"active"`
				NextRunAt    *string `json:"nextRunAt"`
				Owner        *struct {
					Username string `json:"username"`
				} `json:"owner"`
				LastPipeline *pipelineNode `json:"lastPipeline"`
				Variables    struct {
					Nodes []struct {
						Key string `json:"key"`
					} `json:"nodes"`
				} `json:"variables"`
			} `json:"nodes"`
		} `json:"pipelineSchedules"`
	} `json:"project"`
}

func (c *client) ListSchedules(ctx context.Context, project string) ([]model.Schedule, error) {
	var data schedulesData
	if err := c.graphql(ctx, schedulesQuery, map[string]any{"p": project}, &data); err != nil {
		return nil, err
	}
	if data.Project == nil {
		return nil, notFound("project %q not found or not accessible", project)
	}

	nodes := data.Project.PipelineSchedules.Nodes
	truncated := data.Project.PipelineSchedules.PageInfo.HasNextPage
	out := make([]model.Schedule, 0, len(nodes))
	for _, nd := range nodes {
		s := model.Schedule{
			ID:          gidNumber(nd.ID),
			Description: textsafe.Text(nd.Description),
			Cron:        textsafe.Text(nd.Cron),
			CronTZ:      textsafe.Text(nd.CronTimezone),
			Ref:         textsafe.Ident(nd.Ref),
			Active:      nd.Active,
			Truncated:   truncated,
		}
		s.NextRunAt = parseTimePtr(nd.NextRunAt)
		if nd.Owner != nil {
			s.Owner = textsafe.Ident(nd.Owner.Username)
		}
		if nd.LastPipeline != nil {
			p := c.toPipeline(*nd.LastPipeline)
			s.Last = &p
		}
		for _, v := range nd.Variables.Nodes {
			s.VariableKeys = append(s.VariableKeys, textsafe.Text(v.Key))
		}
		out = append(out, s)
	}
	return out, nil
}

func (c *client) PlaySchedule(ctx context.Context, project string, id int) error {
	_, err := c.rest.PipelineSchedules.RunPipelineSchedule(project, int64(id), gl.WithContext(ctx))
	return wrapWriteError("play schedule", err)
}

func (c *client) SetScheduleActive(ctx context.Context, project string, id int, active bool) error {
	_, _, err := c.rest.PipelineSchedules.EditPipelineSchedule(project, int64(id), &gl.EditPipelineScheduleOptions{
		Active: gl.Ptr(active),
	}, gl.WithContext(ctx))
	return wrapWriteError("update schedule", err)
}
