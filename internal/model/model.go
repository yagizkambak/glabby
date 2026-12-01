// Package model holds the domain types shared by the client, poller and UI.
package model

import "time"

// Status is a lowercase GitLab pipeline/job status.
type Status string

// Known statuses.
const (
	StatusCreated            Status = "created"
	StatusWaitingForResource Status = "waiting_for_resource"
	StatusPreparing          Status = "preparing"
	StatusPending            Status = "pending"
	StatusRunning            Status = "running"
	StatusSuccess            Status = "success"
	StatusFailed             Status = "failed"
	StatusCanceled           Status = "canceled"
	StatusSkipped            Status = "skipped"
	StatusManual             Status = "manual"
	StatusScheduled          Status = "scheduled"
)

// Terminal reports whether the status can no longer change on its own.
func (s Status) Terminal() bool {
	switch s {
	case StatusSuccess, StatusFailed, StatusCanceled, StatusSkipped:
		return true
	}
	return false
}

// StageSummary is a stage name with its aggregate status.
type StageSummary struct {
	Name   string
	Status Status
}

// Pipeline is a CI pipeline as shown in lists.
type Pipeline struct {
	ID, IID   int
	Status    Status
	Ref, SHA  string // SHA is the short 8-char form
	Source    string
	Title     string // commit title
	Author    string // username
	CreatedAt time.Time
	Duration  time.Duration
	Stages    []StageSummary
}

// User is the authenticated GitLab user.
type User struct {
	ID       int
	Username string
	Name     string
}

// Page is one page of a paginated listing. Next == "" means there are no more
// pages (GraphQL endCursor or REST page number). Total is the server's count
// of all items, or 0 when it is unknown.
type Page[T any] struct {
	Items []T
	Next  string
	Total int
}

// Group is a GitLab group or subgroup.
type Group struct {
	ID       int
	FullPath string
	Name     string
}

// Project is a GitLab project as shown in the picker.
type Project struct {
	ID           int
	FullPath     string
	Name         string
	Description  string
	LastActivity time.Time
}

// PipelineRef points at a pipeline, possibly in another project.
type PipelineRef struct {
	Project     string
	ID, IID     int
	Status      Status
	SourceJob   string
	Unavailable bool
}

// Job is one CI job in a pipeline graph.
type Job struct {
	ID             int
	Name, Stage    string
	Status         Status
	Duration       time.Duration
	StartedAt      time.Time
	QueuedDuration time.Duration
	Coverage       float64
	HasCoverage    bool
	Runner         string
	FailureMessage string
	Artifacts      []string
	AllowFailure   bool
	Retryable      bool
	Cancelable     bool
	Playable       bool
	Needs          []string     // job names
	Bridge         bool         // trigger job
	Downstream     *PipelineRef // set for bridges that already triggered
	ManualConfirm  string       // manual_confirmation text, "" if none
}

// Variable is one CI/CD variable passed to a new pipeline or manual job.
type Variable struct {
	Key   string
	Value string
	File  bool
}

// InputType is the declared type of a GitLab CI spec:input.
type InputType string

// Known spec:input types.
const (
	InputString  InputType = "STRING"
	InputNumber  InputType = "NUMBER"
	InputBoolean InputType = "BOOLEAN"
	InputArray   InputType = "ARRAY"
)

// PipelineInput describes one spec:input declared in a project's CI config.
type PipelineInput struct {
	Name        string
	Type        InputType
	Description string
	Default     any
	Required    bool
	Options     []string
}

// CreatePipelineRequest holds the inputs for creating a new pipeline.
type CreatePipelineRequest struct {
	Ref       string
	Variables []Variable
	Inputs    map[string]any
}

// Ref is a branch or tag selectable when creating a pipeline.
type Ref struct {
	Name    string
	Tag     bool
	Default bool
}

// Stage is a pipeline stage with its jobs.
type Stage struct {
	Name   string
	Status Status
	Jobs   []Job
}

// PipelineGraph is a pipeline with its stages, jobs and linked pipelines.
type PipelineGraph struct {
	Pipeline   Pipeline
	Stages     []Stage
	Upstream   *PipelineRef
	Downstream []PipelineRef
	// Truncated is true when the stage groups or jobs had another page that was not fetched.
	Truncated bool
}

// JobState is the state of a single job as shown by the log view.
type JobState struct {
	ID          int
	Name, Stage string
	Status      Status
	Duration    time.Duration
	Runner      string
	PipelineIID int
}

// MergeRequest is a GitLab merge request as shown in :mr.
type MergeRequest struct {
	IID                           int
	Title, Author, Source, Target string
	Draft                         bool
	Pipeline                      *Pipeline // head pipeline; nil when none
	ApprovalsGiven                int
	ApprovalsNeeded               int    // -1 when the server lacks approvalsRequired
	MergeStatus                   string // GitLab detailedMergeStatus, e.g. "mergeable", "ci_must_pass", "discussions_not_resolved", "draft_status", "conflict"; empty when unknown
	UnresolvedThreads             int
	ApprovedByMe                  bool     // the authenticated user approved it
	ApprovedBy                    []string // usernames of approvers
	SquashOnMerge, SquashReadOnly bool     // project squash default; read-only when the project enforces it
	RemoveSourceBranch            bool     // delete the source branch on merge (MR or project default)
	ForceRemoveSourceBranch       bool     // the project forces source branch removal
	Additions, Deletions, Files   int
	Labels                        []string
	UpdatedAt                     time.Time
}

// Environment is a GitLab deployment environment as shown in :env.
type Environment struct {
	ID                int
	Name, Tier, State string // State: available, stopping, stopped
	Last              *Deployment
	// Truncated is set on every item when the list it came from had more entries than were fetched.
	Truncated       bool
	ApprovalsNeeded int
	ApproverGroups  []string
}

// Deployment is one deployment record for an environment.
type Deployment struct {
	ID, IID         int
	Status          string // created, running, success, failed, canceled, blocked
	Ref, SHA, User  string
	CreatedAt       time.Time
	DeployableJobID int // job to retry for a rollback
	PipelineID      int
	ApprovalsGiven  int // approvals with status "approved" only; rejected, pending and empty statuses do not count
}

// ProjectJob is a job listed across pipelines in :jobs or on a runner in :runners.
type ProjectJob struct {
	Job
	PipelineIID   int
	Ref           string
	FailureReason string
	CreatedAt     time.Time
}

// Schedule is a GitLab pipeline schedule as shown in :schedules.
// Variable values are never stored here; only keys are kept.
type Schedule struct {
	ID                        int
	Description, Cron, CronTZ string
	Ref                       string
	Active                    bool
	NextRunAt                 time.Time
	Owner                     string
	Last                      *Pipeline
	VariableKeys              []string // keys only, never values
	History                   []Status // last 5 pipelines, newest last
	// Truncated is set on every item when the list it came from had more entries than were fetched.
	Truncated bool
}

// Runner is a GitLab CI runner as shown in :runners.
type Runner struct {
	ID                          int
	Description, Type           string // project_type, group_type, instance_type
	Status                      string // online, offline, stale, never_contacted
	Paused, Busy                bool
	Tags                        []string
	Version, Executor, Platform string
	ContactedAt                 time.Time
	// Truncated is set on every item when the list it came from had more entries than were fetched.
	Truncated bool
}

// Artifact is one downloadable file of a job.
type Artifact struct {
	Name     string // textsafe.Text
	Type     string // enumText: "archive", "junit", ...
	Size     int64
	ExpireAt time.Time // zero: never
}

// Expired reports whether GitLab no longer stores the file at now.
func (a Artifact) Expired(now time.Time) bool {
	return !a.ExpireAt.IsZero() && !a.ExpireAt.After(now)
}
