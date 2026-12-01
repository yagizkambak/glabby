package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const (
	defaultDeploymentsLimit = 20
	// protectedEnvsTTL is how long protected-environment rules are cached per project.
	protectedEnvsTTL = 5 * time.Minute
)

type protectedEnvRule struct {
	ApprovalsNeeded int
	ApproverGroups  []string
	// Truncated is true when protected_environments had another page.
	Truncated bool
}

type protectedEnvEntry struct {
	rules map[string]protectedEnvRule
	at    time.Time
}

// protectedEnvCall is one in-flight protected_environments fetch; waiters block on done.
type protectedEnvCall struct {
	done  chan struct{}
	rules map[string]protectedEnvRule
	err   error
}

// protectedEnvironmentRules returns protected-environment approval rules for
// project, cached per project for protectedEnvsTTL. Errors are not cached,
// and concurrent callers for the same project share one request.
func (c *client) protectedEnvironmentRules(ctx context.Context, project string) (map[string]protectedEnvRule, error) {
	for {
		rules, retry, err := c.protectedEnvironmentRulesOnce(ctx, project)
		if !retry {
			return rules, err
		}
	}
}

// protectedEnvironmentRulesOnce makes one attempt. retry is true when this
// caller was a waiter whose leader failed with a context error while the
// waiter's own context is still live; the caller should try again.
func (c *client) protectedEnvironmentRulesOnce(ctx context.Context, project string) (rules map[string]protectedEnvRule, retry bool, err error) {
	cached, hit, call, leader := c.claimProtectedEnv(project)
	switch {
	case hit:
		return cached, false, nil
	case !leader:
		return waitProtectedEnvCall(ctx, call)
	}
	return c.leadProtectedEnvFetch(ctx, project, call)
}

// claimProtectedEnv, under the lock, answers from the cache (hit), registers
// the caller as the in-flight leader for project (leader, with its new call),
// or hands back the running leader's call to wait on.
func (c *client) claimProtectedEnv(project string) (cached map[string]protectedEnvRule, hit bool, call *protectedEnvCall, leader bool) {
	c.protEnvMu.Lock()
	defer c.protEnvMu.Unlock()
	if e, ok := c.protEnv[project]; ok && c.clock().Sub(e.at) < protectedEnvsTTL {
		return e.rules, true, nil, false
	}
	if running, ok := c.protEnvFlight[project]; ok {
		return nil, false, running, false
	}
	call = &protectedEnvCall{done: make(chan struct{})}
	if c.protEnvFlight == nil {
		c.protEnvFlight = map[string]*protectedEnvCall{}
	}
	c.protEnvFlight[project] = call
	return nil, false, call, true
}

// waitProtectedEnvCall waits for the leader. retry is true when the leader
// failed with a context error while ctx is still live.
func waitProtectedEnvCall(ctx context.Context, call *protectedEnvCall) (map[string]protectedEnvRule, bool, error) {
	select {
	case <-call.done:
		if call.err != nil && ctx.Err() == nil &&
			(errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded)) {
			return nil, true, nil
		}
		return call.rules, false, call.err
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

// leadProtectedEnvFetch performs the request as the leader and publishes the
// result to waiters; only a completed, successful fetch is cached.
func (c *client) leadProtectedEnvFetch(ctx context.Context, project string, call *protectedEnvCall) (rules map[string]protectedEnvRule, retry bool, err error) {
	done := false
	defer func() {
		c.protEnvMu.Lock()
		if done && err == nil {
			if c.protEnv == nil {
				c.protEnv = map[string]protectedEnvEntry{}
			}
			c.protEnv[project] = protectedEnvEntry{rules: cloneRules(rules), at: c.clock()}
		}
		delete(c.protEnvFlight, project)
		call.rules, call.err = rules, err
		c.protEnvMu.Unlock()
		close(call.done)
	}()
	rules, err = c.fetchProtectedEnvironmentRules(ctx, project)
	done = true
	return rules, false, err
}

func cloneRules(in map[string]protectedEnvRule) map[string]protectedEnvRule {
	if in == nil {
		return nil
	}
	out := make(map[string]protectedEnvRule, len(in))
	for k, r := range in {
		r.ApproverGroups = slices.Clone(r.ApproverGroups)
		out[k] = r
	}
	return out
}

type protectedEnvRaw struct {
	Name                  string `json:"name"`
	RequiredApprovalCount int    `json:"required_approval_count"`
	ApprovalRules         []struct {
		AccessLevelDescription string `json:"access_level_description"`
		RequiredApprovals      int    `json:"required_approvals"`
	} `json:"approval_rules"`
}

func (c *client) fetchProtectedEnvironmentRules(ctx context.Context, project string) (map[string]protectedEnvRule, error) {
	opt := struct {
		PerPage int `url:"per_page"`
	}{PerPage: 100}
	req, err := c.rest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("projects/%s/protected_environments", gl.PathEscape(project)),
		opt,
		[]gl.RequestOptionFunc{gl.WithContext(ctx)},
	)
	if err != nil {
		return nil, fmt.Errorf("protected environments: %w", err)
	}
	var raw []protectedEnvRaw
	resp, err := c.rest.Do(req, &raw)
	if err != nil {
		if noProtectedEnvAccess(resp, err) {
			return nil, nil
		}
		return nil, fmt.Errorf("protected environments: %w", err)
	}

	truncated := resp != nil && resp.NextPage > 0
	rules := make(map[string]protectedEnvRule, len(raw))
	for _, pe := range raw {
		rules[textsafe.Ident(pe.Name)] = toProtectedEnvRule(pe, truncated)
	}
	return rules, nil
}

// noProtectedEnvAccess reports whether err is the 403 or 404 that
// non-maintainers and Free-tier projects receive; callers treat it as no
// approval rules.
func noProtectedEnvAccess(resp *gl.Response, err error) bool {
	if resp != nil && (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound) {
		return true
	}
	status := StatusCode(err)
	return errors.Is(err, gl.ErrNotFound) || status == http.StatusForbidden || status == http.StatusNotFound
}

func toProtectedEnvRule(pe protectedEnvRaw, truncated bool) protectedEnvRule {
	needed := pe.RequiredApprovalCount
	sumRules := 0
	seen := make(map[string]struct{}, len(pe.ApprovalRules))
	var groups []string
	for _, ar := range pe.ApprovalRules {
		sumRules += ar.RequiredApprovals
		desc := textsafe.Text(ar.AccessLevelDescription)
		if desc == "" {
			continue
		}
		if _, dup := seen[desc]; !dup {
			seen[desc] = struct{}{}
			groups = append(groups, desc)
		}
	}
	return protectedEnvRule{
		ApprovalsNeeded: max(needed, sumRules),
		ApproverGroups:  groups,
		Truncated:       truncated,
	}
}

type restDeployment struct {
	ID        int    `json:"id"`
	IID       int    `json:"iid"`
	Status    string `json:"status"`
	Ref       string `json:"ref"`
	SHA       string `json:"sha"`
	CreatedAt string `json:"created_at"`
	User      *struct {
		Username string `json:"username"`
	} `json:"user"`
	Deployable *struct {
		ID       int `json:"id"`
		Pipeline *struct {
			ID int `json:"id"`
		} `json:"pipeline"`
	} `json:"deployable"`
	Approvals []struct {
		Status string `json:"status"`
	} `json:"approvals"`
}

func (c *client) ListDeployments(ctx context.Context, project string, envName string, limit int) ([]model.Deployment, error) {
	if limit <= 0 {
		limit = defaultDeploymentsLimit
	}
	opt := struct {
		Environment string `url:"environment,omitempty"`
		OrderBy     string `url:"order_by"`
		Sort        string `url:"sort"`
		PerPage     int    `url:"per_page"`
	}{
		Environment: envName,
		OrderBy:     "created_at",
		Sort:        "desc",
		PerPage:     limit,
	}
	req, err := c.rest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("projects/%s/deployments", gl.PathEscape(project)),
		opt,
		[]gl.RequestOptionFunc{gl.WithContext(ctx)},
	)
	if err != nil {
		return nil, fmt.Errorf("list deployments: %w", err)
	}

	var raw []restDeployment
	if _, err := c.rest.Do(req, &raw); err != nil {
		return nil, fmt.Errorf("list deployments: %w", err)
	}

	out := make([]model.Deployment, 0, len(raw))
	for _, r := range raw {
		out = append(out, toRESTDeployment(r))
	}
	return out, nil
}

func toRESTDeployment(r restDeployment) model.Deployment {
	d := model.Deployment{
		ID:     r.ID,
		IID:    r.IID,
		Status: enumText(r.Status),
		Ref:    textsafe.Ident(r.Ref),
		SHA:    shortSHA(r.SHA),
	}
	if r.User != nil {
		d.User = textsafe.Ident(r.User.Username)
	}
	d.CreatedAt = parseTime(r.CreatedAt)
	if r.Deployable != nil {
		d.DeployableJobID = r.Deployable.ID
		if r.Deployable.Pipeline != nil {
			d.PipelineID = r.Deployable.Pipeline.ID
		}
	}
	for _, a := range r.Approvals {
		if strings.EqualFold(a.Status, "approved") {
			d.ApprovalsGiven++
		}
	}
	return d
}

func (c *client) ApproveDeployment(ctx context.Context, project string, deploymentID int, approve bool, comment string) error {
	status := gl.DeploymentApprovalStatusRejected
	op := "reject deployment"
	if approve {
		status = gl.DeploymentApprovalStatusApproved
		op = "approve deployment"
	}
	opt := &gl.ApproveOrRejectProjectDeploymentOptions{Status: gl.Ptr(status)}
	if comment != "" {
		opt.Comment = gl.Ptr(comment)
	}
	_, err := c.rest.Deployments.ApproveOrRejectProjectDeployment(project, int64(deploymentID), opt, gl.WithContext(ctx))
	return wrapWriteError(op, err)
}

func (c *client) StopEnvironment(ctx context.Context, project string, envID int) error {
	_, _, err := c.rest.Environments.StopEnvironment(project, int64(envID), &gl.StopEnvironmentOptions{}, gl.WithContext(ctx))
	return wrapWriteError("stop environment", err)
}

func (c *client) RollbackDeployment(ctx context.Context, project string, target model.Deployment) (model.JobState, error) {
	if target.DeployableJobID <= 0 {
		return model.JobState{}, errors.New("rollback deployment: deployment has no deployable job")
	}
	return c.retryJob(ctx, project, target.DeployableJobID, "rollback deployment")
}
