package gitlab

import (
	"context"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

// boundClient bounds the text of every error the Client returns (see bound).
// Every Client method is written out, so a method added to Client without
// its wrapper is a compile error, not a silent bypass.
type boundClient struct{ c *client }

func (b boundClient) ListPipelines(ctx context.Context, project string, opt ListPipelinesOptions) (model.Page[model.Pipeline], error) {
	return wrap2(b.c.ListPipelines(ctx, project, opt))
}

func (b boundClient) ListGroups(ctx context.Context, parent string, page string) (model.Page[model.Group], error) {
	return wrap2(b.c.ListGroups(ctx, parent, page))
}

func (b boundClient) ListGroupProjects(ctx context.Context, group string, page string) (model.Page[model.Project], error) {
	return wrap2(b.c.ListGroupProjects(ctx, group, page))
}

func (b boundClient) ListUserProjects(ctx context.Context, userID int, page string) (model.Page[model.Project], error) {
	return wrap2(b.c.ListUserProjects(ctx, userID, page))
}

func (b boundClient) SearchProjects(ctx context.Context, query string) ([]model.Project, error) {
	return wrap2(b.c.SearchProjects(ctx, query))
}

func (b boundClient) GetPipelineGraph(ctx context.Context, project string, iid int) (model.PipelineGraph, error) {
	return wrap2(b.c.GetPipelineGraph(ctx, project, iid))
}

func (b boundClient) GetJob(ctx context.Context, project string, jobID int) (model.JobState, error) {
	return wrap2(b.c.GetJob(ctx, project, jobID))
}

func (b boundClient) JobTrace(ctx context.Context, project string, jobID int, offset int64) (data []byte, next int64, err error) {
	return wrap3(b.c.JobTrace(ctx, project, jobID, offset))
}

func (b boundClient) RetryPipeline(ctx context.Context, project string, pipelineID int) (model.Pipeline, error) {
	return wrap2(b.c.RetryPipeline(ctx, project, pipelineID))
}

func (b boundClient) CancelPipeline(ctx context.Context, project string, pipelineID int) (model.Pipeline, error) {
	return wrap2(b.c.CancelPipeline(ctx, project, pipelineID))
}

func (b boundClient) CreatePipeline(ctx context.Context, project string, req model.CreatePipelineRequest) (model.Pipeline, error) {
	return wrap2(b.c.CreatePipeline(ctx, project, req))
}

func (b boundClient) RetryJob(ctx context.Context, project string, jobID int) (model.JobState, error) {
	return wrap2(b.c.RetryJob(ctx, project, jobID))
}

func (b boundClient) CancelJob(ctx context.Context, project string, jobID int) (model.JobState, error) {
	return wrap2(b.c.CancelJob(ctx, project, jobID))
}

func (b boundClient) PlayJob(ctx context.Context, project string, jobID int, vars []model.Variable) (model.JobState, error) {
	return wrap2(b.c.PlayJob(ctx, project, jobID, vars))
}

func (b boundClient) ListRefs(ctx context.Context, project, query string) ([]model.Ref, error) {
	return wrap2(b.c.ListRefs(ctx, project, query))
}

func (b boundClient) PipelineInputs(ctx context.Context, project, ref string) ([]model.PipelineInput, error) {
	return wrap2(b.c.PipelineInputs(ctx, project, ref))
}

func (b boundClient) ListMergeRequests(ctx context.Context, project string, opt ListMergeRequestsOptions) (model.Page[model.MergeRequest], error) {
	return wrap2(b.c.ListMergeRequests(ctx, project, opt))
}

func (b boundClient) ApproveMergeRequest(ctx context.Context, project string, iid int) error {
	return wrap1(b.c.ApproveMergeRequest(ctx, project, iid))
}

func (b boundClient) UnapproveMergeRequest(ctx context.Context, project string, iid int) error {
	return wrap1(b.c.UnapproveMergeRequest(ctx, project, iid))
}

func (b boundClient) MergeMergeRequest(ctx context.Context, project string, iid int, opt MergeOptions) error {
	return wrap1(b.c.MergeMergeRequest(ctx, project, iid, opt))
}

func (b boundClient) RebaseMergeRequest(ctx context.Context, project string, iid int) error {
	return wrap1(b.c.RebaseMergeRequest(ctx, project, iid))
}

func (b boundClient) SetMergeRequestDraft(ctx context.Context, project string, iid int, draft bool) error {
	return wrap1(b.c.SetMergeRequestDraft(ctx, project, iid, draft))
}

func (b boundClient) ListEnvironments(ctx context.Context, project string) ([]model.Environment, error) {
	return wrap2(b.c.ListEnvironments(ctx, project))
}

func (b boundClient) ListDeployments(ctx context.Context, project string, envName string, limit int) ([]model.Deployment, error) {
	return wrap2(b.c.ListDeployments(ctx, project, envName, limit))
}

func (b boundClient) ApproveDeployment(ctx context.Context, project string, deploymentID int, approve bool, comment string) error {
	return wrap1(b.c.ApproveDeployment(ctx, project, deploymentID, approve, comment))
}

func (b boundClient) StopEnvironment(ctx context.Context, project string, envID int) error {
	return wrap1(b.c.StopEnvironment(ctx, project, envID))
}

func (b boundClient) RollbackDeployment(ctx context.Context, project string, target model.Deployment) (model.JobState, error) {
	return wrap2(b.c.RollbackDeployment(ctx, project, target))
}

func (b boundClient) ListProjectJobs(ctx context.Context, project string, statuses []model.Status, limit int) ([]model.ProjectJob, error) {
	return wrap2(b.c.ListProjectJobs(ctx, project, statuses, limit))
}

func (b boundClient) ListSchedules(ctx context.Context, project string) ([]model.Schedule, error) {
	return wrap2(b.c.ListSchedules(ctx, project))
}

func (b boundClient) PlaySchedule(ctx context.Context, project string, id int) error {
	return wrap1(b.c.PlaySchedule(ctx, project, id))
}

func (b boundClient) SetScheduleActive(ctx context.Context, project string, id int, active bool) error {
	return wrap1(b.c.SetScheduleActive(ctx, project, id, active))
}

func (b boundClient) ListRunners(ctx context.Context, project string) ([]model.Runner, error) {
	return wrap2(b.c.ListRunners(ctx, project))
}

func (b boundClient) RunnerJobs(ctx context.Context, runnerID int, limit int) ([]model.ProjectJob, error) {
	return wrap2(b.c.RunnerJobs(ctx, runnerID, limit))
}

func (b boundClient) SetRunnerPaused(ctx context.Context, runnerID int, paused bool) error {
	return wrap1(b.c.SetRunnerPaused(ctx, runnerID, paused))
}

func (b boundClient) ListJobArtifacts(ctx context.Context, project string, jobID int) ([]model.Artifact, error) {
	return wrap2(b.c.ListJobArtifacts(ctx, project, jobID))
}

func (b boundClient) DownloadArtifact(ctx context.Context, project string, jobID int, a model.Artifact, limit int64) (ArtifactStream, error) {
	return wrap2(b.c.DownloadArtifact(ctx, project, jobID, a, limit))
}

func (b boundClient) ListImageRepositories(ctx context.Context, s model.Scope, name, after string) (model.Page[model.ImageRepository], error) {
	return wrap2(b.c.ListImageRepositories(ctx, s, name, after))
}

func (b boundClient) ListImageTags(ctx context.Context, repositoryID string, opt ListTagsOptions) (model.Page[model.ImageTag], error) {
	return wrap2(b.c.ListImageTags(ctx, repositoryID, opt))
}

func (b boundClient) ListPackages(ctx context.Context, s model.Scope, opt ListPackagesOptions) (model.Page[model.Package], error) {
	return wrap2(b.c.ListPackages(ctx, s, opt))
}

func (b boundClient) GetPackage(ctx context.Context, id string) (model.PackageDetails, error) {
	return wrap2(b.c.GetPackage(ctx, id))
}

func (b boundClient) DownloadPackageFile(ctx context.Context, p model.Package, f model.PackageFile, limit int64) (ArtifactStream, error) {
	return wrap2(b.c.DownloadPackageFile(ctx, p, f, limit))
}

func (b boundClient) CurrentUser(ctx context.Context) (model.User, error) {
	return wrap2(b.c.CurrentUser(ctx))
}

func (b boundClient) ServerInfo(ctx context.Context) (model.ServerInfo, error) {
	return wrap2(b.c.ServerInfo(ctx))
}

func (b boundClient) TokenScopes(ctx context.Context) ([]string, error) {
	return wrap2(b.c.TokenScopes(ctx))
}

func (b boundClient) RateLimit() ratelimit.Stats { return b.c.RateLimit() }

// CountInstanceRunners is the optional InstanceRunnerCounter of the client.
func (b boundClient) CountInstanceRunners(ctx context.Context, project string) (int, error) {
	return wrap2(b.c.CountInstanceRunners(ctx, project))
}

var _ InstanceRunnerCounter = boundClient{}
