package gitlab

import (
	"context"
	"strconv"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const graphQuery = `query($p: ID!, $iid: ID!) {
  project(fullPath: $p) {
    pipeline(iid: $iid) {
      id iid status ref sha source duration createdAt
      commit { title }
      user { username }
      upstream { id iid status project { fullPath } }
      downstream { nodes { id iid status project { fullPath } sourceJob { name } } }
      stages { nodes { name status groups { pageInfo { hasNextPage } nodes { jobs { pageInfo { hasNextPage } nodes {
        id name status duration allowFailure kind
        retryable cancelable playable startedAt queuedDuration coverage failureMessage
        runner { description }
        artifacts { nodes { name } }
        needs { nodes { name } }
        detailedStatus { action { confirmationMessage } }
        downstreamPipeline { id iid status project { fullPath } }
      } } } } } }
    }
  }
}`

type refNode struct {
	ID      string `json:"id"`
	IID     string `json:"iid"`
	Status  string `json:"status"`
	Project *struct {
		FullPath string `json:"fullPath"`
	} `json:"project"`
	SourceJob *struct {
		Name string `json:"name"`
	} `json:"sourceJob"`
}

type graphJobNode struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Status         string   `json:"status"`
	Duration       *int     `json:"duration"`
	AllowFailure   bool     `json:"allowFailure"`
	Kind           string   `json:"kind"`
	Retryable      bool     `json:"retryable"`
	Cancelable     bool     `json:"cancelable"`
	Playable       bool     `json:"playable"`
	StartedAt      *string  `json:"startedAt"`
	QueuedDuration *float64 `json:"queuedDuration"`
	Coverage       *float64 `json:"coverage"`
	FailureMessage *string  `json:"failureMessage"`
	Runner         *struct {
		Description string `json:"description"`
	} `json:"runner"`
	Artifacts struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"artifacts"`
	Needs struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"needs"`
	DetailedStatus *struct {
		Action *struct {
			ConfirmationMessage string `json:"confirmationMessage"`
		} `json:"action"`
	} `json:"detailedStatus"`
	DownstreamPipeline *refNode `json:"downstreamPipeline"`
}

type graphData struct {
	Project *struct {
		Pipeline *struct {
			pipelineNode
			Upstream   *refNode `json:"upstream"`
			Downstream struct {
				Nodes []refNode `json:"nodes"`
			} `json:"downstream"`
			Stages struct {
				Nodes []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
					Groups struct {
						PageInfo pageInfo `json:"pageInfo"`
						Nodes    []struct {
							Jobs struct {
								PageInfo pageInfo       `json:"pageInfo"`
								Nodes    []graphJobNode `json:"nodes"`
							} `json:"jobs"`
						} `json:"nodes"`
					} `json:"groups"`
				} `json:"nodes"`
			} `json:"stages"`
		} `json:"pipeline"`
	} `json:"project"`
}

// GetPipelineGraph reads a pipeline with its stages, jobs and linked pipelines in one query.
func (c *client) GetPipelineGraph(ctx context.Context, project string, iid int) (model.PipelineGraph, error) {
	var data graphData
	vars := map[string]any{"p": project, "iid": strconv.Itoa(iid)}
	if err := c.graphql(ctx, graphQuery, vars, &data); err != nil {
		return model.PipelineGraph{}, err
	}
	if data.Project == nil {
		return model.PipelineGraph{}, notFound("project %q not found or not accessible", project)
	}
	pl := data.Project.Pipeline
	if pl == nil {
		return model.PipelineGraph{}, notFound("pipeline !%d not found", iid)
	}
	g := model.PipelineGraph{Pipeline: c.toPipeline(pl.pipelineNode)}
	if pl.Upstream != nil {
		r := toRef(*pl.Upstream)
		g.Upstream = &r
	}
	for _, d := range pl.Downstream.Nodes {
		g.Downstream = append(g.Downstream, toRef(d))
	}
	for _, sn := range pl.Stages.Nodes {
		st := model.Stage{Name: textsafe.Text(sn.Name), Status: toStatus(sn.Status)}
		g.Truncated = g.Truncated || sn.Groups.PageInfo.HasNextPage
		for _, grp := range sn.Groups.Nodes {
			g.Truncated = g.Truncated || grp.Jobs.PageInfo.HasNextPage
			for _, jn := range grp.Jobs.Nodes {
				st.Jobs = append(st.Jobs, toGraphJob(jn, st.Name))
			}
		}
		g.Stages = append(g.Stages, st)
	}
	return g, nil
}

func toRef(n refNode) model.PipelineRef {
	r := model.PipelineRef{
		ID:     gidNumber(n.ID),
		Status: toStatus(n.Status),
	}
	r.IID, _ = strconv.Atoi(n.IID)
	if n.Project != nil {
		r.Project = textsafe.Text(n.Project.FullPath)
	} else {
		r.Unavailable = true
	}
	if n.SourceJob != nil {
		r.SourceJob = textsafe.Text(n.SourceJob.Name)
	}
	return r
}

func toGraphJob(n graphJobNode, stage string) model.Job {
	j := model.Job{
		ID:           gidNumber(n.ID),
		Name:         textsafe.Text(n.Name),
		Stage:        stage, // already sanitised by the caller
		Status:       toStatus(n.Status),
		AllowFailure: n.AllowFailure,
		Retryable:    n.Retryable,
		Cancelable:   n.Cancelable,
		Playable:     n.Playable,
		Bridge:       n.Kind == "BRIDGE",
	}
	if n.Duration != nil {
		j.Duration = time.Duration(*n.Duration) * time.Second
	}
	j.StartedAt = parseTimePtr(n.StartedAt)
	if n.QueuedDuration != nil {
		j.QueuedDuration = time.Duration(*n.QueuedDuration * float64(time.Second))
	}
	if n.Coverage != nil {
		j.Coverage = *n.Coverage
		j.HasCoverage = true
	}
	if n.Runner != nil {
		j.Runner = textsafe.Text(n.Runner.Description)
	}
	if n.FailureMessage != nil {
		j.FailureMessage = cleanFailureMessage(*n.FailureMessage)
	}
	for _, a := range n.Artifacts.Nodes {
		j.Artifacts = append(j.Artifacts, textsafe.Text(a.Name))
	}
	for _, nd := range n.Needs.Nodes {
		j.Needs = append(j.Needs, textsafe.Text(nd.Name))
	}
	if n.DetailedStatus != nil && n.DetailedStatus.Action != nil {
		j.ManualConfirm = textsafe.Text(n.DetailedStatus.Action.ConfirmationMessage)
	}
	if n.DownstreamPipeline != nil {
		r := toRef(*n.DownstreamPipeline)
		j.Downstream = &r
	}
	return j
}
