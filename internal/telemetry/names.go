package telemetry

import "regexp"

// Action names are a fixed list: the payload never carries a name that is not
// here, so nothing typed by the user or read from GitLab can reach it.
const (
	ActionPromptCopy     = "prompt_copy" // part of the receiver contract; nothing sends it yet
	ActionRetryPipeline  = "retry_pipeline"
	ActionCancelPipeline = "cancel_pipeline"
	ActionRetryJob       = "retry_job"
	ActionCancelJob      = "cancel_job"
	ActionPlayJob        = "play_job"
	ActionCopyText       = "copy_text"
	ActionScheduleAction = "schedule_action"
	ActionEnvironment    = "environment_action"
	ActionMergeRequest   = "mr_action"
	ActionRunnerAction   = "runner_action"
	ActionRunPipeline    = "run_pipeline"
)

var knownActions = map[string]bool{
	ActionPromptCopy: true, ActionRetryPipeline: true, ActionCancelPipeline: true,
	ActionRetryJob: true, ActionCancelJob: true, ActionPlayJob: true,
	ActionCopyText: true, ActionScheduleAction: true,
	ActionEnvironment: true, ActionMergeRequest: true, ActionRunnerAction: true,
	ActionRunPipeline: true,
}

// Actions is the set of action names Action accepts.
func Actions() []string {
	out := make([]string, 0, len(knownActions))
	for k := range knownActions {
		out = append(out, k)
	}
	return out
}

const (
	maxKeys     = 64
	maxValue    = 100000
	maxBodySize = 8 << 10
)

// keyPattern is the contract's rule for every map key.
var keyPattern = regexp.MustCompile(`^[a-z_]{1,32}$`)

// uuidPattern accepts the lower-case UUIDv4 form the client generates.
var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// themePattern is the shape of a built-in theme name.
var themePattern = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// versionPattern is what a release version looks like; anything else is dropped.
var versionPattern = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,32}$`)
