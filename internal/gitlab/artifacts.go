package gitlab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// ArtifactStream is one open artifact download. The caller closes Body.
type ArtifactStream struct {
	Body io.ReadCloser
	// Size is the announced length. When the server announces none it is the
	// listed size, so the receiver can still enforce the byte count; package
	// files with no listed size report -1 (unknown), as 0 means an empty file.
	Size int64
}

const jobArtifactsQuery = `query($p: ID!, $id: JobID!) {
  project(fullPath: $p) {
    job(id: $id) {
      artifacts { nodes { name fileType size expireAt } }
    }
  }
}`

type jobArtifactsData struct {
	Project *struct {
		Job *struct {
			Artifacts struct {
				Nodes []struct {
					Name     string  `json:"name"`
					FileType string  `json:"fileType"`
					Size     string  `json:"size"`
					ExpireAt *string `json:"expireAt"`
				} `json:"nodes"`
			} `json:"artifacts"`
		} `json:"job"`
	} `json:"project"`
}

func (c *client) ListJobArtifacts(ctx context.Context, project string, jobID int) ([]model.Artifact, error) {
	vars := map[string]any{"p": project, "id": fmt.Sprintf("gid://gitlab/Ci::Build/%d", jobID)}
	var data jobArtifactsData
	if err := c.graphql(ctx, jobArtifactsQuery, vars, &data); err != nil {
		return nil, err
	}
	if data.Project == nil || data.Project.Job == nil {
		return nil, notFound("job %d of project %q not found or not accessible", jobID, project)
	}
	var out []model.Artifact
	for _, n := range data.Project.Job.Artifacts.Nodes {
		typ := enumText(n.FileType)
		if typ == "metadata" || typ == "trace" {
			continue
		}
		if typ == "" {
			continue
		}
		size, err := strconv.ParseInt(n.Size, 10, 64)
		if err != nil {
			size = 0
		}
		out = append(out, model.Artifact{
			Name:     textsafe.Text(n.Name),
			Type:     typ,
			Size:     max(size, 0),
			ExpireAt: parseTimePtr(n.ExpireAt),
		})
	}
	slices.SortStableFunc(out, func(a, b model.Artifact) int {
		return archiveRank(a) - archiveRank(b)
	})
	return out[:min(len(out), maxArtifacts)], nil
}

// maxArtifacts bounds the list: a job may carry any number of report files.
const maxArtifacts = 100

func archiveRank(a model.Artifact) int {
	if a.Type == "archive" {
		return 0
	}
	return 1
}

// maxArtifactRedirects is the redirect limit of a file download.
const maxArtifactRedirects = 10

var (
	errTooManyRedirects  = errors.New("too many redirects")
	errRedirectDowngrade = errors.New("refusing redirect from https to http")
)

// artifactRedirect refuses an https to http hop and long redirect chains, and
// drops the Referer so the GitLab URL is not handed to the storage host.
func artifactRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxArtifactRedirects {
		return errTooManyRedirects
	}
	if prev := via[len(via)-1]; prev.URL.Scheme == "https" && req.URL.Scheme != "https" {
		return errRedirectDowngrade
	}
	req.Header.Del("Referer")
	return nil
}

// downloadClient is a copy of the shared client that follows the redirect
// policy of downloads (artifactRedirect): storage may live on another host,
// and the token is not sent there.
func (c *client) downloadClient() *http.Client {
	hc := *c.http
	hc.CheckRedirect = artifactRedirect
	return &hc
}

func (c *client) DownloadArtifact(ctx context.Context, project string, jobID int, a model.Artifact, limit int64) (ArtifactStream, error) {
	u := fmt.Sprintf("%s/api/v4/projects/%s/jobs/%d/artifacts", c.baseURL, url.PathEscape(project), jobID)
	if a.Type != "archive" {
		u += "?" + url.Values{"file_type": {a.Type}}.Encode()
	}
	return c.streamFile(ctx, "download artifact", u, a.Size, a.Size, limit)
}

// streamFile opens one file download for artifacts and package files: the
// stored bytes (no content encoding), the redirect rules above, and the size
// rules: the announced length must not exceed limit and, when known, must
// equal listed; unknown is the size reported when none is announced. op names the operation in errors, which never carry a URL.
func (c *client) streamFile(ctx context.Context, op, u string, listed, unknown, limit int64) (ArtifactStream, error) {
	if limit <= 0 {
		return ArtifactStream{}, errors.New(op + ": size limit must be positive")
	}
	req, err := c.newRawRequest(withBodyMode(ratelimit.WithMaxBody(ctx, limit), modeRaw), http.MethodGet, u, nil)
	if err != nil {
		return ArtifactStream{}, fmt.Errorf("%s: cannot build request: %w", op, err)
	}
	req.Header.Set("Accept-Encoding", "identity") // keep the stored bytes and size
	resp, err := c.downloadClient().Do(req)
	if err != nil {
		return ArtifactStream{}, c.requestFailure(ctx, op, err)
	}
	if err := c.checkFileResponse(resp, op, listed, limit); err != nil {
		_ = resp.Body.Close()
		return ArtifactStream{}, err
	}
	size := resp.ContentLength
	if size < 0 {
		size = unknown
	}
	return ArtifactStream{Body: &guardedBody{ReadCloser: resp.Body, op: op, ctxErr: ctx.Err}, Size: size}, nil
}

// requestFailure maps the error of a download request: the context's, a fixed
// redirect refusal, or a request error without the (presigned) URL.
func (c *client) requestFailure(ctx context.Context, op string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, fixed := range []error{errTooManyRedirects, errRedirectDowngrade} {
		if errors.Is(err, fixed) {
			return fmt.Errorf("%s: %w", op, fixed)
		}
	}
	return requestError{op: op, err: err}
}

// statusError is the error for an unexpected status. A 401 or 429 of the
// storage host says nothing about the GitLab token or budget, so it must not
// look like an HTTPError.
func (c *client) statusError(resp *http.Response, op string) error {
	if resp.Request != nil && resp.Request.URL != nil && !c.sameOrigin(resp.Request.URL) {
		return fmt.Errorf("%s: storage answered %d", op, resp.StatusCode)
	}
	return &HTTPError{StatusCode: resp.StatusCode, Op: op}
}

// checkFileResponse rejects a response that is not the listed file.
func (c *client) checkFileResponse(resp *http.Response, op string, listed, limit int64) error {
	if resp.StatusCode != http.StatusOK {
		return c.statusError(resp, op)
	}
	n := resp.ContentLength
	if n > limit {
		return fmt.Errorf("%s: file is larger than the limit (%d bytes)", op, limit)
	}
	if n >= 0 && n != listed {
		return fmt.Errorf("%s: server sent %d bytes, listed %d", op, n, listed)
	}
	return nil
}

// sameOrigin reports whether u is on the GitLab origin of this client.
func (c *client) sameOrigin(u *url.URL) bool {
	k := originKey(u)
	return k != "" && k == c.auth.origin
}
