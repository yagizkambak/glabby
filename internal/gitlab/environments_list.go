package gitlab

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// deploymentStatuses are the statuses lastDeployment supports: SKIPPED is in
// the enum, but the server refuses it. Each is one batched lookup and about 30
// points of query complexity (200 of the 250 allowed for the six).
var deploymentStatuses = []string{"CREATED", "RUNNING", "SUCCESS", "FAILED", "CANCELED", "BLOCKED"}

// The list must not select deployments or approvals: GitLab allows deployments
// for one Environment and approvals for one Deployment per request, and fails
// the whole query otherwise. lastDeployment has no such limit.
const environmentsQueryTemplate = `query($p: ID!) {
  project(fullPath: $p) {
    environments(first: 100) {
      pageInfo { hasNextPage }
      nodes {
        id name tier state%s
      }
    }
  }
}
fragment D on Deployment {
  id iid status ref createdAt
  commit { sha }
  triggerer { username }
  job { id pipeline { id } }
}`

func buildEnvironmentsQuery(statuses []string) string {
	var b strings.Builder
	for _, s := range statuses {
		fmt.Fprintf(&b, "\n        %s: lastDeployment(status: %s) { ...D }", strings.ToLower(s), s)
	}
	return fmt.Sprintf(environmentsQueryTemplate, b.String())
}

type envDeploymentNode struct {
	ID        string `json:"id"`
	IID       string `json:"iid"`
	Status    string `json:"status"`
	Ref       string `json:"ref"`
	CreatedAt string `json:"createdAt"`
	Commit    *struct {
		SHA string `json:"sha"`
	} `json:"commit"`
	Triggerer *struct {
		Username string `json:"username"`
	} `json:"triggerer"`
	Job *struct {
		ID       string `json:"id"`
		Pipeline *struct {
			ID string `json:"id"`
		} `json:"pipeline"`
	} `json:"job"`
}

type environmentNode struct {
	ID       string             `json:"id"`
	Name     string             `json:"name"`
	Tier     string             `json:"tier"`
	State    string             `json:"state"`
	Created  *envDeploymentNode `json:"created"`
	Running  *envDeploymentNode `json:"running"`
	Success  *envDeploymentNode `json:"success"`
	Failed   *envDeploymentNode `json:"failed"`
	Canceled *envDeploymentNode `json:"canceled"`
	Blocked  *envDeploymentNode `json:"blocked"`
}

// newest is the most recently created deployment, nil when there is none.
func (n environmentNode) newest() *envDeploymentNode {
	var best *envDeploymentNode
	for _, d := range []*envDeploymentNode{n.Created, n.Running, n.Success, n.Failed, n.Canceled, n.Blocked} {
		if d != nil && (best == nil || newerDeployment(d, best)) {
			best = d
		}
	}
	return best
}

func newerDeployment(a, b *envDeploymentNode) bool {
	ta, tb := parseTime(a.CreatedAt), parseTime(b.CreatedAt)
	if ta.Equal(tb) {
		return gidNumber(a.ID) > gidNumber(b.ID)
	}
	return ta.After(tb)
}

type environmentsData struct {
	Project *struct {
		Environments struct {
			PageInfo pageInfo          `json:"pageInfo"`
			Nodes    []environmentNode `json:"nodes"`
		} `json:"environments"`
	} `json:"project"`
}

// envFallbackTTL is how long a project whose full query was refused is asked
// for the last successful deployment only.
const envFallbackTTL = 5 * time.Minute

// queryEnvironments asks for the last deployment of every status. When the
// server refuses that query itself (a status it does not support, a lower
// complexity limit), it is asked for the last success only, for
// envFallbackTTL. Any other error is returned: the smaller answer would hide a
// blocked or failed deployment.
func (c *client) queryEnvironments(ctx context.Context, project string) (environmentsData, error) {
	vars := map[string]any{"p": project}
	var data environmentsData
	if !c.envFallbackActive(project) {
		err := c.graphql(ctx, buildEnvironmentsQuery(deploymentStatuses), vars, &data)
		if !statusesRefused(err) {
			return data, err
		}
		c.noteEnvFallback(project)
	}
	err := c.graphql(ctx, buildEnvironmentsQuery([]string{"SUCCESS"}), vars, &data)
	return data, err
}

func statusesRefused(err error) bool {
	var gqlErr *GraphQLError
	return errors.As(err, &gqlErr) && slices.ContainsFunc(gqlErr.Messages, func(m string) bool {
		return strings.HasSuffix(m, "status is not supported.") ||
			strings.HasPrefix(m, "Query has complexity of ") ||
			strings.Contains(m, "Expected type 'DeploymentStatus")
	})
}

// envFallbackActive forgets an old refusal. The time is compared with the
// monotonic clock, so setting the wall clock does not stretch it.
func (c *client) envFallbackActive(project string) bool {
	c.envFallbackMu.Lock()
	defer c.envFallbackMu.Unlock()
	at, ok := c.envFallback[project]
	if ok && c.clock().Sub(at) >= envFallbackTTL {
		delete(c.envFallback, project)
		return false
	}
	return ok
}

func (c *client) noteEnvFallback(project string) {
	c.envFallbackMu.Lock()
	defer c.envFallbackMu.Unlock()
	if c.envFallback == nil {
		c.envFallback = map[string]time.Time{}
	}
	c.envFallback[project] = c.clock()
}

func (c *client) ListEnvironments(ctx context.Context, project string) ([]model.Environment, error) {
	data, err := c.queryEnvironments(ctx, project)
	if err != nil {
		return nil, err
	}
	if data.Project == nil {
		return nil, notFound("project %q not found or not accessible", project)
	}

	nodes := data.Project.Environments.Nodes
	truncated := data.Project.Environments.PageInfo.HasNextPage
	var rules map[string]protectedEnvRule
	if len(nodes) > 0 {
		rules, err = c.protectedEnvironmentRules(ctx, project)
		if err != nil {
			return nil, err
		}
	}

	for _, r := range rules {
		truncated = truncated || r.Truncated
	}
	out := make([]model.Environment, 0, len(nodes))
	for _, nd := range nodes {
		name := textsafe.Ident(nd.Name)
		env := model.Environment{
			Truncated: truncated,
			ID:        gidNumber(nd.ID),
			Name:      name,
			Tier:      enumText(nd.Tier),
			State:     enumText(nd.State),
		}
		if n := nd.newest(); n != nil {
			d := toGraphDeployment(*n)
			env.Last = &d
		}
		if r, ok := rules[name]; ok {
			env.ApprovalsNeeded = r.ApprovalsNeeded
			env.ApproverGroups = slices.Clone(r.ApproverGroups)
		}
		out = append(out, env)
	}
	return out, nil
}

func toGraphDeployment(nd envDeploymentNode) model.Deployment {
	d := model.Deployment{
		ID:     gidNumber(nd.ID),
		Status: enumText(nd.Status),
		Ref:    textsafe.Ident(nd.Ref),
	}
	d.IID, _ = strconv.Atoi(nd.IID)
	if nd.Commit != nil {
		d.SHA = shortSHA(nd.Commit.SHA)
	}
	if nd.Triggerer != nil {
		d.User = textsafe.Ident(nd.Triggerer.Username)
	}
	d.CreatedAt = parseTime(nd.CreatedAt)
	if nd.Job != nil {
		d.DeployableJobID = gidNumber(nd.Job.ID)
		if nd.Job.Pipeline != nil {
			d.PipelineID = gidNumber(nd.Job.Pipeline.ID)
		}
	}
	return d
}
