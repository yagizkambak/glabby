package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/auth"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
)

// A host that redirects every API call elsewhere is a start failure with a
// clear text, not a UI whose every view fails.
func TestConnectRefusedRedirectIsAStartFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://s3.example/x?sig=SECRETSIG")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	err := connectTo(t, srv, "gitlab.com", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil || !strings.Contains(err.Error(), "redirects to another address") || strings.Contains(err.Error(), "SECRETSIG") {
		t.Fatalf("err = %v", err)
	}
}

// envToken is a getenv that only knows GITLAB_TOKEN.
func envToken(v string) func(string) string {
	return func(k string) string {
		if k == "GITLAB_TOKEN" {
			return v
		}
		return ""
	}
}

func connectTo(t *testing.T, srv *httptest.Server, host string, log *slog.Logger) error {
	t.Helper()
	res := auth.Resolver{Getenv: envToken("glpat-test")}
	cx := config.Context{Name: "work", Host: host, Project: "g/p"}
	_, err := connect(context.Background(), cx, res, func(_, token string, opts ...gitlab.Option) (gitlab.Client, error) {
		return gitlab.New(srv.URL, token, append(opts, gitlab.WithHTTPClient(srv.Client()))...)
	}, log)
	return err
}

// The start failure carries the refusal's own text, whatever the refusal was.
func TestConnectShowsTheRefusalsOwnText(t *testing.T) {
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"cross origin": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://s3.example/x?sig=SECRETSIG")
			w.WriteHeader(http.StatusFound)
		}, "redirects to another address"},
		"loop": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/again?sig=SECRETSIG", http.StatusFound)
		}, "redirects too often"},
		"bad location": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "http://%zz/x?sig=SECRETSIG")
			w.WriteHeader(http.StatusFound)
		}, "sent an invalid redirect"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			t.Cleanup(srv.Close)
			err := connectTo(t, srv, "gitlab.com", slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "README.md#token") || strings.Contains(err.Error(), "SECRETSIG") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

// A followed redirect whose target then drops the connection must not put the
// target into the start-up log.
func TestConnectLogNeverNamesTheRedirectTarget(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/s3") {
			w.Header().Set("Location", "http://USERMARK:PWMARK@"+strings.TrimPrefix(srv.URL, "http://")+"/s3/PATHMARK?X-Amz-Signature=SIGSECRET")
			w.WriteHeader(http.StatusFound)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	var logs strings.Builder
	if err := connectTo(t, srv, "gitlab.com", slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
		t.Fatalf("a scope failure must not stop the start: %v", err)
	}
	if !strings.Contains(logs.String(), "token scopes unavailable") {
		t.Fatalf("no scope warning in %q", logs.String())
	}
	for _, m := range []string{"PATHMARK", "SIGSECRET", "USERMARK", "PWMARK", "/s3"} {
		if strings.Contains(logs.String(), m) {
			t.Errorf("log shows %q: %s", m, logs.String())
		}
	}
}

// Raw C1, bidi and escape bytes of a server's message do not reach the log.
func TestConnectLogStripsControlsOfServerText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		bidi, c1 := string(rune(0x202e)), string(rune(0x9b))
		_, _ = w.Write([]byte(`{"message":"A` + c1 + `31mB` + bidi + `C\u001b]52;c;QQ\u0007D"}`))
	}))
	t.Cleanup(srv.Close)
	rec := &recordHandler{}
	if err := connectTo(t, srv, "gitlab.com", slog.New(rec)); err != nil {
		t.Fatal(err)
	}
	logs := rec.text()
	if !strings.Contains(logs, "token scopes unavailable") {
		t.Fatalf("no warning: %q", logs)
	}
	for _, r := range logs {
		if r == 0x9b || r == 0x202e || r == 0x1b || r == 0x07 {
			t.Fatalf("control %U in the log: %q", r, logs)
		}
	}
	if !strings.Contains(logs, "A") {
		t.Errorf("the text itself is gone: %q", logs)
	}
}

// recordHandler keeps the raw text of messages and attributes (the text and
// JSON handlers would escape controls and hide them).
type recordHandler struct{ parts []string }

func (h *recordHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordHandler) Handle(_ context.Context, r slog.Record) error {
	h.parts = append(h.parts, r.Message)
	r.Attrs(func(a slog.Attr) bool { h.parts = append(h.parts, a.Value.String()); return true })
	return nil
}
func (h *recordHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordHandler) WithGroup(string) slog.Handler      { return h }
func (h *recordHandler) text() string                       { return strings.Join(h.parts, " ") }

func hasHostileRune(s string) bool {
	for _, r := range s {
		if r == 0x9b || r == 0x202e || r == 0x1b || r == 0x07 {
			return true
		}
	}
	return false
}

// Every logged client or system error goes through logErr: no controls.
func TestLogErrStripsControls(t *testing.T) {
	text := "A" + string(rune(0x9b)) + "31mB" + string(rune(0x202e)) + "C\x1b]52;c;QQ\aD"
	rec := &recordHandler{}
	for _, lvl := range []slog.Level{slog.LevelInfo, slog.LevelWarn} {
		logErr(slog.New(rec), lvl, "msg", errors.New(text))
	}
	if got := rec.text(); hasHostileRune(got) || !strings.Contains(got, "A") {
		t.Errorf("logged %q", got)
	}
	if len(rec.parts) != 4 {
		t.Errorf("parts %q", rec.parts)
	}
}

// "no project detected" logs the error of getwd without controls.
func TestResolveProjectLogsSafeText(t *testing.T) {
	rec := &recordHandler{}
	getwd := func() (string, error) {
		return "", errors.New("bad" + string(rune(0x9b)) + "dir" + string(rune(0x202e)))
	}
	if got := resolveProject("", config.Context{Host: "gitlab.com"}, getwd, slog.New(rec)); got != "" {
		t.Fatalf("project %q", got)
	}
	if got := rec.text(); !strings.Contains(got, "no project detected") || hasHostileRune(got) {
		t.Errorf("logged %q", got)
	}
}
