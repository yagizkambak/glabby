// Package gitlabtest provides a configurable fake gitlab.Client for tests.
package gitlabtest

import (
	"context"
	"sync"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

var (
	_ gitlab.Client                = (*Fake)(nil)
	_ gitlab.InstanceRunnerCounter = (*Fake)(nil)
)

// Fake implements gitlab.Client. A nil <Method>Fn returns zero values and a
// nil error. Every call is recorded by method name (read with CallNames); RateLimit is not recorded.
type Fake struct {
	ListPipelinesFn         func(ctx context.Context, project string, opt gitlab.ListPipelinesOptions) (model.Page[model.Pipeline], error)
	ListGroupsFn            func(ctx context.Context, parent, page string) (model.Page[model.Group], error)
	ListGroupProjectsFn     func(ctx context.Context, group, page string) (model.Page[model.Project], error)
	ListUserProjectsFn      func(ctx context.Context, userID int, page string) (model.Page[model.Project], error)
	SearchProjectsFn        func(ctx context.Context, query string) ([]model.Project, error)
	GetPipelineGraphFn      func(ctx context.Context, project string, iid int) (model.PipelineGraph, error)
	GetJobFn                func(ctx context.Context, project string, jobID int) (model.JobState, error)
	JobTraceFn              func(ctx context.Context, project string, jobID int, offset int64) ([]byte, int64, error)
	RetryPipelineFn         func(ctx context.Context, project string, pipelineID int) (model.Pipeline, error)
	CancelPipelineFn        func(ctx context.Context, project string, pipelineID int) (model.Pipeline, error)
	CreatePipelineFn        func(ctx context.Context, project string, req model.CreatePipelineRequest) (model.Pipeline, error)
	RetryJobFn              func(ctx context.Context, project string, jobID int) (model.JobState, error)
	CancelJobFn             func(ctx context.Context, project string, jobID int) (model.JobState, error)
	PlayJobFn               func(ctx context.Context, project string, jobID int, vars []model.Variable) (model.JobState, error)
	ListRefsFn              func(ctx context.Context, project, query string) ([]model.Ref, error)
	PipelineInputsFn        func(ctx context.Context, project, ref string) ([]model.PipelineInput, error)
	ListMergeRequestsFn     func(ctx context.Context, project string, opt gitlab.ListMergeRequestsOptions) (model.Page[model.MergeRequest], error)
	ApproveMergeRequestFn   func(ctx context.Context, project string, iid int) error
	UnapproveMergeRequestFn func(ctx context.Context, project string, iid int) error
	MergeMergeRequestFn     func(ctx context.Context, project string, iid int, opt gitlab.MergeOptions) error
	RebaseMergeRequestFn    func(ctx context.Context, project string, iid int) error
	SetMergeRequestDraftFn  func(ctx context.Context, project string, iid int, draft bool) error
	ListEnvironmentsFn      func(ctx context.Context, project string) ([]model.Environment, error)
	ListDeploymentsFn       func(ctx context.Context, project string, envName string, limit int) ([]model.Deployment, error)
	ApproveDeploymentFn     func(ctx context.Context, project string, deploymentID int, approve bool, comment string) error
	StopEnvironmentFn       func(ctx context.Context, project string, envID int) error
	RollbackDeploymentFn    func(ctx context.Context, project string, target model.Deployment) (model.JobState, error)
	ListProjectJobsFn       func(ctx context.Context, project string, statuses []model.Status, limit int) ([]model.ProjectJob, error)
	ListSchedulesFn         func(ctx context.Context, project string) ([]model.Schedule, error)
	PlayScheduleFn          func(ctx context.Context, project string, id int) error
	SetScheduleActiveFn     func(ctx context.Context, project string, id int, active bool) error
	ListRunnersFn           func(ctx context.Context, project string) ([]model.Runner, error)
	CountInstanceRunnersFn  func(ctx context.Context, project string) (int, error)
	RunnerJobsFn            func(ctx context.Context, runnerID int, limit int) ([]model.ProjectJob, error)
	SetRunnerPausedFn       func(ctx context.Context, runnerID int, paused bool) error
	ListJobArtifactsFn      func(ctx context.Context, project string, jobID int) ([]model.Artifact, error)
	DownloadArtifactFn      func(ctx context.Context, project string, jobID int, a model.Artifact, limit int64) (gitlab.ArtifactStream, error)
	ListImageRepositoriesFn func(ctx context.Context, s model.Scope, name, after string) (model.Page[model.ImageRepository], error)
	ListImageTagsFn         func(ctx context.Context, repositoryID string, opt gitlab.ListTagsOptions) (model.Page[model.ImageTag], error)
	ListPackagesFn          func(ctx context.Context, s model.Scope, opt gitlab.ListPackagesOptions) (model.Page[model.Package], error)
	GetPackageFn            func(ctx context.Context, id string) (model.PackageDetails, error)
	DownloadPackageFileFn   func(ctx context.Context, p model.Package, f model.PackageFile, limit int64) (gitlab.ArtifactStream, error)
	CurrentUserFn           func(ctx context.Context) (model.User, error)
	TokenScopesFn           func(ctx context.Context) ([]string, error)
	ServerInfoFn            func(ctx context.Context) (model.ServerInfo, error)
	Stats                   ratelimit.Stats

	mu    sync.Mutex
	calls []string
}

func (f *Fake) record(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
}

// CallNames returns a copy of the recorded method names.
func (f *Fake) CallNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// ListPipelines records the call and runs ListPipelinesFn when set.
func (f *Fake) ListPipelines(ctx context.Context, project string, opt gitlab.ListPipelinesOptions) (model.Page[model.Pipeline], error) {
	f.record("ListPipelines")
	if f.ListPipelinesFn == nil {
		return model.Page[model.Pipeline]{}, nil
	}
	return f.ListPipelinesFn(ctx, project, opt)
}

// ListGroups records the call and runs ListGroupsFn when set.
func (f *Fake) ListGroups(ctx context.Context, parent, page string) (model.Page[model.Group], error) {
	f.record("ListGroups")
	if f.ListGroupsFn == nil {
		return model.Page[model.Group]{}, nil
	}
	return f.ListGroupsFn(ctx, parent, page)
}

// ListGroupProjects records the call and runs ListGroupProjectsFn when set.
func (f *Fake) ListGroupProjects(ctx context.Context, group, page string) (model.Page[model.Project], error) {
	f.record("ListGroupProjects")
	if f.ListGroupProjectsFn == nil {
		return model.Page[model.Project]{}, nil
	}
	return f.ListGroupProjectsFn(ctx, group, page)
}

// ListUserProjects records the call and runs ListUserProjectsFn when set.
func (f *Fake) ListUserProjects(ctx context.Context, userID int, page string) (model.Page[model.Project], error) {
	f.record("ListUserProjects")
	if f.ListUserProjectsFn == nil {
		return model.Page[model.Project]{}, nil
	}
	return f.ListUserProjectsFn(ctx, userID, page)
}

// SearchProjects records the call and runs SearchProjectsFn when set.
func (f *Fake) SearchProjects(ctx context.Context, query string) ([]model.Project, error) {
	f.record("SearchProjects")
	if f.SearchProjectsFn == nil {
		return nil, nil
	}
	return f.SearchProjectsFn(ctx, query)
}

// GetPipelineGraph records the call and runs GetPipelineGraphFn when set.
func (f *Fake) GetPipelineGraph(ctx context.Context, project string, iid int) (model.PipelineGraph, error) {
	f.record("GetPipelineGraph")
	if f.GetPipelineGraphFn == nil {
		return model.PipelineGraph{}, nil
	}
	return f.GetPipelineGraphFn(ctx, project, iid)
}

// GetJob records the call and runs GetJobFn when set.
func (f *Fake) GetJob(ctx context.Context, project string, jobID int) (model.JobState, error) {
	f.record("GetJob")
	if f.GetJobFn == nil {
		return model.JobState{}, nil
	}
	return f.GetJobFn(ctx, project, jobID)
}

// JobTrace records the call and runs JobTraceFn when set.
func (f *Fake) JobTrace(ctx context.Context, project string, jobID int, offset int64) ([]byte, int64, error) {
	f.record("JobTrace")
	if f.JobTraceFn == nil {
		return nil, 0, nil
	}
	return f.JobTraceFn(ctx, project, jobID, offset)
}

// ListJobArtifacts records the call and runs ListJobArtifactsFn when set.
func (f *Fake) ListJobArtifacts(ctx context.Context, project string, jobID int) ([]model.Artifact, error) {
	f.record("ListJobArtifacts")
	if f.ListJobArtifactsFn == nil {
		return nil, nil
	}
	return f.ListJobArtifactsFn(ctx, project, jobID)
}

// DownloadArtifact records the call and runs DownloadArtifactFn when set.
func (f *Fake) DownloadArtifact(ctx context.Context, project string, jobID int, a model.Artifact, limit int64) (gitlab.ArtifactStream, error) {
	f.record("DownloadArtifact")
	if f.DownloadArtifactFn == nil {
		return gitlab.ArtifactStream{}, nil
	}
	return f.DownloadArtifactFn(ctx, project, jobID, a, limit)
}

// ListPackages records the call and runs ListPackagesFn when set.
func (f *Fake) ListPackages(ctx context.Context, s model.Scope, opt gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
	f.record("ListPackages")
	if f.ListPackagesFn == nil {
		return model.Page[model.Package]{}, nil
	}
	return f.ListPackagesFn(ctx, s, opt)
}

// GetPackage records the call and runs GetPackageFn when set.
func (f *Fake) GetPackage(ctx context.Context, id string) (model.PackageDetails, error) {
	f.record("GetPackage")
	if f.GetPackageFn == nil {
		return model.PackageDetails{}, nil
	}
	return f.GetPackageFn(ctx, id)
}

// DownloadPackageFile records the call and runs DownloadPackageFileFn when set.
func (f *Fake) DownloadPackageFile(ctx context.Context, p model.Package, fl model.PackageFile, limit int64) (gitlab.ArtifactStream, error) {
	f.record("DownloadPackageFile")
	if f.DownloadPackageFileFn == nil {
		return gitlab.ArtifactStream{}, nil
	}
	return f.DownloadPackageFileFn(ctx, p, fl, limit)
}

// ListImageRepositories records the call and runs ListImageRepositoriesFn when set.
func (f *Fake) ListImageRepositories(ctx context.Context, s model.Scope, name, after string) (model.Page[model.ImageRepository], error) {
	f.record("ListImageRepositories")
	if f.ListImageRepositoriesFn == nil {
		return model.Page[model.ImageRepository]{}, nil
	}
	return f.ListImageRepositoriesFn(ctx, s, name, after)
}

// ListImageTags records the call and runs ListImageTagsFn when set.
func (f *Fake) ListImageTags(ctx context.Context, repositoryID string, opt gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
	f.record("ListImageTags")
	if f.ListImageTagsFn == nil {
		return model.Page[model.ImageTag]{}, nil
	}
	return f.ListImageTagsFn(ctx, repositoryID, opt)
}

// RetryPipeline records the call and runs RetryPipelineFn when set.
func (f *Fake) RetryPipeline(ctx context.Context, project string, pipelineID int) (model.Pipeline, error) {
	f.record("RetryPipeline")
	if f.RetryPipelineFn == nil {
		return model.Pipeline{}, nil
	}
	return f.RetryPipelineFn(ctx, project, pipelineID)
}

// CancelPipeline records the call and runs CancelPipelineFn when set.
func (f *Fake) CancelPipeline(ctx context.Context, project string, pipelineID int) (model.Pipeline, error) {
	f.record("CancelPipeline")
	if f.CancelPipelineFn == nil {
		return model.Pipeline{}, nil
	}
	return f.CancelPipelineFn(ctx, project, pipelineID)
}

// CreatePipeline records the call and runs CreatePipelineFn when set.
func (f *Fake) CreatePipeline(ctx context.Context, project string, req model.CreatePipelineRequest) (model.Pipeline, error) {
	f.record("CreatePipeline")
	if f.CreatePipelineFn == nil {
		return model.Pipeline{}, nil
	}
	return f.CreatePipelineFn(ctx, project, req)
}

// RetryJob records the call and runs RetryJobFn when set.
func (f *Fake) RetryJob(ctx context.Context, project string, jobID int) (model.JobState, error) {
	f.record("RetryJob")
	if f.RetryJobFn == nil {
		return model.JobState{}, nil
	}
	return f.RetryJobFn(ctx, project, jobID)
}

// CancelJob records the call and runs CancelJobFn when set.
func (f *Fake) CancelJob(ctx context.Context, project string, jobID int) (model.JobState, error) {
	f.record("CancelJob")
	if f.CancelJobFn == nil {
		return model.JobState{}, nil
	}
	return f.CancelJobFn(ctx, project, jobID)
}

// PlayJob records the call and runs PlayJobFn when set.
func (f *Fake) PlayJob(ctx context.Context, project string, jobID int, vars []model.Variable) (model.JobState, error) {
	f.record("PlayJob")
	if f.PlayJobFn == nil {
		return model.JobState{}, nil
	}
	return f.PlayJobFn(ctx, project, jobID, vars)
}

// ListRefs records the call and runs ListRefsFn when set.
func (f *Fake) ListRefs(ctx context.Context, project, query string) ([]model.Ref, error) {
	f.record("ListRefs")
	if f.ListRefsFn == nil {
		return nil, nil
	}
	return f.ListRefsFn(ctx, project, query)
}

// PipelineInputs records the call and runs PipelineInputsFn when set.
func (f *Fake) PipelineInputs(ctx context.Context, project, ref string) ([]model.PipelineInput, error) {
	f.record("PipelineInputs")
	if f.PipelineInputsFn == nil {
		return nil, nil
	}
	return f.PipelineInputsFn(ctx, project, ref)
}

// ListMergeRequests records the call and runs ListMergeRequestsFn when set.
func (f *Fake) ListMergeRequests(ctx context.Context, project string, opt gitlab.ListMergeRequestsOptions) (model.Page[model.MergeRequest], error) {
	f.record("ListMergeRequests")
	if f.ListMergeRequestsFn == nil {
		return model.Page[model.MergeRequest]{}, nil
	}
	return f.ListMergeRequestsFn(ctx, project, opt)
}

// ApproveMergeRequest records the call and runs ApproveMergeRequestFn when set.
func (f *Fake) ApproveMergeRequest(ctx context.Context, project string, iid int) error {
	f.record("ApproveMergeRequest")
	if f.ApproveMergeRequestFn == nil {
		return nil
	}
	return f.ApproveMergeRequestFn(ctx, project, iid)
}

// UnapproveMergeRequest records the call and runs UnapproveMergeRequestFn when set.
func (f *Fake) UnapproveMergeRequest(ctx context.Context, project string, iid int) error {
	f.record("UnapproveMergeRequest")
	if f.UnapproveMergeRequestFn == nil {
		return nil
	}
	return f.UnapproveMergeRequestFn(ctx, project, iid)
}

// MergeMergeRequest records the call and runs MergeMergeRequestFn when set.
func (f *Fake) MergeMergeRequest(ctx context.Context, project string, iid int, opt gitlab.MergeOptions) error {
	f.record("MergeMergeRequest")
	if f.MergeMergeRequestFn == nil {
		return nil
	}
	return f.MergeMergeRequestFn(ctx, project, iid, opt)
}

// RebaseMergeRequest records the call and runs RebaseMergeRequestFn when set.
func (f *Fake) RebaseMergeRequest(ctx context.Context, project string, iid int) error {
	f.record("RebaseMergeRequest")
	if f.RebaseMergeRequestFn == nil {
		return nil
	}
	return f.RebaseMergeRequestFn(ctx, project, iid)
}

// SetMergeRequestDraft records the call and runs SetMergeRequestDraftFn when set.
func (f *Fake) SetMergeRequestDraft(ctx context.Context, project string, iid int, draft bool) error {
	f.record("SetMergeRequestDraft")
	if f.SetMergeRequestDraftFn == nil {
		return nil
	}
	return f.SetMergeRequestDraftFn(ctx, project, iid, draft)
}

// ListEnvironments records the call and runs ListEnvironmentsFn when set.
func (f *Fake) ListEnvironments(ctx context.Context, project string) ([]model.Environment, error) {
	f.record("ListEnvironments")
	if f.ListEnvironmentsFn == nil {
		return nil, nil
	}
	return f.ListEnvironmentsFn(ctx, project)
}

// ListDeployments records the call and runs ListDeploymentsFn when set.
func (f *Fake) ListDeployments(ctx context.Context, project string, envName string, limit int) ([]model.Deployment, error) {
	f.record("ListDeployments")
	if f.ListDeploymentsFn == nil {
		return nil, nil
	}
	return f.ListDeploymentsFn(ctx, project, envName, limit)
}

// ApproveDeployment records the call and runs ApproveDeploymentFn when set.
func (f *Fake) ApproveDeployment(ctx context.Context, project string, deploymentID int, approve bool, comment string) error {
	f.record("ApproveDeployment")
	if f.ApproveDeploymentFn == nil {
		return nil
	}
	return f.ApproveDeploymentFn(ctx, project, deploymentID, approve, comment)
}

// StopEnvironment records the call and runs StopEnvironmentFn when set.
func (f *Fake) StopEnvironment(ctx context.Context, project string, envID int) error {
	f.record("StopEnvironment")
	if f.StopEnvironmentFn == nil {
		return nil
	}
	return f.StopEnvironmentFn(ctx, project, envID)
}

// RollbackDeployment records the call and runs RollbackDeploymentFn when set.
func (f *Fake) RollbackDeployment(ctx context.Context, project string, target model.Deployment) (model.JobState, error) {
	f.record("RollbackDeployment")
	if f.RollbackDeploymentFn == nil {
		return model.JobState{}, nil
	}
	return f.RollbackDeploymentFn(ctx, project, target)
}

// ListProjectJobs records the call and runs ListProjectJobsFn when set.
func (f *Fake) ListProjectJobs(ctx context.Context, project string, statuses []model.Status, limit int) ([]model.ProjectJob, error) {
	f.record("ListProjectJobs")
	if f.ListProjectJobsFn == nil {
		return nil, nil
	}
	return f.ListProjectJobsFn(ctx, project, statuses, limit)
}

// ListSchedules records the call and runs ListSchedulesFn when set.
func (f *Fake) ListSchedules(ctx context.Context, project string) ([]model.Schedule, error) {
	f.record("ListSchedules")
	if f.ListSchedulesFn == nil {
		return nil, nil
	}
	return f.ListSchedulesFn(ctx, project)
}

// PlaySchedule records the call and runs PlayScheduleFn when set.
func (f *Fake) PlaySchedule(ctx context.Context, project string, id int) error {
	f.record("PlaySchedule")
	if f.PlayScheduleFn == nil {
		return nil
	}
	return f.PlayScheduleFn(ctx, project, id)
}

// SetScheduleActive records the call and runs SetScheduleActiveFn when set.
func (f *Fake) SetScheduleActive(ctx context.Context, project string, id int, active bool) error {
	f.record("SetScheduleActive")
	if f.SetScheduleActiveFn == nil {
		return nil
	}
	return f.SetScheduleActiveFn(ctx, project, id, active)
}

// ListRunners records the call and runs ListRunnersFn when set.
func (f *Fake) ListRunners(ctx context.Context, project string) ([]model.Runner, error) {
	f.record("ListRunners")
	if f.ListRunnersFn == nil {
		return nil, nil
	}
	return f.ListRunnersFn(ctx, project)
}

// CountInstanceRunners records the call and runs CountInstanceRunnersFn when set.
func (f *Fake) CountInstanceRunners(ctx context.Context, project string) (int, error) {
	f.record("CountInstanceRunners")
	if f.CountInstanceRunnersFn == nil {
		return 0, nil
	}
	return f.CountInstanceRunnersFn(ctx, project)
}

// RunnerJobs records the call and runs RunnerJobsFn when set.
func (f *Fake) RunnerJobs(ctx context.Context, runnerID int, limit int) ([]model.ProjectJob, error) {
	f.record("RunnerJobs")
	if f.RunnerJobsFn == nil {
		return nil, nil
	}
	return f.RunnerJobsFn(ctx, runnerID, limit)
}

// SetRunnerPaused records the call and runs SetRunnerPausedFn when set.
func (f *Fake) SetRunnerPaused(ctx context.Context, runnerID int, paused bool) error {
	f.record("SetRunnerPaused")
	if f.SetRunnerPausedFn == nil {
		return nil
	}
	return f.SetRunnerPausedFn(ctx, runnerID, paused)
}

// CurrentUser records the call and runs CurrentUserFn when set.
func (f *Fake) CurrentUser(ctx context.Context) (model.User, error) {
	f.record("CurrentUser")
	if f.CurrentUserFn == nil {
		return model.User{}, nil
	}
	return f.CurrentUserFn(ctx)
}

// TokenScopes records the call and runs TokenScopesFn when set.
func (f *Fake) TokenScopes(ctx context.Context) ([]string, error) {
	f.record("TokenScopes")
	if f.TokenScopesFn == nil {
		return nil, nil
	}
	return f.TokenScopesFn(ctx)
}

// RateLimit returns Stats; it is not recorded because the shell calls it every frame.
func (f *Fake) RateLimit() ratelimit.Stats {
	return f.Stats
}

// ServerInfo records the call and runs ServerInfoFn when set.
func (f *Fake) ServerInfo(ctx context.Context) (model.ServerInfo, error) {
	f.record("ServerInfo")
	if f.ServerInfoFn == nil {
		return model.ServerInfo{}, nil
	}
	return f.ServerInfoFn(ctx)
}
