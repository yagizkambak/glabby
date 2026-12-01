package gitlab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

// resetServer answers with a body it never finishes and then resets the
// connection, so the client's read fails with "read tcp ...: connection reset".
func resetServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100000\r\n\r\npartial")
		_ = buf.Flush()
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetLinger(0)
		}
		_ = conn.Close()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func redirectingTo(t *testing.T, target string) Client {
	t.Helper()
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusFound)
	}))
	t.Cleanup(home.Close)
	return newTestClient(t, home)
}

func TestBodyReadFailureAfterRedirectHidesTheAddress(t *testing.T) {
	storage := resetServer(t)
	c := redirectingTo(t, storage.URL+"/obj?sig=SECRETSIG")
	_, _, traceErr := c.JobTrace(context.Background(), "g/p", 1, 0)
	st, err := c.DownloadArtifact(context.Background(), "g/p", 1, model.Artifact{Type: "archive", Size: 100000}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Body.Close() }()
	_, readErr := io.ReadAll(st.Body)
	for name, e := range map[string]error{"trace": traceErr, "artifact": readErr} {
		if e == nil || strings.Contains(e.Error(), "127.0.0.1") || strings.Contains(e.Error(), "SECRETSIG") || !strings.Contains(e.Error(), "connection reset") {
			t.Errorf("%s: err = %v", name, e)
		}
		var ne net.Error
		if !errors.As(e, &ne) {
			t.Errorf("%s: cause lost: %v", name, e)
		}
	}
}

func TestReadFailureKeepsSentinels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	for name, tc := range map[string]struct{ in, want error }{
		"too large":   {fmt.Errorf("x: %w", ratelimit.ErrBodyTooLarge), ratelimit.ErrBodyTooLarge},
		"unexpected":  {fmt.Errorf("HDRMARK: %w", io.ErrUnexpectedEOF), io.ErrUnexpectedEOF},
		"wrapped eof": {fmt.Errorf("HDRMARK: %w", io.EOF), io.ErrUnexpectedEOF},
		"joined eof":  {errors.Join(errors.New("HDRMARK"), io.EOF), io.ErrUnexpectedEOF},
		"plain eof":   {io.EOF, io.EOF},
	} {
		// with no operation the sentinel itself comes back: the foreign text is dropped
		if got := readFailure(ctx.Err, "", tc.in); got != tc.want { //nolint:errorlint // identity is the point
			t.Errorf("%s: %v", name, got)
		}
	}
	cancel()
	if got := readFailure(ctx.Err, "op", &net.OpError{Op: "read", Err: errors.New("x")}); !errors.Is(got, context.Canceled) {
		t.Errorf("cancelled: %v", got)
	}
	gb := &guardedBody{ReadCloser: io.NopCloser(strings.NewReader("ab")), ctxErr: context.Background().Err, op: "op"}
	if b, err := io.ReadAll(gb); err != nil || string(b) != "ab" {
		t.Errorf("EOF must pass: %q %v", b, err)
	}
}

// With an operation a cut body is a fixed text naming it, and the cause is the
// sentinel itself.
func TestReadFailureCutBodiesNameTheOperation(t *testing.T) {
	for name, tc := range map[string]struct {
		in       error
		sentinel error
		text     string
	}{
		"unexpected":  {fmt.Errorf("HDRMARK: %w", io.ErrUnexpectedEOF), io.ErrUnexpectedEOF, "job trace: read failed: connection closed"},
		"wrapped eof": {fmt.Errorf("HDRMARK: %w", io.EOF), io.ErrUnexpectedEOF, "job trace: read failed: connection closed"},
		"joined eof":  {errors.Join(errors.New("HDRMARK"), io.EOF), io.ErrUnexpectedEOF, "job trace: read failed: connection closed"},
		"too large":   {fmt.Errorf("HDRMARK: %w", ratelimit.ErrBodyTooLarge), ratelimit.ErrBodyTooLarge, "job trace: read failed: response too large"},
	} {
		got := readFailure(context.Background().Err, "job trace", tc.in)
		if got.Error() != tc.text || !errors.Is(got, tc.sentinel) || errors.Unwrap(got) != tc.sentinel { //nolint:errorlint // the cause is the sentinel itself
			t.Errorf("%s: %q, cause %v", name, got, errors.Unwrap(got))
		}
	}
	// a cut body that already names an operation is renamed by the caller
	first := readFailure(context.Background().Err, "host", io.ErrUnexpectedEOF)
	if got := readFailure(context.Background().Err, "download artifact", first); got.Error() != "download artifact: read failed: connection closed" {
		t.Errorf("renamed: %v", got)
	}
}

// The caller's op wins over the one of an earlier requestError.
func TestReadFailureCallersOpWins(t *testing.T) {
	inner := requestError{op: "GET", err: errors.New("x"), read: true}
	got := readFailure(context.Background().Err, "job trace", inner)
	var rq requestError
	if !errors.As(got, &rq) || rq.op != "job trace" || !rq.read || got.Error() != "job trace: read failed: invalid response" {
		t.Errorf("got %v", got)
	}
	if got := readFailure(context.Background().Err, "", inner); got.Error() != "GET: read failed: invalid response" {
		t.Errorf("no caller op keeps the earlier one: %v", got)
	}
}

func TestInvalidAndLoopingRedirectsShowFixedTexts(t *testing.T) {
	bad := serveRaw(t, 302, map[string]string{"Location": "http://%zz/secret/path?sig=SECRETSIG"}, func(http.ResponseWriter) {})
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/again/secret?sig=SECRETSIG", http.StatusFound)
	}))
	t.Cleanup(loop.Close)
	for name, srv := range map[string]*httptest.Server{"bad location": bad, "loop": loop} {
		_, err := newTestClient(t, srv).CurrentUser(context.Background())
		if err == nil || !IsRedirectRefused(err) || strings.Contains(err.Error(), "SECRETSIG") || strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// bodyErrTransport answers 200 with a body whose read fails with err.
type bodyErrTransport struct{ err error }

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
func (failingBody) Close() error               { return nil }

func (b bodyErrTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, ContentLength: -1, Body: failingBody(b), Request: req,
	}, nil
}

// readAllThree reads a trace, an artifact and a package file; each yields the
// error of its read.
func readAllThree(t *testing.T, c Client) map[string]error {
	t.Helper()
	ctx := context.Background()
	out := map[string]error{}
	_, _, out["trace"] = c.JobTrace(ctx, "g/p", 1, 0)
	for name, open := range map[string]func() (ArtifactStream, error){
		"artifact": func() (ArtifactStream, error) {
			return c.DownloadArtifact(ctx, "g/p", 1, model.Artifact{Type: "archive", Size: 5}, 1<<20)
		},
		"package": func() (ArtifactStream, error) {
			return c.DownloadPackageFile(ctx, model.Package{ID: "gid://gitlab/Packages::Package/7", ProjectID: 3},
				model.PackageFile{ID: 9, Size: 5}, 1<<20)
		},
	} {
		st, err := open()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, out[name] = io.ReadAll(st.Body)
		_ = st.Body.Close()
	}
	return out
}

func TestBadChunkTrailerShowsNoServerBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nTrailer: X\r\n\r\n5\r\nhello\r\n0\r\nHDRMARK\x1b]52;c;QQ\a bad\r\n\r\n")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	t.Cleanup(srv.Close)
	for name, err := range readAllThree(t, newTestClient(t, srv)) {
		if err == nil || strings.Contains(err.Error(), "HDRMARK") || strings.ContainsRune(err.Error(), 0x1b) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestHugeReadErrorTextIsDropped(t *testing.T) {
	huge := errors.New("HDRMARK" + strings.Repeat("x", 10*mib))
	for _, in := range []error{huge, fmt.Errorf("%w", huge)} {
		c, err := New("http://127.0.0.1:1", "tok", WithHTTPClient(&http.Client{Transport: bodyErrTransport{in}}))
		if err != nil {
			t.Fatal(err)
		}
		for name, e := range readAllThree(t, c) {
			if e == nil || len(e.Error()) > 200 || strings.Contains(e.Error(), "HDRMARK") {
				t.Errorf("%s: err = %.100v (%d bytes)", name, e, len(fmt.Sprint(e)))
			}
		}
	}
}

func TestReadSentinelsPassWithoutForeignText(t *testing.T) {
	for _, want := range []error{io.ErrUnexpectedEOF, ratelimit.ErrBodyTooLarge} {
		wrapped := fmt.Errorf("HDRMARK%s: %w", strings.Repeat("x", mib), want)
		c, err := New("http://127.0.0.1:1", "tok", WithHTTPClient(&http.Client{Transport: bodyErrTransport{wrapped}}))
		if err != nil {
			t.Fatal(err)
		}
		for name, e := range readAllThree(t, c) {
			if e == nil || strings.Contains(e.Error(), "HDRMARK") || !errors.Is(e, want) {
				t.Errorf("%s: err = %.100v", name, e)
			}
		}
	}
}
