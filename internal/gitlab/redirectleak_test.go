package gitlab_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

// leakMarkers are the parts of the redirect target no error may show.
var leakMarkers = []string{"PATHMARK", "SIGSECRET", "USERMARK", "PWMARK", "X-Amz-Signature", "/s3"}

// serverBytes are bytes the hostile server puts in malformed responses.
var serverBytes = []string{"HDRMARK", "STATMARK", "CLMARK", "TEMARK"}

// rawAnswer writes a raw (malformed) HTTP answer on a hijacked connection.
func rawAnswer(w http.ResponseWriter, answer string, reset bool) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	if reset {
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetLinger(0)
		}
	} else {
		_, _ = conn.Write([]byte(answer))
	}
	_ = conn.Close()
}

// rawAnswers are the malformed answers of the hostile target, by mode.
var rawAnswers = map[string]string{
	"bad header":   "HTTP/1.1 200 OK\r\nLocation: http://HDRMARK\x1b]52;c;QQ\a\r\nHDRMARK bad\x1b line\r\n\r\n",
	"bad status":   "HTTP/1.1 2x0\x1b[2J STATMARK\r\n\r\n",
	"bad length":   "HTTP/1.1 200 OK\r\nContent-Length: CLMARK\x1b[2J\r\n\r\n{}",
	"bad encoding": "HTTP/1.1 200 OK\r\nTransfer-Encoding: TEMARK\x1b[2J\r\n\r\n{}",
	"bad proto":    "HTTP/9.\x1b[2J PROTOMARK 200 OK\r\n\r\n",
	"bad chunk":    "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nZZ\x1b]52;c;QQ\a HDRMARK\r\n",
	"bad trailer":  "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nTrailer: X\r\n\r\n2\r\n{}\r\n0\r\nHDRMARK\x1b]52;c;QQ\a bad\r\n\r\n",
}

// serveTarget is the misbehaving redirect target.
func serveTarget(w http.ResponseWriter, r *http.Request, mode string) {
	switch mode {
	case "abort":
		rawAnswer(w, "", false)
	case "reset":
		rawAnswer(w, "", true)
	case "hang":
		_, _ = io.Copy(io.Discard, r.Body) // lets the server see the client leave
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	case "500":
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"boom"}`))
	case "404":
		w.WriteHeader(http.StatusNotFound)
	default:
		rawAnswer(w, rawAnswers[mode], false)
	}
}

// redirectingServer redirects every request to a same-origin target that
// carries a marker in its userinfo, path and query; the target then misbehaves
// as mode says. A direct server misbehaves at once (a POST is never redirected,
// so only a direct one shows how its answer is read).
func redirectingServer(t *testing.T, mode string, direct bool) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if direct || strings.HasPrefix(r.URL.Path, "/s3") {
			serveTarget(w, r, mode)
			return
		}
		host := strings.TrimPrefix(srv.URL, "http://")
		w.Header().Set("Location", "http://USERMARK:PWMARK@"+host+"/s3/PATHMARK?X-Amz-Signature=SIGSECRET")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x202e {
			return true
		}
	}
	return false
}

type leakCall func(context.Context, gitlab.Client) error

func leakCalls() map[string]leakCall {
	return map[string]leakCall{
		"rest": func(ctx context.Context, c gitlab.Client) error { _, err := c.CurrentUser(ctx); return err },
		"graphql": func(ctx context.Context, c gitlab.Client) error {
			_, err := c.ListPipelines(ctx, "g/p", gitlab.ListPipelinesOptions{})
			return err
		},
		"scopes": func(ctx context.Context, c gitlab.Client) error { _, err := c.TokenScopes(ctx); return err },
		"trace": func(ctx context.Context, c gitlab.Client) error {
			_, _, err := c.JobTrace(ctx, "g/p", 1, 0)
			return err
		},
		"artifact": func(ctx context.Context, c gitlab.Client) error {
			st, err := c.DownloadArtifact(ctx, "g/p", 1, model.Artifact{Type: "archive", Size: 2}, 10)
			if err == nil {
				_, err = io.ReadAll(st.Body)
				_ = st.Body.Close()
			}
			return err
		},
		"write": func(ctx context.Context, c gitlab.Client) error { _, err := c.RetryJob(ctx, "g/p", 1); return err },
		"draft": func(ctx context.Context, c gitlab.Client) error { return c.SetMergeRequestDraft(ctx, "g/p", 1, true) },
		"draft write": func(ctx context.Context, c gitlab.Client) error {
			return c.MergeMergeRequest(ctx, "g/p", 1, gitlab.MergeOptions{})
		},
	}
}

// leakContext returns the context of a mode: hang-deadline and hang-cancel end
// the wait early.
func leakContext(t *testing.T, mode string) context.Context {
	t.Helper()
	ctx := context.Background()
	switch mode {
	case "hang-deadline":
		ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	case "hang-cancel":
		ctx, cancel := context.WithCancel(ctx)
		time.AfterFunc(150*time.Millisecond, cancel)
		t.Cleanup(cancel)
		return ctx
	}
	return ctx
}

// assertNoLeak checks Error and ErrText of err for the redirect target, the
// server's bytes and controls.
func assertNoLeak(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("want an error")
	}
	marks := append(append([]string{}, leakMarkers...), serverBytes...)
	for label, text := range map[string]string{"Error": err.Error(), "ErrText": ui.ErrText(err)} {
		for _, m := range marks {
			if strings.Contains(text, m) {
				t.Errorf("%s %q shows %q", label, text, m)
			}
		}
		if hasControl(text) {
			t.Errorf("%s %q has a control character", label, text)
		}
		if len(text) > 4096 {
			t.Errorf("%s is %d bytes", label, len(text))
		}
	}
}

// runLeakCase runs one call against a server whose redirect target misbehaves as mode says.
func runLeakCase(t *testing.T, mode, name string, direct bool, call leakCall) {
	t.Helper()
	srvMode := mode
	if strings.HasPrefix(mode, "hang") {
		srvMode = "hang"
	}
	srv := redirectingServer(t, srvMode, direct)
	c, err := gitlab.New(srv.URL, "tok", gitlab.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	err = call(leakContext(t, mode), c)
	if err == nil && mode == "bad trailer" && !strings.Contains("graphql trace artifact", name) {
		return // the JSON decoder stops before the trailer
	}
	assertNoLeak(t, err)
	if mode == "500" && name == "rest" && gitlab.StatusCode(err) != 500 {
		t.Errorf("StatusCode = %d: %v", gitlab.StatusCode(err), err)
	}
}

func TestNoRedirectTargetInAnyErrorAfterAFollowedRedirect(t *testing.T) {
	modes := []string{"abort", "reset", "hang-deadline", "hang-cancel", "bad header", "bad status", "bad length", "bad encoding", "bad proto", "bad chunk", "bad trailer", "500", "404"}
	for _, mode := range modes {
		for name, call := range leakCalls() {
			t.Run(mode+"/"+name, func(t *testing.T) { runLeakCase(t, mode, name, false, call) })
			t.Run(mode+"/direct/"+name, func(t *testing.T) { runLeakCase(t, mode, name, true, call) })
		}
	}
}
