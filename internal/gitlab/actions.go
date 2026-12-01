package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const refsPageSize = 20

const pipelineInputsQuery = `query($project: ID!, $ref: String!) {
  project(fullPath: $project) {
    ciPipelineCreationInputs(ref: $ref) {
      name type description default required options
    }
  }
}`

type pipelineInputsData struct {
	Project *struct {
		Inputs []struct {
			Name        string   `json:"name"`
			Type        string   `json:"type"`
			Description string   `json:"description"`
			Default     any      `json:"default"`
			Required    bool     `json:"required"`
			Options     []string `json:"options"`
		} `json:"ciPipelineCreationInputs"`
	} `json:"project"`
}

func (c *client) RetryPipeline(ctx context.Context, project string, pipelineID int) (model.Pipeline, error) {
	p, _, err := c.rest.Pipelines.RetryPipelineBuild(project, int64(pipelineID), gl.WithContext(ctx))
	if err != nil {
		return model.Pipeline{}, wrapWriteError("retry pipeline", err)
	}
	return toRESTPipeline(p), nil
}

func (c *client) CancelPipeline(ctx context.Context, project string, pipelineID int) (model.Pipeline, error) {
	p, _, err := c.rest.Pipelines.CancelPipelineBuild(project, int64(pipelineID), gl.WithContext(ctx))
	if err != nil {
		return model.Pipeline{}, wrapWriteError("cancel pipeline", err)
	}
	return toRESTPipeline(p), nil
}

type createPipelineVariable struct {
	Key          string               `json:"key"`
	Value        string               `json:"value"`
	VariableType gl.VariableTypeValue `json:"variable_type"`
}

type createPipelineBody struct {
	Ref       string                   `json:"ref"`
	Variables []createPipelineVariable `json:"variables,omitempty"`
	Inputs    map[string]any           `json:"inputs,omitempty"`
}

func (c *client) CreatePipeline(ctx context.Context, project string, req model.CreatePipelineRequest) (model.Pipeline, error) {
	body := createPipelineBody{
		Ref:       req.Ref,
		Variables: pipelineVariables(req.Variables),
	}
	if len(req.Inputs) > 0 {
		for k, val := range req.Inputs {
			if err := validatePipelineInputValue(val); err != nil {
				return model.Pipeline{}, fmt.Errorf("create pipeline: input %q: %w", k, err)
			}
		}
		body.Inputs = req.Inputs
	}
	// client-go's PipelineInputValueType only permits []string, not []any; send
	// the JSON body directly so GitLab spec:inputs array element types survive.
	httpReq, err := c.rest.NewRequest(http.MethodPost, fmt.Sprintf("projects/%s/pipeline", gl.PathEscape(project)), body, []gl.RequestOptionFunc{gl.WithContext(ctx)})
	if err != nil {
		return model.Pipeline{}, wrapWriteError("create pipeline", err)
	}
	var p gl.Pipeline
	if _, err := c.rest.Do(httpReq, &p); err != nil {
		return model.Pipeline{}, wrapWriteError("create pipeline", err)
	}
	return toRESTPipeline(&p), nil
}

func pipelineVariables(in []model.Variable) []createPipelineVariable {
	if len(in) == 0 {
		return nil
	}
	vars := make([]createPipelineVariable, 0, len(in))
	for _, v := range in {
		vt := gl.EnvVariableType
		if v.File {
			vt = gl.FileVariableType
		}
		vars = append(vars, createPipelineVariable{
			Key:          v.Key,
			Value:        v.Value,
			VariableType: vt,
		})
	}
	return vars
}

func validatePipelineInputValue(val any) error {
	return validateInputValue(val, false)
}

func validateInputValue(val any, allowNil bool) error {
	switch v := val.(type) {
	case nil:
		if allowNil {
			return nil
		}
		return fmt.Errorf("unsupported input type %T", val)
	case string, int, int64, bool, []string:
		return nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return errors.New("non-finite float input")
		}
		return nil
	case []any:
		return validateInputSlice(v)
	case map[string]any:
		return validateInputMap(v)
	default:
		return fmt.Errorf("unsupported input type %T", val)
	}
}

func validateInputSlice(s []any) error {
	for _, elem := range s {
		if err := validateInputValue(elem, true); err != nil {
			return err
		}
	}
	return nil
}

func validateInputMap(m map[string]any) error {
	for _, elem := range m {
		if err := validateInputValue(elem, true); err != nil {
			return err
		}
	}
	return nil
}

func toRESTPipeline(p *gl.Pipeline) model.Pipeline {
	if p == nil {
		return model.Pipeline{}
	}
	sha := shortSHA(p.SHA)
	mp := model.Pipeline{
		ID:       int(p.ID),
		IID:      int(p.IID),
		Status:   toStatus(p.Status),
		Ref:      textsafe.Ident(p.Ref),
		SHA:      sha,
		Source:   enumText(string(p.Source)),
		Duration: time.Duration(p.Duration) * time.Second,
	}
	if p.CreatedAt != nil {
		mp.CreatedAt = *p.CreatedAt
	}
	if p.User != nil {
		mp.Author = textsafe.Ident(p.User.Username)
	}
	return mp
}

func (c *client) RetryJob(ctx context.Context, project string, jobID int) (model.JobState, error) {
	return c.retryJob(ctx, project, jobID, "retry job")
}

func (c *client) retryJob(ctx context.Context, project string, jobID int, op string) (model.JobState, error) {
	j, _, err := c.rest.Jobs.RetryJob(project, int64(jobID), gl.WithContext(ctx))
	if err != nil {
		return model.JobState{}, wrapWriteError(op, err)
	}
	return toRESTJobState(j), nil
}

func (c *client) CancelJob(ctx context.Context, project string, jobID int) (model.JobState, error) {
	j, _, err := c.rest.Jobs.CancelJob(project, int64(jobID), gl.WithContext(ctx))
	if err != nil {
		return model.JobState{}, wrapWriteError("cancel job", err)
	}
	return toRESTJobState(j), nil
}

func (c *client) PlayJob(ctx context.Context, project string, jobID int, vars []model.Variable) (model.JobState, error) {
	opt := &gl.PlayJobOptions{}
	if len(vars) > 0 {
		jvs := make([]*gl.JobVariableOptions, 0, len(vars))
		for _, v := range vars {
			vt := gl.EnvVariableType
			if v.File {
				vt = gl.FileVariableType
			}
			jvs = append(jvs, &gl.JobVariableOptions{
				Key:          gl.Ptr(v.Key),
				Value:        gl.Ptr(v.Value),
				VariableType: gl.Ptr(vt),
			})
		}
		opt.JobVariablesAttributes = &jvs
	}
	j, _, err := c.rest.Jobs.PlayJob(project, int64(jobID), opt, gl.WithContext(ctx))
	if err != nil {
		return model.JobState{}, wrapWriteError("play job", err)
	}
	return toRESTJobState(j), nil
}

func toRESTJobState(j *gl.Job) model.JobState {
	if j == nil {
		return model.JobState{}
	}
	return model.JobState{
		ID:       int(j.ID),
		Name:     textsafe.Text(j.Name),
		Stage:    textsafe.Text(j.Stage),
		Status:   toStatus(j.Status),
		Duration: time.Duration(j.Duration * float64(time.Second)),
		Runner:   textsafe.Text(j.Runner.Description),
	}
}

func (c *client) ListRefs(ctx context.Context, project, query string) ([]model.Ref, error) {
	bOpts := &gl.ListBranchesOptions{ListOptions: gl.ListOptions{Page: 1, PerPage: refsPageSize}}
	tOpts := &gl.ListTagsOptions{ListOptions: gl.ListOptions{Page: 1, PerPage: refsPageSize}}
	if query != "" {
		bOpts.Search = gl.Ptr(query)
		tOpts.Search = gl.Ptr(query)
	}
	branches, _, err := c.rest.Branches.ListBranches(project, bOpts, gl.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	tags, _, err := c.rest.Tags.ListTags(project, tOpts, gl.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	refs := make([]model.Ref, 0, len(branches)+len(tags))
	for _, b := range branches {
		if b != nil && b.Default {
			refs = append(refs, model.Ref{Name: b.Name, Default: true})
		}
	}
	for _, b := range branches {
		if b != nil && !b.Default {
			refs = append(refs, model.Ref{Name: b.Name})
		}
	}
	for _, t := range tags {
		if t == nil {
			continue
		}
		refs = append(refs, model.Ref{Name: t.Name, Tag: true})
	}
	return refs, nil
}

func (c *client) PipelineInputs(ctx context.Context, project, ref string) ([]model.PipelineInput, error) {
	var data pipelineInputsData
	vars := map[string]any{"project": project, "ref": ref}
	if err := c.graphql(ctx, pipelineInputsQuery, vars, &data); err != nil {
		return nil, err
	}
	if data.Project == nil {
		return nil, notFound("project %q not found or not accessible", project)
	}
	if len(data.Project.Inputs) == 0 {
		return nil, nil
	}
	out := make([]model.PipelineInput, 0, len(data.Project.Inputs))
	for _, in := range data.Project.Inputs {
		out = append(out, model.PipelineInput{
			Name:        textsafe.Text(in.Name),
			Type:        model.InputType(strings.ToUpper(enumText(in.Type))),
			Description: textsafe.Text(in.Description),
			Default:     in.Default, // raw: a value that is sent back; views sanitise when drawing
			Required:    in.Required,
			Options:     in.Options, // raw, like Default
		})
	}
	return out, nil
}

type writeError struct {
	text    string
	httpErr *HTTPError
	cause   error
}

func (e *writeError) Error() string { return e.text }

// UserText is the message to show as is; it wins over status-based wording.
func (e *writeError) UserText() string { return e.text }

// Unwrap exposes the HTTP error and the cause. A transport failure has no
// *HTTPError, so it is left out rather than wrapped as a typed nil.
func (e *writeError) Unwrap() []error {
	if e.httpErr == nil {
		return []error{e.cause}
	}
	return []error{e.httpErr, e.cause}
}

// wrapWriteError turns 403, 405, 406 and 409 REST responses into short,
// user-facing sentences while preserving *HTTPError and the status code for
// callers that inspect gitlab.StatusCode(err).
func wrapWriteError(op string, err error) error {
	if err == nil {
		return nil
	}
	status := StatusCode(err)
	if status == 0 && errors.Is(err, gl.ErrNotFound) { // client-go maps some 404s to a sentinel
		status = http.StatusNotFound
	}
	var prefix, detail string
	switch status {
	case http.StatusForbidden:
		prefix = "forbidden"
		detail = forbiddenDetail(op, err, status)
	case http.StatusUnauthorized:
		return fixedWriteError(op, status, err, "approve merge request", "already approved or not eligible")
	case http.StatusNotFound:
		return fixedWriteError(op, status, err, "unapprove merge request", "not approved")
	case http.StatusMethodNotAllowed, http.StatusNotAcceptable:
		prefix, detail = notAllowedWording(op, err, status)
	case http.StatusConflict:
		prefix = "conflict"
		detail = firstNonEmpty(extractRESTMessage(err, status), "state changed, refresh and retry")
	default:
		return otherWriteError(op, status, err)
	}
	return &writeError{
		text:    prefix + ": " + detail,
		httpErr: &HTTPError{StatusCode: status, Op: op, Message: detail},
		cause:   err,
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// fixedWriteError rewords err with text only for the one operation wantOp; any
// other operation keeps the original error.
func fixedWriteError(op string, status int, err error, wantOp, text string) error {
	if op != wantOp {
		return err
	}
	return &writeError{text: text, httpErr: &HTTPError{StatusCode: status, Op: op, Message: text}, cause: err}
}

func forbiddenDetail(op string, err error, status int) string {
	fallback := "insufficient permissions"
	if op == "update runner" {
		fallback = "needs maintainer role"
	}
	return firstNonEmpty(extractRESTMessage(err, status), fallback)
}

func notAllowedWording(op string, err error, status int) (prefix, detail string) {
	msg := extractRESTMessage(err, status)
	if op == "merge merge request" {
		return "not mergeable", firstNonEmpty(msg, "branch cannot be merged")
	}
	return "not allowed", firstNonEmpty(msg, op+" not allowed")
}

// otherWriteError covers the statuses with no special wording (400, 422, 500,
// ...) and transport errors, so no toast shows a request URL.
func otherWriteError(op string, status int, err error) error {
	var er *gl.ErrorResponse
	if errors.As(err, &er) {
		if status == 0 && er.Response != nil {
			status = er.Response.StatusCode
		}
		detail := extractRESTMessage(err, status)
		if detail == "" {
			detail = http.StatusText(status)
		}
		if detail == "" {
			detail = "unexpected HTTP status " + strconv.Itoa(status) // 399, 599: no phrase
		}
		return &writeError{text: op + ": " + detail, httpErr: &HTTPError{StatusCode: status, Op: op, Message: detail}, cause: err}
	}
	var ue *url.Error
	var rq requestError
	var ce cutError
	switch {
	case errors.As(err, &ce):
		return cutError{op: op, sentinel: ce.sentinel}
	case errors.As(err, &rq):
		return requestError{op: op, err: rq.err, read: rq.read}
	case errors.As(err, &ue):
		// not a writeError: its UserText would hide the TLS handshake hint
		return requestError{op: op, err: err}
	}
	return err
}

func extractRESTMessage(err error, status int) string {
	return statusMessage(restMessage(err, status))
}

func restMessage(err error, status int) string {
	var er *gl.ErrorResponse
	if errors.As(err, &er) {
		if msg := restBodyMessage(er.Body, status); msg != "" {
			return msg
		}
	}
	var he *HTTPError
	if errors.As(err, &he) {
		return cleanStatusPrefix(he.Message, status)
	}
	return ""
}

// restBodyMessage returns the first usable "message" or "error" value of a
// JSON error body.
func restBodyMessage(raw []byte, status int) string {
	if len(raw) == 0 {
		return ""
	}
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	for _, key := range []string{"message", "error"} {
		v, ok := body[key]
		if !ok {
			continue
		}
		if msg := cleanStatusPrefix(flattenErrorValue(v), status); msg != "" {
			return msg
		}
	}
	return ""
}

func flattenErrorValue(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			if s := flattenErrorValue(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			if s := flattenErrorValue(x[k]); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "; ")
	default:
		return ""
	}
}

func cleanStatusPrefix(raw string, status int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	statusText := http.StatusText(status)
	prefix := fmt.Sprintf("%d %s", status, statusText)
	if strings.EqualFold(s, prefix) || strings.EqualFold(s, statusText) {
		return ""
	}
	if len(s) > len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		s = strings.TrimLeft(s[len(prefix):], " -:")
	}
	return strings.TrimSpace(s)
}
