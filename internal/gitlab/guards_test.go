package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	gl "gitlab.com/gitlab-org/api/client-go"
	"golang.org/x/time/rate"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

// dataThenErr yields data, then err (never io.EOF itself).
type dataThenErr struct {
	data []byte
	err  error
}

func (b *dataThenErr) Read(p []byte) (int, error) {
	if len(b.data) == 0 {
		return 0, b.err
	}
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, nil
}
func (*dataThenErr) Close() error { return nil }

func bodyStub(status int, body func() io.ReadCloser) http.RoundTripper {
	return roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, ContentLength: -1, Body: body(), Request: r}, nil
	})
}

// readers are the reads of a body that a cut must fail: one per method.
func readers() map[string]func(Client) error {
	ctx := context.Background()
	drain := func(st ArtifactStream, err error) error {
		if err != nil {
			return err
		}
		defer func() { _ = st.Body.Close() }()
		_, err = io.ReadAll(st.Body)
		return err
	}
	return map[string]func(Client) error{
		"trace": func(c Client) error { _, _, err := c.JobTrace(ctx, "g/p", 1, 0); return err },
		"graphql": func(c Client) error {
			_, err := c.ListPipelines(ctx, "g/p", ListPipelinesOptions{})
			return err
		},
		"artifact": func(c Client) error {
			return drain(c.DownloadArtifact(ctx, "g/p", 1, model.Artifact{Type: "archive", Size: 5}, 1<<20))
		},
		"package": func(c Client) error {
			// no listed size: the length is unknown and the body is what counts
			return drain(c.DownloadPackageFile(ctx, model.Package{ID: "gid://gitlab/Packages::Package/7", ProjectID: 3}, model.PackageFile{ID: 9}, 1<<20))
		},
	}
}

// eofVariants are errors that only wrap io.EOF.
func eofVariants() map[string]error {
	return map[string]error{
		"%w":           fmt.Errorf("cut: %w", io.EOF),
		"net.OpError":  &net.OpError{Op: "read", Err: io.EOF},
		"url.Error":    &url.Error{Op: "Get", URL: "x", Err: io.EOF},
		"errors.Join":  errors.Join(errors.New("x"), io.EOF),
		"requestError": requestError{op: "x", err: io.EOF, read: true},
	}
}

func assertCutBodyFails(t *testing.T, status int, werr error, read func(Client) error) {
	t.Helper()
	c := stubClient(t, bodyStub(status, func() io.ReadCloser {
		return &dataThenErr{data: []byte(`{"data":`), err: werr}
	}))
	err := read(c)
	if err == nil {
		t.Fatal("a body cut by a wrapped EOF read as complete")
	}
	if strings.Contains(err.Error(), "cut") || strings.Contains(err.Error(), "Get") {
		t.Errorf("foreign text: %v", err)
	}
}

// An error that only wraps io.EOF is a cut body: no read returns success.
func TestWrappedEOFIsNeverSuccess(t *testing.T) {
	for vname, werr := range eofVariants() {
		for mname, read := range readers() {
			t.Run(vname+"/200/"+mname, func(t *testing.T) { assertCutBodyFails(t, http.StatusOK, werr, read) })
		}
		t.Run(vname+"/206/trace", func(t *testing.T) { assertCutBodyFails(t, http.StatusPartialContent, werr, readers()["trace"]) })
	}
}

// null answers are errInvalidResponse; a draft is never written for a wrong one.
func TestNullAnswersAreInvalidResponses(t *testing.T) {
	var puts atomic.Int32
	answer := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			puts.Add(1)
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	c := newTestClient(t, srv)
	ctx := context.Background()
	answer = `null`
	if _, err := c.CurrentUser(ctx); !errors.Is(err, errInvalidResponse) {
		t.Errorf("CurrentUser: %v", err)
	}
	if _, err := c.TokenScopes(ctx); !errors.Is(err, errInvalidResponse) {
		t.Errorf("TokenScopes: %v", err)
	}
	for name, body := range map[string]string{
		"null": `null`, "empty": `{}`, "empty title": `{"iid":1,"title":""}`, "draft prefix only": `{"iid":1,"title":"Draft:"}`,
		"wip prefix only": `{"iid":1,"title":" WIP: "}`, "other iid": `{"iid":2,"title":"Add feature"}`, "no iid": `{"title":"Add feature"}`,
	} {
		answer = body
		err := c.SetMergeRequestDraft(ctx, "g/p", 1, true)
		if !errors.Is(err, errInvalidResponse) || !strings.HasPrefix(err.Error(), "get merge request: ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if puts.Load() != 0 {
		t.Errorf("%d PUT requests for answers that are not the merge request", puts.Load())
	}
	answer = `{"iid":1,"title":"Add feature"}`
	if err := c.SetMergeRequestDraft(ctx, "g/p", 1, true); err != nil || puts.Load() != 1 {
		t.Errorf("a valid answer: err = %v, puts = %d", err, puts.Load())
	}
}

// redirectedFailure serves a 500 with msg after a same-origin redirect.
func redirectedFailure(t *testing.T, msg string) Client {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/s3" {
			http.Redirect(w, r, srv.URL+"/s3?X-Amz-Signature=SIGSECRET", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		enc, _ := json.Marshal(map[string]string{"message": msg})
		_, _ = w.Write(enc)
	}))
	t.Cleanup(srv.Close)
	return newTestClient(t, srv)
}

func assertSafeStatusText(t *testing.T, label string, err error) {
	t.Helper()
	if err == nil || StatusCode(err) != 500 {
		t.Fatalf("%s: err = %v", label, err)
	}
	text := err.Error()
	for _, r := range text {
		if r == 0x9b || r == 0x202e || r == 0x1b || r == 0x07 {
			t.Errorf("%s: control %U in %.80q", label, r, text)
		}
	}
	if len(text) > maxErrMessage+100 || strings.Contains(text, "SIGSECRET") || !strings.Contains(text, "HEAD") || !strings.HasSuffix(text, "…") {
		t.Errorf("%s: %d bytes, %.80q", label, len(text), text)
	}
}

// The message of a redirected status error is made safe and bounded.
func TestRedirectedStatusMessageIsSanitised(t *testing.T) {
	msg := "HEAD" + string(rune(0x9b)) + "31m" + string(rune(0x202e)) + "RTL\x1b]52;c;QQ\a" + strings.Repeat("m", 60<<10)
	c := redirectedFailure(t, msg)
	_, readErr := c.CurrentUser(context.Background())
	assertSafeStatusText(t, "read", readErr)
	draftErr := c.SetMergeRequestDraft(context.Background(), "g/p", 1, true)
	assertSafeStatusText(t, "draft", draftErr)
	if !strings.HasPrefix(draftErr.Error(), "get merge request: HEAD") {
		t.Errorf("the write's own text is lost: %.60q", draftErr.Error())
	}
	if !strings.HasPrefix(readErr.Error(), "request: unexpected HTTP status 500: ") {
		t.Errorf("spelling: %.60q", readErr.Error())
	}
}

// A trace or download shows a fixed text for a refused redirect, and returns
// the caller's context error itself.
func TestDownloadFailuresKeepTheirFixedTexts(t *testing.T) {
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/again?X-Amz-Signature=SIGSECRET", http.StatusFound)
	}))
	t.Cleanup(loop.Close)
	down := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/x?X-Amz-Signature=SIGSECRET", http.StatusFound)
	}))
	t.Cleanup(down.Close)
	ctx := context.Background()
	art := model.Artifact{Type: "archive", Size: 1}
	for name, tc := range map[string]struct {
		c    Client
		want string
	}{
		"loop": {newTestClient(t, loop), "too many redirects"}, "downgrade": {newTestClient(t, down), "refusing redirect from https to http"},
	} {
		raw(tc.c).transport.Limiter = rate.NewLimiter(rate.Inf, 0)
		_, _, traceErr := tc.c.JobTrace(ctx, "g/p", 1, 0)
		_, artErr := tc.c.DownloadArtifact(ctx, "g/p", 1, art, 10)
		_, pkgErr := tc.c.DownloadPackageFile(ctx, model.Package{ID: "gid://gitlab/Packages::Package/7", ProjectID: 3}, model.PackageFile{ID: 9, Size: 1}, 10)
		for op, err := range map[string]error{"job trace": traceErr, "download artifact": artErr, "download package file": pkgErr} {
			if err == nil || err.Error() != op+": "+tc.want {
				t.Errorf("%s/%s: %v", name, op, err)
			}
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	c := newTestClient(t, loop)
	if _, _, err := c.JobTrace(cctx, "g/p", 1, 0); err != context.Canceled { //nolint:errorlint // returned as it is
		t.Errorf("JobTrace on a cancelled context: %v", err)
	}
	if _, err := c.DownloadArtifact(cctx, "g/p", 1, art, 10); err != context.Canceled { //nolint:errorlint // returned as it is
		t.Errorf("DownloadArtifact on a cancelled context: %v", err)
	}
}

// The configured host is named only for a hop on the configured origin.
func TestHopNamesOnlyTheConfiguredOrigin(t *testing.T) {
	boom := errors.New("boom")
	tr := errBodyTransport{base: roundTripperFunc(func(*http.Request) (*http.Response, error) { return nil, boom }), host: "gitlab.example.test", origin: "https://gitlab.example.test"}
	for target, want := range map[string]string{
		"https://gitlab.example.test/x":      "gitlab.example.test",
		"https://GITLAB.example.test:443/x":  "gitlab.example.test",
		"https://gitlab.example.test:8443/x": "",
		"http://gitlab.example.test/x":       "",
		"https://evil.test/x":                "",
		"https://gitlab.Kiosk.test/x":        "",
	} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, target, http.NoBody)
		resp, err := tr.RoundTrip(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		var hop *hopError
		if !errors.As(err, &hop) || hop.host != want || !errors.Is(err, boom) {
			t.Errorf("%s: hop %+v, err %v", target, hop, err)
		}
	}
}

// A failed read names the caller's operation, not the transport's.
func TestReadFailuresNameTheCallersOperation(t *testing.T) {
	reset := &net.OpError{Op: "read", Addr: &net.TCPAddr{IP: net.IPv4(10, 9, 8, 7), Port: 1}, Err: syscall.ECONNRESET}
	c := stubClient(t, bodyStub(http.StatusOK, func() io.ReadCloser { return &dataThenErr{data: []byte("x"), err: reset} }))
	for _, read := range readers() {
		err := read(c)
		if err == nil || strings.Contains(err.Error(), "10.9.8.7") {
			t.Fatalf("err = %v", err)
		}
	}
	ctx := context.Background()
	_, _, traceErr := c.JobTrace(ctx, "g/p", 1, 0)
	st, _ := c.DownloadArtifact(ctx, "g/p", 1, model.Artifact{Type: "archive", Size: 1}, 10)
	_, artErr := io.ReadAll(st.Body)
	st, _ = c.DownloadPackageFile(ctx, model.Package{ID: "gid://gitlab/Packages::Package/7", ProjectID: 3}, model.PackageFile{ID: 9, Size: 1}, 10)
	_, pkgErr := io.ReadAll(st.Body)
	for want, err := range map[string]error{
		"job trace: read failed: connection reset by peer":             traceErr,
		"download artifact: read failed: connection reset by peer":     artErr,
		"download package file: read failed: connection reset by peer": pkgErr,
	} {
		if err == nil || err.Error() != want {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

// A context that ends while an error body is read gives the usual fixed text.
func TestContextEndingInAnErrorBodyIsAFixedFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := stubClient(t, bodyStub(http.StatusInternalServerError, func() io.ReadCloser {
		cancel()
		return &dataThenErr{data: []byte("x"), err: errors.New("EVILTEXT")}
	}))
	_, err := c.CurrentUser(ctx)
	if want := "127.0.0.1:1: request failed: canceled"; err == nil || err.Error() != want || !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// A write whose answer is cut names the write, not the transport.
func TestWriteReadFailureNamesTheWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"reset":         {&net.OpError{Op: "read", Err: syscall.ECONNRESET}, "retry job: read failed: connection reset by peer"},
		"unexpected":    {io.ErrUnexpectedEOF, "retry job: read failed: connection closed"},
		"wrapped eof":   {fmt.Errorf("HDRMARK: %w", io.EOF), "retry job: read failed: connection closed"},
		"joined eof":    {errors.Join(errors.New("HDRMARK"), io.EOF), "retry job: read failed: connection closed"},
		"too large":     {fmt.Errorf("HDRMARK: %w", ratelimit.ErrBodyTooLarge), "retry job: read failed: response too large"},
		"already a cut": {cutError{op: "host", sentinel: io.ErrUnexpectedEOF}, "retry job: read failed: connection closed"},
	} {
		t.Run(name, func(t *testing.T) {
			c := stubClient(t, bodyStub(http.StatusOK, func() io.ReadCloser { return &dataThenErr{data: []byte(`{"id":`), err: tc.err} }))
			_, err := c.RetryJob(context.Background(), "g/p", 1)
			if err == nil || err.Error() != tc.want {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("short Content-Length", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			conn, buf, _ := w.(http.Hijacker).Hijack()
			_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{\"id\":")
			_ = buf.Flush()
			_ = conn.Close()
		}))
		t.Cleanup(srv.Close)
		_, err := newTestClient(t, srv).RetryJob(context.Background(), "g/p", 1)
		if want := "retry job: read failed: connection closed"; err == nil || err.Error() != want || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("err = %v, want %q", err, want)
		}
	})
}

// A cut GraphQL answer names the configured host, and a status 399 or 599
// write, which has no phrase, shows no URL.
func TestCutReadsNameTheHostAndOddStatusesShowNoURL(t *testing.T) {
	c := stubClient(t, bodyStub(http.StatusOK, func() io.ReadCloser {
		return &dataThenErr{data: []byte(`{"data":`), err: io.ErrUnexpectedEOF}
	}))
	_, err := c.ListPipelines(context.Background(), "g/p", ListPipelinesOptions{})
	if want := "127.0.0.1:1: read failed: connection closed"; err == nil || err.Error() != want || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("graphql: %v, want %q", err, want)
	}
	for _, status := range []int{399, 599} {
		srv := serveRaw(t, status, nil, func(http.ResponseWriter) {})
		_, err := newTestClient(t, srv).RetryJob(context.Background(), "g/p", 1)
		want := fmt.Sprintf("retry job: unexpected HTTP status %d", status)
		if err == nil || err.Error() != want || StatusCode(err) != status {
			t.Errorf("%d: err = %v, want %q", status, err, want)
		}
	}
}

// scrub looks at what sits ABOVE a fixed-text error: a url.Error that wraps one
// still prints its URL.
func TestScrubReplacesAURLErrorAboveAFixedText(t *testing.T) {
	inner := map[string]error{
		"requestError": requestError{op: "job trace", err: errors.New("x")},
		"writeError":   &writeError{text: "retry job: boom"},
		"cutError":     cutError{op: "job trace", sentinel: io.ErrUnexpectedEOF},
	}
	for name, in := range inner {
		wrapped := &url.Error{Op: "Get", URL: "https://host/SECRETPATH?X-Amz-Signature=SIGSECRET", Err: in}
		for label, err := range map[string]error{
			"direct": wrapped,
			"fmt":    fmt.Errorf("list: %w", wrapped),
			"join":   errors.Join(errors.New("other"), wrapped),
			"hop":    &url.Error{Op: "Get", URL: "https://host/SECRETPATH?X-Amz-Signature=SIGSECRET", Err: &hopError{host: "h", err: in}},
			"nested": &url.Error{Op: "Get", URL: "https://host/SECRETPATH", Err: fmt.Errorf("w: %w", &url.Error{Op: "Post", URL: "https://SECRETPATH", Err: in})},
		} {
			got := bound(err)
			if strings.Contains(got.Error(), "SECRETPATH") || strings.Contains(got.Error(), "SIGSECRET") || !errors.Is(got, in) {
				t.Errorf("%s/%s: %q", name, label, got)
			}
		}
		// below the fixed text nothing changes: its own text stays
		if got := bound(fmt.Errorf("op: %w", in)); got.Error() != "op: "+in.Error() {
			t.Errorf("%s: a fixed text was replaced: %q", name, got)
		}
	}
}

// A redirected status error is an *HTTPError and keeps the ErrorResponse.
func TestRedirectedStatusErrorKeepsItsCauses(t *testing.T) {
	c := redirectedFailure(t, "boom")
	_, err := c.CurrentUser(context.Background())
	var he *HTTPError
	var er *gl.ErrorResponse
	if !errors.As(err, &he) || he.StatusCode != http.StatusInternalServerError || !errors.As(err, &er) || er.Response == nil || er.Response.StatusCode != http.StatusInternalServerError {
		t.Errorf("err = %v (HTTPError %v, ErrorResponse %v)", err, he, er)
	}
}
