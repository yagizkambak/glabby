package gitlab

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	gl "gitlab.com/gitlab-org/api/client-go"

	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// Bounds on server-controlled text. A hostile server (or anything on the path)
// must not be able to hand the UI megabytes of error text.
const (
	// maxErrBody is the most of a response that is not a success body that
	// is kept. A larger body is replaced by a fixed short message.
	maxErrBody = 64 << 10
	// maxErrText bounds the text of any error leaving the client.
	maxErrText = 2 << 10
	// maxErrMessage bounds one decoded error message.
	maxErrMessage = 512
	// maxErrMessages bounds how many GraphQL error messages are kept.
	maxErrMessages = 20
	// maxRedirects bounds a redirect chain.
	maxRedirects = 10
)

const (
	oversizeErrBody   = `{"message":"error response too large"}`
	unreadableErrBody = `{"message":"error response unreadable"}`
)

// redirectError is a refused redirect. Its text is fixed: the Location is
// untrusted and may carry a presigned secret, so it is never shown or logged.
type redirectError struct{ msg string }

func (e *redirectError) Error() string    { return e.msg }
func (e *redirectError) UserText() string { return e.msg }

var (
	errCrossOrigin   = &redirectError{"the server redirects to another address; check the context host"}
	errRedirectLoop  = &redirectError{"the server redirects too often; check the context host"}
	errBadLocation   = &redirectError{"the server sent an invalid redirect; check the context host"}
	errRedirectWrite = &redirectError{"the server redirects a request that must not be redirected; check the context host"}
)

// IsRedirectRefused reports whether err is a redirect the client refused.
func IsRedirectRefused(err error) bool {
	var re *redirectError
	return errors.As(err, &re)
}

// boundedError carries the cut text of a large error and keeps the original
// reachable for errors.Is and errors.As.
type boundedError struct {
	text  string
	cause error
}

func (e *boundedError) Error() string { return e.text }
func (e *boundedError) Unwrap() error { return e.cause }

// bound caps the text of err once, where it leaves the client: a decode error
// that re-quotes a 12 MiB value, an oversized REST message, a refused
// redirect (fixed text, no URL). Small errors are returned unchanged.
func bound(err error) error {
	var be *boundedError
	if err == nil || errors.As(err, &be) {
		return err
	}
	var re *redirectError
	if errors.As(err, &re) {
		return &boundedError{text: re.msg, cause: err}
	}
	if badLocation(err) {
		return &boundedError{text: errBadLocation.msg, cause: errBadLocation}
	}
	if safe := scrub(err); safe != nil {
		return safe
	}
	if text := err.Error(); len(text) > maxErrText {
		return &boundedError{text: boundText(text, maxErrText), cause: err}
	}
	return err
}

// scrub replaces an error whose text carries untrusted bytes: a *url.Error
// (its URL is the redirect target, its cause may quote the server's bytes) and
// the status error of a redirected request (it prints the target's path). The
// replacement has a fixed text; the original stays reachable through Unwrap, so
// errors.Is, errors.As and StatusCode still work. It returns nil when err needs
// no replacement: a requestError or writeError already has a fixed text.
func scrub(err error) error {
	switch first := firstUnsafe(err).(type) { //nolint:errorlint // the node itself, found by walking the chain
	case *gl.ErrorResponse:
		return newRedirectedStatusError(first, err)
	case *url.Error:
		var hop *hopError
		host := ""
		if errors.As(err, &hop) {
			host = hop.host
		}
		return requestError{op: host, err: err}
	}
	return nil
}

// firstUnsafe returns the first error, walking from the top, that is either
// one whose own text is unsafe (a *url.Error, the *gl.ErrorResponse of a
// redirected request) or one that already has a fixed text (a requestError, a
// writeError): what sits above decides. A url.Error that wraps a fixed text still shows its URL.
func firstUnsafe(err error) error {
	if err == nil {
		return nil
	}
	switch e := err.(type) { //nolint:errorlint // type switch on the node itself
	case *url.Error:
		return err
	case *gl.ErrorResponse:
		if e.Response != nil && e.Response.Request != nil && e.Response.Request.Response != nil {
			return err
		}
	case requestError, *writeError:
		return nil
	}
	switch u := err.(type) { //nolint:errorlint // walking the chain by hand on purpose
	case interface{ Unwrap() error }:
		return firstUnsafe(u.Unwrap())
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if hit := firstUnsafe(e); hit != nil {
				return hit
			}
		}
	}
	return nil
}

// redirectedStatusError is a status error of a request that was redirected: the
// text of client-go's ErrorResponse names the target, this one does not. It
// reads like every other status error (HTTPError).
type redirectedStatusError struct {
	status *HTTPError
	cause  error
}

func newRedirectedStatusError(er *gl.ErrorResponse, cause error) error {
	return &redirectedStatusError{
		status: &HTTPError{StatusCode: er.Response.StatusCode, Op: "request", Message: statusMessage(er.Message)},
		cause:  cause,
	}
}

// statusMessage is a server's error message made safe to show.
func statusMessage(msg string) string { return textsafe.Text(boundText(msg, maxErrMessage)) }

func (e *redirectedStatusError) Error() string   { return e.status.Error() }
func (e *redirectedStatusError) Unwrap() []error { return []error{e.status, e.cause} }

func wrap1(err error) error { return bound(err) }

func wrap2[T any](v T, err error) (T, error) { return v, bound(err) }

func wrap3[T, U any](v T, u U, err error) (T, U, error) { return v, u, bound(err) }

// boundText cuts s to at most n bytes (on a rune boundary), marking the cut.
func boundText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.RuneStart(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	if r, size := utf8.DecodeLastRuneInString(s); r == utf8.RuneError && size <= 1 {
		s = s[:max(len(s)-1, 0)]
	}
	return s + "…"
}

// boundMessages keeps the first maxErrMessages messages, each cut.
func boundMessages(msgs []string) []string {
	out := make([]string, 0, min(len(msgs), maxErrMessages+1))
	for i, m := range msgs {
		if i == maxErrMessages {
			out = append(out, "…")
			break
		}
		out = append(out, boundText(m, maxErrMessage))
	}
	return out
}

// errBodyTransport keeps at most maxErrBody bytes of every response that is
// not a success body (200, 201, 202, 204, and 206 for a Range request), so
// client-go's ErrorResponse, which copies the whole body into its message,
// stays small whatever the status. A larger body becomes oversizeErrBody, an
// unreadable one unreadableErrBody.
type errBodyTransport struct {
	base   http.RoundTripper
	host   string // the configured host, for texts
	origin string // its originKey
}

// hop tags a transport error with the configured host when req was on the
// configured origin (see hopError).
func (t errBodyTransport) hop(req *http.Request, err error) error {
	return &hopError{host: t.hopHost(req), err: err}
}

// hopHost is the configured host when req is on the configured origin, else "".
func (t errBodyTransport) hopHost(req *http.Request) string {
	if t.origin != "" && req.URL != nil && originKey(req.URL) == t.origin {
		return t.host
	}
	return ""
}

func (t errBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return resp, t.hop(req, err)
	}
	if resp.Body == nil {
		return resp, nil
	}
	if resp.StatusCode == http.StatusNotModified {
		// client-go counts 304 as a success; no conditional request is ever
		// sent, so this is a server that answers something else than asked.
		_ = resp.Body.Close()
		return nil, t.hop(req, &HTTPError{StatusCode: resp.StatusCode, Op: "request"})
	}
	if successBody(req, resp.StatusCode) {
		resp.Body = &guardedBody{ReadCloser: limitedBody(req.Context(), resp.Body), op: t.hopHost(req), ctxErr: req.Context().Err}
		return resp, nil
	}
	data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxErrBody+1))
	_ = resp.Body.Close()
	if cerr := req.Context().Err(); cerr != nil {
		return nil, t.hop(req, cerr)
	}
	switch {
	case rerr != nil:
		data = []byte(unreadableErrBody)
	case len(data) > maxErrBody:
		data = []byte(oversizeErrBody)
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	resp.Header.Del("Content-Encoding")
	return resp, nil
}

func successBody(req *http.Request, status int) bool {
	switch status {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusNoContent:
		return true
	case http.StatusPartialContent:
		return req.Header.Get("Range") != ""
	}
	return false
}

// originKey is the origin comparison key (ASCII only); "" never matches.
func originKey(u *url.URL) string { return ratelimit.OriginKey(u) }

// sameOriginRedirect follows a redirect only for a read and only within the
// origin of the hop before it: an API response never legitimately points the
// client at another host, nor from https to http, and a write redirected to a
// GET (301, 302, 303) would look as if it had succeeded.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errRedirectLoop
	}
	if m := via[0].Method; m != http.MethodGet && m != http.MethodHead {
		return errRedirectWrite
	}
	if !ratelimit.SameOrigin(via[len(via)-1].URL, req.URL) {
		return errCrossOrigin
	}
	return nil
}

// badLocation reports a redirect whose Location net/http could not parse; its
// text quotes the whole header. Download errors are fixed texts already.
func badLocation(err error) bool {
	var ue *url.Error
	var rq requestError
	return !errors.As(err, &rq) && errors.As(err, &ue) && strings.HasPrefix(ue.Err.Error(), "failed to parse Location header")
}
