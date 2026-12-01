package gitlab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// maxTraceBody bounds one trace read so a hostile or huge log cannot exhaust memory.
const maxTraceBody = 64 << 20

// ErrTraceCapped is returned by JobTrace, together with the bytes read so far,
// when a server that ignores Range (it answers 200 with the whole log) has more
// than maxTraceBody bytes: nothing past that point can be read. Callers keep the
// bytes and the offset; the log of a running job is not final yet, so they keep
// polling the job status and treat the log as cut only once the job is terminal.
// A later 206 would be picked up from the same offset.
var ErrTraceCapped = errors.New("job trace: server returns the whole log and it exceeds the 64 MiB read limit")

const defaultProjectJobsLimit = 100

const projectJobsQuery = `query($p: ID!, $statuses: [CiJobStatus!], $first: Int) {
  project(fullPath: $p) {
    jobs(statuses: $statuses, first: $first) {
      nodes {
        id name status duration startedAt queuedDuration allowFailure
        retryable cancelable playable failureMessage refName createdAt
        detailedStatus { action { confirmationMessage } }
        stage { name }
        runner { description }
        pipeline { iid }
      }
    }
  }
}`

type projectJobNode struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Status         string   `json:"status"`
	Duration       *int     `json:"duration"`
	StartedAt      *string  `json:"startedAt"`
	QueuedDuration *float64 `json:"queuedDuration"`
	AllowFailure   bool     `json:"allowFailure"`
	Retryable      bool     `json:"retryable"`
	Cancelable     bool     `json:"cancelable"`
	Playable       bool     `json:"playable"`
	FailureMessage *string  `json:"failureMessage"`
	RefName        string   `json:"refName"`
	CreatedAt      *string  `json:"createdAt"`
	Stage          *struct {
		Name string `json:"name"`
	} `json:"stage"`
	Runner *struct {
		Description string `json:"description"`
	} `json:"runner"`
	Pipeline *struct {
		IID string `json:"iid"`
	} `json:"pipeline"`
	DetailedStatus *struct {
		Action *struct {
			ConfirmationMessage *string `json:"confirmationMessage"`
		} `json:"action"`
	} `json:"detailedStatus"`
}

type projectJobsData struct {
	Project *struct {
		Jobs struct {
			Nodes []projectJobNode `json:"nodes"`
		} `json:"jobs"`
	} `json:"project"`
}

func (c *client) GetJob(ctx context.Context, project string, jobID int) (model.JobState, error) {
	// client-go's Job.Pipeline lacks the pipeline iid, so decode the payload ourselves.
	req, err := c.rest.NewRequest(http.MethodGet, fmt.Sprintf("projects/%s/jobs/%d", gl.PathEscape(project), jobID), nil, []gl.RequestOptionFunc{gl.WithContext(ctx)})
	if err != nil {
		return model.JobState{}, err
	}
	var j struct {
		ID       int     `json:"id"`
		Name     string  `json:"name"`
		Stage    string  `json:"stage"`
		Status   string  `json:"status"`
		Duration float64 `json:"duration"`
		Runner   struct {
			Description string `json:"description"`
		} `json:"runner"`
		Pipeline struct {
			IID int `json:"iid"`
		} `json:"pipeline"`
	}
	if _, err := c.rest.Do(req, &j); err != nil {
		return model.JobState{}, err
	}
	return model.JobState{
		ID:          j.ID,
		Name:        textsafe.Text(j.Name),
		Stage:       textsafe.Text(j.Stage),
		Status:      toStatus(j.Status),
		Duration:    time.Duration(j.Duration * float64(time.Second)),
		Runner:      textsafe.Text(j.Runner.Description),
		PipelineIID: j.Pipeline.IID,
	}, nil
}

// JobTrace reads the trace from offset with a Range request. next is the
// number of trace bytes known after this read: offset+len(data) on 206, the
// full length on 200, and offset itself on 416 (nothing new).
//
// GitLab ignores HTTP Range for live (unarchived) traces and responds 200 with
// the full body from byte 0. Slicing body[offset:] returns only the unread
// suffix (or empty when offset is at or past the end) so live polling never
// restarts or doubles the document. Because each read is capped at
// maxTraceBody, a 200 response when offset >= maxTraceBody can yield no unread
// bytes; JobTrace skips reading resp.Body and returns an empty slice at offset
// to avoid repeatedly downloading maxTraceBody per poll. A 200 whose known
// Content-Length is at or below offset is answered the same way without reading
// the body; chunked 200 answers are sliced from offset after reading. A 200
// answer longer than maxTraceBody, or any 200 at offset >= maxTraceBody, returns
// the readable bytes with ErrTraceCapped, except that a Content-Length at or
// below offset (a complete log of exactly maxTraceBody bytes) is not a cap.
// Known limit: a chunked answer cannot be told from a longer log, so a complete
// chunked log of exactly maxTraceBody bytes reports the cap on the next poll.
func (c *client) JobTrace(ctx context.Context, project string, jobID int, offset int64) ([]byte, int64, error) {
	if offset < 0 {
		offset = 0
	}
	u := fmt.Sprintf("%s/api/v4/projects/%s/jobs/%d/trace", c.baseURL, url.PathEscape(project), jobID)
	req, err := c.newRawRequest(withBodyMode(ratelimit.WithMaxBody(ctx, maxTraceBody), modeRaw), http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("job trace: cannot build request: %w", err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	// A finished trace may be served from object storage through a redirect.
	resp, err := c.downloadClient().Do(req)
	if err != nil {
		return nil, 0, c.requestFailure(ctx, "job trace", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusRequestedRangeNotSatisfiable:
		return nil, offset, nil
	case http.StatusPartialContent, http.StatusOK:
	default:
		return nil, 0, c.statusError(resp, "job trace")
	}
	if resp.StatusCode == http.StatusOK && offset > 0 && resp.ContentLength >= 0 && resp.ContentLength <= offset {
		// The announced full length shows nothing is unread: skip the body.
		return []byte{}, resp.ContentLength, nil
	}
	if resp.StatusCode == http.StatusOK && offset >= maxTraceBody {
		return []byte{}, offset, ErrTraceCapped
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTraceBody))
	if err != nil {
		return nil, 0, readFailure(ctx.Err, "job trace", err)
	}
	if resp.StatusCode == http.StatusPartialContent {
		return body, offset + int64(len(body)), nil
	}
	total := int64(len(body))
	var capped error
	if total == maxTraceBody && moreAfter(resp.Body) {
		capped = ErrTraceCapped
	}
	if offset >= total {
		return []byte{}, total, capped
	}
	return body[offset:], total, capped
}

func (c *client) ListProjectJobs(ctx context.Context, project string, statuses []model.Status, limit int) ([]model.ProjectJob, error) {
	if limit <= 0 {
		limit = defaultProjectJobsLimit
	}
	vars := map[string]any{"p": project, "first": limit}
	if len(statuses) > 0 {
		upper := make([]string, len(statuses))
		for i, s := range statuses {
			upper[i] = strings.ToUpper(string(s))
		}
		vars["statuses"] = upper
	}

	var data projectJobsData
	if err := c.graphql(ctx, projectJobsQuery, vars, &data); err != nil {
		return nil, err
	}
	if data.Project == nil {
		return nil, notFound("project %q not found or not accessible", project)
	}

	nodes := data.Project.Jobs.Nodes
	out := make([]model.ProjectJob, 0, len(nodes))
	for _, nd := range nodes {
		out = append(out, toProjectJob(nd))
	}
	return out, nil
}

func toProjectJob(nd projectJobNode) model.ProjectJob {
	pj := model.ProjectJob{
		Job: model.Job{
			ID:           gidNumber(nd.ID),
			Name:         textsafe.Text(nd.Name),
			Status:       toStatus(nd.Status),
			AllowFailure: nd.AllowFailure,
			Retryable:    nd.Retryable,
			Cancelable:   nd.Cancelable,
			Playable:     nd.Playable,
		},
		Ref: textsafe.Ident(nd.RefName),
	}
	if nd.Stage != nil {
		pj.Stage = textsafe.Text(nd.Stage.Name)
	}
	if nd.Duration != nil {
		pj.Duration = time.Duration(*nd.Duration) * time.Second
	}
	pj.StartedAt = parseTimePtr(nd.StartedAt)
	if nd.QueuedDuration != nil {
		pj.QueuedDuration = time.Duration(*nd.QueuedDuration * float64(time.Second))
	}
	if nd.Runner != nil {
		pj.Runner = textsafe.Text(nd.Runner.Description)
	}
	msg := failureMessagePtr(nd.FailureMessage)
	if msg != nil {
		pj.FailureMessage = *msg
	}
	pj.FailureReason = failureReasonFor(pj.Status, msg)
	if nd.DetailedStatus != nil && nd.DetailedStatus.Action != nil && nd.DetailedStatus.Action.ConfirmationMessage != nil {
		pj.ManualConfirm = textsafe.Text(*nd.DetailedStatus.Action.ConfirmationMessage)
	}
	if nd.Pipeline != nil {
		pj.PipelineIID, _ = strconv.Atoi(nd.Pipeline.IID)
	}
	pj.CreatedAt = parseTimePtr(nd.CreatedAt)
	return pj
}

// failureReasonCodes maps GitLab's human failure messages back to the REST
// failure_reason codes. GraphQL CiJob exposes only failureMessage (verified
// against gitlab.com's schema: no failureReason field), and one REST call per
// job would break the rate-limit budget.
// Source: gitlab-org/gitlab app/presenters/commit_status_presenter.rb,
// CALLOUT_FAILURE_MESSAGES, taken on 2026-11-28 (the "Job|" prefix stripped;
// when reasons share a message the first one wins). script_failure has a nil
// message and is handled in failureReasonFor.
var failureReasonCodes = map[string]string{
	"There is an unknown failure, please try again":                                                                                                                   "unknown_failure",
	"There has been an API failure, please try again":                                                                                                                 "api_failure",
	"There has been a timeout failure or the job got stuck. Check your timeout limits or try again":                                                                   "stuck_or_timeout_failure",
	"There has been a runner system failure, please try again":                                                                                                        "runner_system_failure",
	"There has been a configuration error. Check your job configuration or contact your runner administrator.":                                                        "runner_configuration_error",
	"The runner could not reach an external dependency. Please try again.":                                                                                            "runner_external_dependency_failure",
	"The runner process was interrupted before this job could finish. The job is safe to retry.":                                                                      "runner_interrupted",
	"The suspended environment is no longer available. It may have expired.":                                                                                          "runtime_environment_unavailable",
	"There has been a missing dependency failure":                                                                                                                     "missing_dependency_failure",
	"No runners support the requirements to run this job.":                                                                                                            "runner_unsupported",
	"Delayed job could not be executed by some reason, please try again":                                                                                              "stale_schedule",
	"The script exceeded the maximum execution time set for the job":                                                                                                  "job_execution_timeout",
	"The job was stuck in pending state with matching runners available. Check your job configuration or try again":                                                   "stuck_pending_with_matching_runners",
	"The job was stuck in pending state with no matching runners available. Check your runner tags or configuration":                                                  "stuck_pending_no_matching_runners",
	"The job was running but showed no activity for an extended period. Check your job script or try again":                                                           "no_updates_running",
	"The job was canceling but showed no activity for an extended period. Try again":                                                                                  "no_updates_canceling",
	"The running job exceeded the maximum execution time set for the job":                                                                                             "server_timeout_running",
	"The canceling job exceeded the maximum execution time set for the job":                                                                                           "server_timeout_canceling",
	"The job is archived and cannot be run":                                                                                                                           "archived_failure",
	"The job failed to complete prerequisite tasks":                                                                                                                   "unmet_prerequisites",
	"The scheduler failed to assign job to the runner, please try again or contact system administrator":                                                              "scheduler_failure",
	"There has been an unknown job problem, please contact your system administrator with the job ID to review the logs":                                              "data_integrity_failure",
	"The deployment job is older than the previously succeeded deployment job, and therefore cannot be run":                                                           "forward_deployment_failure",
	"This job could not be executed because it would create infinitely looping pipelines":                                                                             "pipeline_loop_detected",
	"This job could not be executed because of insufficient permissions to track the upstream project.":                                                               "insufficient_upstream_permissions",
	"This job could not be executed because upstream bridge project could not be found.":                                                                              "upstream_bridge_project_not_found",
	"This job could not be executed because downstream pipeline trigger definition is invalid":                                                                        "invalid_bridge_trigger",
	"This job could not be executed because the trigger:project value resolved to a blank value. Check that the variables or inputs used in trigger:project are set.": "downstream_project_trigger_resolved_to_empty",
	"This job could not be executed because downstream bridge project could not be found":                                                                             "downstream_bridge_project_not_found",
	"The environment this job is deploying to is protected. Only users with permission may successfully run this job.":                                                "protected_environment_failure",
	"This job could not be executed because of insufficient permissions to create a downstream pipeline":                                                              "insufficient_bridge_permissions",
	"This job belongs to a child pipeline and cannot create further child pipelines":                                                                                  "bridge_pipeline_is_child_pipeline",
	"The downstream pipeline could not be created":                                                                                                                    "downstream_pipeline_creation_failed",
	"The secrets provider can not be found. Check your CI/CD variables and try again.":                                                                                "secrets_provider_not_found",
	"This job failed to retrieve secrets because it does not have access to GitLab Secrets Manager.":                                                                  "secrets_manager_access_denied",
	"This job failed to retrieve secrets because a secret source group is not the project group or one of its parent groups.":                                         "secrets_manager_source_not_accessible",
	"You reached the maximum depth of child pipelines":                                                                                                                "reached_max_descendant_pipelines_depth",
	"The downstream pipeline tree is too large":                                                                                                                       "reached_max_pipeline_hierarchy_size",
	"The job belongs to a deleted project":                                                                                                                            "project_deleted",
	"The user who created this job is blocked":                                                                                                                        "user_blocked",
	"No more compute minutes available":                                                                                                                               "ci_quota_exceeded",
	"No matching runner available":                                                                                                                                    "no_matching_runner",
	"The job log size limit was reached":                                                                                                                              "trace_size_exceeded",
	"The CI/CD is disabled for this project":                                                                                                                          "builds_disabled",
	"This job could not be executed because it would create an environment with an invalid parameter.":                                                                "environment_creation_failure",
	"This job could not be executed because its rules could not be evaluated. Check the rules keyword in the CI/CD configuration for this job.":                       "rules_parse_failure",
	"This deployment job was rejected.":                                                                                                                               "deployment_rejected",
	"This job could not be executed because group IP address restrictions are enabled, and the runner's IP address is not in the allowed range.":                      "ip_restriction_failure",
	"Duo Agent Platform cannot run on this runner. Duo jobs run only on instance-wide or top-level group runners, and some flows only on GitLab-hosted runners. Be sure to remove the gitlab--duo tag from this runner to avoid it picking these jobs.": "duo_workflow_not_allowed",
	"The Duo Workflow job failed because the runner could not connect to the Duo Agent Platform. Check your network configuration and try again.":                                                                                                       "duo_workflow_connection_failure",
	"The deployment job is older than the latest deployment, and therefore failed.":                                                                                                                                                                     "failed_outdated_deployment_job",
	"Too many downstream pipelines triggered in the last minute. Try again later.":                                                                                                                                                                      "reached_downstream_pipeline_trigger_rate_limit",
	"The Job Router failed to run this job.": "job_router_failure",
	"This job could not be executed because the pipeline variables file is missing from storage. Run a new pipeline.": "pipeline_variables_file_missing",
	"The CI job token has expired. The job may have exceeded the maximum time limit.":                                 "job_token_expired",
	"ID token issuance is disabled in CI because a project path in the `sub` claim was previously used by a different project. To restore ID tokens, set `ci_id_token_sub_claim_components` to start with the ID component that matches the path component (`project_id`, `job_project_id`, or `source_project_id`) and update your cloud trust policy to match.": "id_token_burned_project_path",
	"This job could not be executed because an ID token sets `target_audience` but its `aud` is not the token exchange URL. Set `aud` to `$CI_SERVER_URL/api/v4/token_exchange`, or remove `target_audience`.":                                                                                                                                                    "id_token_target_audience_not_allowed",
}

// failureReasonFor returns the failure_reason code for a failed job: a known
// failureMessage maps to its code and a failed job without a message is a
// script_failure. GraphQL failureMessage may carry text after the table
// message (a detail, or a help link), so the longest known message that is a
// prefix followed by a space also matches. Unknown or localised messages give
// "", and the detail line still shows the message.
func failureReasonFor(status model.Status, msg *string) string {
	if msg == nil || *msg == "" {
		if status == model.StatusFailed {
			return "script_failure"
		}
		return ""
	}
	if code, ok := failureReasonCodes[*msg]; ok {
		return code
	}
	best := ""
	for k := range failureReasonCodes {
		if len(k) > len(best) && strings.HasPrefix(*msg, k+" ") {
			best = k
		}
	}
	return failureReasonCodes[best]
}

// moreAfter reports whether body holds at least one more byte. The cap of the
// request (maxTraceBody, set through ratelimit.WithMaxBody) answers the probe
// with ErrBodyTooLarge.
func moreAfter(body io.Reader) bool {
	var probe [1]byte
	n, err := io.ReadFull(body, probe[:])
	return n > 0 || errors.Is(err, ratelimit.ErrBodyTooLarge)
}
