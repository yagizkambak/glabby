// Package gitlab is the GitLab API client: GraphQL for lists, REST (client-go)
// for the rest, both over the rate-limiting transport.
package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go"
	"golang.org/x/oauth2"
	"golang.org/x/time/rate"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// ListPipelinesOptions filters a pipeline listing. First 0 means 20.
type ListPipelinesOptions struct {
	Ref      string
	Status   model.Status
	Source   string
	Username string
	First    int
	After    string // GraphQL cursor from the previous page's Next
}

// ListMergeRequestsOptions filters a merge request listing.
type ListMergeRequestsOptions struct {
	State    string
	Author   string
	Reviewer string
	Label    string
	Search   string
	First    int
	After    string
}

// MergeOptions configures MergeMergeRequest.
type MergeOptions struct {
	Squash               bool
	RemoveSourceBranch   bool
	WhenPipelineSucceeds bool
}

// Client is the GitLab API surface used by the poller and views.
type Client interface {
	ListPipelines(ctx context.Context, project string, opt ListPipelinesOptions) (model.Page[model.Pipeline], error)
	// ListGroups lists top-level groups (parent "") or subgroups of parent.
	ListGroups(ctx context.Context, parent string, page string) (model.Page[model.Group], error)
	ListGroupProjects(ctx context.Context, group string, page string) (model.Page[model.Project], error)
	// ListUserProjects lists the projects of the user's personal namespace.
	ListUserProjects(ctx context.Context, userID int, page string) (model.Page[model.Project], error)
	SearchProjects(ctx context.Context, query string) ([]model.Project, error)
	GetPipelineGraph(ctx context.Context, project string, iid int) (model.PipelineGraph, error)
	GetJob(ctx context.Context, project string, jobID int) (model.JobState, error)
	// JobTrace returns the trace bytes from offset and the next offset.
	JobTrace(ctx context.Context, project string, jobID int, offset int64) (data []byte, next int64, err error)
	RetryPipeline(ctx context.Context, project string, pipelineID int) (model.Pipeline, error)
	CancelPipeline(ctx context.Context, project string, pipelineID int) (model.Pipeline, error)
	CreatePipeline(ctx context.Context, project string, req model.CreatePipelineRequest) (model.Pipeline, error)
	RetryJob(ctx context.Context, project string, jobID int) (model.JobState, error)
	CancelJob(ctx context.Context, project string, jobID int) (model.JobState, error)
	PlayJob(ctx context.Context, project string, jobID int, vars []model.Variable) (model.JobState, error)
	ListRefs(ctx context.Context, project, query string) ([]model.Ref, error)
	PipelineInputs(ctx context.Context, project, ref string) ([]model.PipelineInput, error)
	ListMergeRequests(ctx context.Context, project string, opt ListMergeRequestsOptions) (model.Page[model.MergeRequest], error)
	ApproveMergeRequest(ctx context.Context, project string, iid int) error
	UnapproveMergeRequest(ctx context.Context, project string, iid int) error
	MergeMergeRequest(ctx context.Context, project string, iid int, opt MergeOptions) error
	RebaseMergeRequest(ctx context.Context, project string, iid int) error
	SetMergeRequestDraft(ctx context.Context, project string, iid int, draft bool) error
	ListEnvironments(ctx context.Context, project string) ([]model.Environment, error)
	ListDeployments(ctx context.Context, project string, envName string, limit int) ([]model.Deployment, error)
	ApproveDeployment(ctx context.Context, project string, deploymentID int, approve bool, comment string) error
	StopEnvironment(ctx context.Context, project string, envID int) error
	RollbackDeployment(ctx context.Context, project string, target model.Deployment) (model.JobState, error)
	ListProjectJobs(ctx context.Context, project string, statuses []model.Status, limit int) ([]model.ProjectJob, error)
	ListSchedules(ctx context.Context, project string) ([]model.Schedule, error)
	PlaySchedule(ctx context.Context, project string, id int) error
	SetScheduleActive(ctx context.Context, project string, id int, active bool) error
	ListRunners(ctx context.Context, project string) ([]model.Runner, error)
	RunnerJobs(ctx context.Context, runnerID int, limit int) ([]model.ProjectJob, error)
	SetRunnerPaused(ctx context.Context, runnerID int, paused bool) error
	// ListJobArtifacts lists the downloadable files of a job: the archive first,
	// then reports. Metadata and the trace are left out.
	ListJobArtifacts(ctx context.Context, project string, jobID int) ([]model.Artifact, error)
	// DownloadArtifact opens one artifact file. The caller closes Body.
	DownloadArtifact(ctx context.Context, project string, jobID int, a model.Artifact, limit int64) (ArtifactStream, error)
	// ListImageRepositories lists the image repositories of a project or group,
	// most recently updated first. A project without a registry yields
	// ErrRegistryDisabled; a group scope never does (it has no such flag, and
	// projects without a registry just contribute no rows). Page.Total is the
	// server's count.
	ListImageRepositories(ctx context.Context, s model.Scope, name, after string) (model.Page[model.ImageRepository], error)
	// ListImageTags lists one page of tags in server order (newest first, or by name).
	ListImageTags(ctx context.Context, repositoryID string, opt ListTagsOptions) (model.Page[model.ImageTag], error)
	// ListPackages lists one page of the packages of a project or group, newest
	// first. Page.Total is the server's count.
	ListPackages(ctx context.Context, s model.Scope, opt ListPackagesOptions) (model.Page[model.Package], error)
	// GetPackage returns a package with its other versions (newest first, the
	// package included) and its files. A missing package is ErrNotFound.
	GetPackage(ctx context.Context, id string) (model.PackageDetails, error)
	// DownloadPackageFile opens one package file. The caller closes Body.
	DownloadPackageFile(ctx context.Context, p model.Package, f model.PackageFile, limit int64) (ArtifactStream, error)
	CurrentUser(ctx context.Context) (model.User, error)
	// ServerInfo returns the server's version and edition and the user name of the token.
	ServerInfo(ctx context.Context) (model.ServerInfo, error)
	TokenScopes(ctx context.Context) ([]string, error)
	RateLimit() ratelimit.Stats
}

// Option configures New.
type Option func(*client)

// WithHTTPClient supplies the base HTTP client (for tests). Its transport is
// still wrapped by the rate-limit transport.
func WithHTTPClient(h *http.Client) Option {
	return func(c *client) { c.base = h }
}

// WithHistory records this client's requests and throttle events in h. Pass the
// same History to every client of the process so it survives context switches.
func WithHistory(h *ratelimit.History) Option {
	return func(c *client) { c.history = h }
}

// TokenRefresher re-resolves the active token after a 401 response.
// Returning an error or the same token skips the retry.
type TokenRefresher func() (string, error)

// WithTokenRefresher supplies a callback invoked on 401 responses to re-resolve
// the token (for example, when glab rotates its OAuth token mid-session).
func WithTokenRefresher(fn TokenRefresher) Option {
	return func(c *client) { c.refreshToken = fn }
}

// maxRetryBody bounds request body buffering for 401 retries when GetBody is absent.
const maxRetryBody = 16 << 20

type authTransport struct {
	base    http.RoundTripper
	origin  string // originKey of the GitLab URL
	refresh TokenRefresher

	mu    sync.RWMutex
	token string

	refreshMu sync.Mutex
}

func (t *authTransport) currentToken() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.token
}

func (t *authTransport) setToken(tok string) {
	t.mu.Lock()
	t.token = tok
	t.mu.Unlock()
}

func (t *authTransport) tryRefresh(used string) (string, bool) {
	if t.refresh == nil {
		return "", false
	}
	t.refreshMu.Lock()
	defer t.refreshMu.Unlock()
	if cur := t.currentToken(); cur != "" && cur != used {
		return cur, true
	}
	next, err := t.refresh()
	if err != nil || next == "" || next == used {
		return "", false
	}
	t.setToken(next)
	return next, true
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Never attach credentials or refresh on cross-origin redirects or scheme downgrades.
	if req.URL == nil || t.origin == "" || originKey(req.URL) != t.origin {
		return t.roundTripForeign(req)
	}
	ctx := req.Context()
	r := req.Clone(ctx)
	usedTok := t.currentToken()
	r.Header.Set("Authorization", "Bearer "+usedTok)

	getBody, err := t.replayableBody(r)
	if err != nil {
		return nil, err
	}

	resp, err := t.base.RoundTrip(r)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	if hasBody(r) && getBody == nil {
		return resp, nil
	}
	nextTok, ok := t.tryRefresh(usedTok)
	if !ok {
		return resp, nil
	}

	var retryBody io.ReadCloser
	if hasBody(r) {
		var berr error
		retryBody, berr = getBody()
		if berr != nil {
			//nolint:nilerr // body cannot be replayed: hand back the original 401 instead of failing the request
			return resp, nil
		}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	r2 := req.Clone(ctx)
	r2.Header.Set("Authorization", "Bearer "+nextTok)
	if retryBody != nil {
		r2.Body = retryBody
		r2.GetBody = getBody
	}
	return t.base.RoundTrip(r2)
}

// credentialHeaders are the headers that carry a credential of GitLab or of a
// proxy, in canonical form.
var credentialHeaders = []string{"Authorization", "Private-Token", "Job-Token", "Deploy-Token", "Cookie", "Proxy-Authorization"}

// roundTripForeign sends a request to another origin without credentials. The
// caller's request is not changed.
func (t *authTransport) roundTripForeign(req *http.Request) (*http.Response, error) {
	var found []string
	for k := range req.Header {
		if slices.Contains(credentialHeaders, textproto.CanonicalMIMEHeaderKey(k)) {
			found = append(found, k)
		}
	}
	if len(found) == 0 {
		return t.base.RoundTrip(req)
	}
	r := req.Clone(req.Context())
	for _, k := range found {
		delete(r.Header, k)
	}
	return t.base.RoundTrip(r)
}

func hasBody(r *http.Request) bool { return r.Body != nil && r.Body != http.NoBody }

// replayableBody returns a function that re-creates r's body for the 401
// retry, or nil when the body cannot be replayed. When refresh is enabled and
// the request has a body without GetBody, it buffers up to maxRetryBody bytes
// and rewrites r.Body (and r.GetBody when it fits).
func (t *authTransport) replayableBody(r *http.Request) (func() (io.ReadCloser, error), error) {
	if t.refresh == nil || !hasBody(r) || r.GetBody != nil {
		return r.GetBody, nil
	}
	orig := r.Body
	raw, err := io.ReadAll(io.LimitReader(orig, maxRetryBody+1))
	if err != nil {
		_ = orig.Close()
		return nil, err
	}
	if len(raw) > maxRetryBody {
		r.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(raw), orig),
			Closer: orig,
		}
		return nil, nil
	}
	_ = orig.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	return r.GetBody, nil
}

type dynamicTokenSource func() string

func (f dynamicTokenSource) Token() (*oauth2.Token, error) {
	return &oauth2.Token{AccessToken: f()}, nil
}

type client struct {
	history       *ratelimit.History
	refreshToken  TokenRefresher
	baseURL       string
	base          *http.Client
	http          *http.Client
	transport     *ratelimit.Transport
	auth          *authTransport
	rest          *gl.Client
	schemaMu      sync.Mutex
	schema        map[string]typeFieldsEntry
	schemaFlight  map[string]*schemaCall
	missing       map[[2]string]bool // {type, field}: see learnMissing
	protEnvMu     sync.Mutex
	protEnv       map[string]protectedEnvEntry
	protEnvFlight map[string]*protectedEnvCall
	now           func() time.Time // test clock; nil means time.Now
	// tagSortRejected is set once the server refused PUBLISHED_AT_DESC for tags.
	tagSortRejected atomic.Bool
	// envFallback has, by project, the time of a refusal: see queryEnvironments.
	envFallbackMu sync.Mutex
	envFallback   map[string]time.Time
}

func (c *client) currentToken() string { return c.auth.currentToken() }

// New builds a Client for the GitLab instance at baseURL.
func New(baseURL, token string, opts ...Option) (Client, error) {
	u, err := url.Parse(baseURL)
	key := ""
	if err == nil {
		key = ratelimit.HostKey(u.Scheme, u.Host) // "host:", "host:443" are the origin of "host"
		u.Host = key
	}
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || key == "" {
		return nil, fmt.Errorf("gitlab: invalid base URL %q: want http(s)://host with an ASCII host (use the punycode form)", baseURL)
	}
	c := &client{baseURL: strings.TrimRight(u.String(), "/")}
	for _, o := range opts {
		o(c)
	}
	hc := http.Client{}
	var inner http.RoundTripper
	if c.base != nil {
		hc = *c.base
		inner = hc.Transport
	}
	inner = withHeaderTimeout(inner)
	if t, ok := inner.(*http.Transport); ok {
		fb := newTLSFallback(t)
		fb.sticky.reserved = hostKey(u)
		inner = fb
	}
	c.transport = &ratelimit.Transport{Base: inner, History: c.history, Host: u.Host}
	c.auth = &authTransport{
		base:    c.transport,
		origin:  originKey(u),
		token:   token,
		refresh: c.refreshToken,
	}
	hc.Transport = errBodyTransport{base: c.auth, host: u.Host, origin: originKey(u)}
	hc.CheckRedirect = sameOriginRedirect
	c.http = &hc

	rest, err := gl.NewAuthSourceClient(
		gl.OAuthTokenSource{TokenSource: dynamicTokenSource(c.currentToken)}, // Bearer auth: accepted for PATs and OAuth tokens
		gl.WithBaseURL(c.baseURL),
		gl.WithHTTPClient(c.http),
		gl.WithoutRetries(),
		gl.WithCustomLimiter(rate.NewLimiter(rate.Inf, 0)),
		gl.WithUserAgent(app.Name+"/"+app.Version),
	)
	if err != nil {
		return nil, errors.New("gitlab: cannot create REST client")
	}
	c.rest = rest
	return boundClient{c}, nil
}

// headerTimeout bounds the wait for response headers on every request.
const headerTimeout = 20 * time.Second

// withHeaderTimeout returns base (DefaultTransport when nil) with
// ResponseHeaderTimeout set, cloning *http.Transport so shared ones stay intact.
func withHeaderTimeout(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	if t, ok := base.(*http.Transport); ok && t.ResponseHeaderTimeout == 0 {
		t = t.Clone()
		t.ResponseHeaderTimeout = headerTimeout
		return t
	}
	return base
}

// errInvalidResponse is a 2xx answer whose JSON has not the shape asked for
// (null, a list of nulls, ...).
var errInvalidResponse = errors.New("invalid response")

// invalidResponse is errInvalidResponse for the operation op.
func invalidResponse(op string) error { return fmt.Errorf("%s: %w", op, errInvalidResponse) }

// ErrNotFound reports that a requested GitLab resource does not exist or is
// not accessible.
var ErrNotFound = errors.New("not found")

type notFoundError struct {
	msg string
}

func (e notFoundError) Error() string { return e.msg }
func (e notFoundError) Unwrap() error { return ErrNotFound }

func notFound(what string, args ...any) error {
	return notFoundError{msg: fmt.Sprintf(what, args...)}
}

// newRawRequest builds an HTTP request for endpoints called through c.http
// directly (outside client-go). Authorization is added by authTransport.
func (*client) newRawRequest(ctx context.Context, method, rawURL string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", app.Name+"/"+app.Version)
	return req, nil
}

// HTTPError is returned for unexpected HTTP statuses so callers can map them
// reliably (401, 429, ...). It never contains credentials.
type HTTPError struct {
	StatusCode int
	Op         string
	Message    string // server-provided text, when decodable
}

func (e *HTTPError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s: unexpected HTTP status %d: %s", e.Op, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("%s: unexpected HTTP status %d", e.Op, e.StatusCode)
}

// StatusCode extracts the HTTP status carried by err (GraphQL or REST), or 0.
func StatusCode(err error) int {
	var he *HTTPError
	if errors.As(err, &he) {
		return he.StatusCode
	}
	var er *gl.ErrorResponse
	if errors.As(err, &er) && er.Response != nil {
		return er.Response.StatusCode
	}
	return 0
}

func (c *client) RateLimit() ratelimit.Stats { return c.transport.Snapshot() }

func (c *client) CurrentUser(ctx context.Context) (model.User, error) {
	u, _, err := c.rest.Users.CurrentUser(gl.WithContext(ctx))
	if err != nil {
		return model.User{}, err
	}
	if u == nil {
		return model.User{}, invalidResponse("current user")
	}
	return model.User{ID: int(u.ID), Username: textsafe.Ident(u.Username), Name: textsafe.Text(u.Name)}, nil
}

// TokenScopes returns the scopes of the current token: personal access tokens
// answer /personal_access_tokens/self, glab OAuth tokens /oauth/token/info
// (the former replies 400, 401 or 404 for them, which triggers the fallback).
func (c *client) TokenScopes(ctx context.Context) ([]string, error) {
	t, resp, err := c.rest.PersonalAccessTokens.GetSinglePersonalAccessToken(gl.WithContext(ctx))
	if err == nil {
		if t == nil {
			return nil, invalidResponse("token scopes")
		}
		return t.Scopes, nil
	}
	if resp == nil || (resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusBadRequest) {
		return nil, err
	}
	scopes, oerr := c.oauthScopes(ctx)
	if IsRedirectRefused(oerr) {
		// An SSO gate in front of everything but /api: the token was judged by
		// the first call, so report that answer, not the refused fallback.
		return nil, err
	}
	return scopes, oerr
}

func (c *client) oauthScopes(ctx context.Context) ([]string, error) {
	req, err := c.newRawRequest(ctx, http.MethodGet, c.baseURL+"/oauth/token/info", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPError{StatusCode: resp.StatusCode, Op: "token info"}
	}
	var info struct {
		Scope []string `json:"scope"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return nil, fmt.Errorf("token info: invalid response: %w", err)
	}
	return info.Scope, nil
}
