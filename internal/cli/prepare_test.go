package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/auth"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/pipelines"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/projects"
)

func scopesClient(err error) *gitlabtest.Fake {
	return &gitlabtest.Fake{TokenScopesFn: func(context.Context) ([]string, error) { return nil, err }}
}

func prepareFor(t *testing.T, proj string, c gitlab.Client, getwd func() (string, error)) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{}
	cfg.Upsert(config.Context{Name: "work", Host: "gitlab.com", Project: proj})
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	res := auth.Resolver{Getenv: func(k string) string {
		if k == "GITLAB_TOKEN" {
			return "tok"
		}
		return ""
	}}
	_, err := prepare(path, "", "", res, getwd,
		func(string, string, ...gitlab.Option) (gitlab.Client, error) { return c, nil },
		slog.New(slog.NewJSONHandler(io.Discard, nil)))
	return err
}

func TestPrepareTokenRejected(t *testing.T) {
	err := prepareFor(t, "g/p", scopesClient(&gitlab.HTTPError{StatusCode: http.StatusUnauthorized, Op: "token info"}), nil)
	want := "token rejected for gitlab.com: create a new token (see README.md#token)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestPrepareScopesOtherErrorIsToast(t *testing.T) {
	if err := prepareFor(t, "g/p", scopesClient(errors.New("boom")), nil); err != nil {
		t.Fatal(err)
	}
}

func TestRunStartsPickerWithoutProject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{}
	cfg.Upsert(config.Context{Name: "work", Host: "gitlab.com"})
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	res := auth.Resolver{Getenv: func(k string) string {
		if k == "GITLAB_TOKEN" {
			return "tok"
		}
		return ""
	}}
	p, err := prepare(path, "", "", res, func() (string, error) { return t.TempDir(), nil },
		func(string, string, ...gitlab.Option) (gitlab.Client, error) { return scopesClient(nil), nil },
		slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if p.start != "pipelines" || p.deps.Project != "" || p.deps.ConfigPath != path {
		t.Fatalf("start=%q project=%q configPath=%q", p.start, p.deps.Project, p.deps.ConfigPath)
	}
	shell := ui.NewShell(p.deps, []ui.Module{pipelines.Module(), projects.Module()}, p.start, nil)
	shell.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	out := ansi.Strip(shell.View())
	if !strings.Contains(out, "no project") || !strings.Contains(out, "pick a project") {
		t.Fatalf("picker not shown without a project:\n%s", out)
	}
}

func TestRunConnectorResolvesNewContext(t *testing.T) {
	const secret = "glpat-super-secret-token" //nolint:gosec // fake token
	envVars := map[string]string{"GITLAB_TOKEN": secret, "GITLAB_HOST": "staging.example.com"}
	res := auth.Resolver{Getenv: func(k string) string { return envVars[k] }}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))

	var gotBaseURL, gotToken string
	fake := &gitlabtest.Fake{
		TokenScopesFn: func(context.Context) ([]string, error) { return []string{"api", "read_user"}, nil },
	}
	conn := newConnector(res, func(baseURL, token string, _ ...gitlab.Option) (gitlab.Client, error) {
		gotBaseURL, gotToken = baseURL, token
		return fake, nil
	}, log)

	cx := config.Context{Name: "staging", Host: "staging.example.com", Project: "ops/web"}
	deps, err := conn(context.Background(), cx)
	if err != nil {
		t.Fatal(err)
	}
	if gotBaseURL != "https://staging.example.com" || gotToken != secret {
		t.Fatalf("factory got baseURL=%q tokenMatch=%v", gotBaseURL, gotToken == secret)
	}
	if deps.Context.Name != "staging" || deps.Project != "ops/web" || !deps.CanWrite || deps.Notice != "" {
		t.Fatalf("unexpected deps: %+v", deps)
	}

	// 401 returns an error without leaking the token.
	conn401 := newConnector(res, func(string, string, ...gitlab.Option) (gitlab.Client, error) {
		return scopesClient(&gitlab.HTTPError{StatusCode: http.StatusUnauthorized, Op: "token info"}), nil
	}, log)
	_, err = conn401(context.Background(), cx)
	if err == nil || !strings.Contains(err.Error(), "token rejected for staging.example.com") {
		t.Fatalf("401 err = %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatal("token leaked in 401 error")
	}

	// Non-401 scope error succeeds with CanWrite=false and a notice.
	connScopeErr := newConnector(res, func(string, string, ...gitlab.Option) (gitlab.Client, error) {
		return scopesClient(errors.New("400 bad request")), nil
	}, log)
	deps, err = connScopeErr(context.Background(), cx)
	if err != nil {
		t.Fatalf("scope err should not fail connect: %v", err)
	}
	if deps.CanWrite || !strings.Contains(deps.Notice, "actions disabled") {
		t.Fatalf("expected CanWrite=false + notice, got %+v", deps)
	}
}

func TestConnectWiresTokenRefresherOn401(t *testing.T) {
	const (
		tokA = "glab-oauth-secret-old"
		tokB = "glab-oauth-secret-new"
	)
	glabPath := filepath.Join(t.TempDir(), "config.yml")
	writeGlab := func(host, tok string) {
		t.Helper()
		content := "hosts:\n  " + host + ":\n    token: " + tok + "\n"
		if err := os.WriteFile(glabPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var acceptedMu sync.RWMutex
	accepted := tokA
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acceptedMu.RLock()
		want := accepted
		acceptedMu.RUnlock()
		if r.Header.Get("Authorization") != "Bearer "+want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v4/personal_access_tokens/self":
			_, _ = w.Write([]byte(`{"scopes":["api"]}`))
		case "/api/v4/user":
			_, _ = w.Write([]byte(`{"id":9,"username":"aylin","name":"Aylin"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	host := strings.TrimPrefix(srv.URL, "http://")
	writeGlab(host, tokA)

	res := auth.Resolver{
		Getenv:         func(string) string { return "" },
		GlabConfigPath: glabPath,
	}
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))

	cx := config.Context{Name: "work", Host: host, Project: "g/p"}
	deps, err := connect(context.Background(), cx, res, func(_ string, token string, opts ...gitlab.Option) (gitlab.Client, error) {
		all := append([]gitlab.Option{gitlab.WithHTTPClient(srv.Client())}, opts...)
		return gitlab.New(srv.URL, token, all...)
	}, log)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate glab rotating its OAuth token mid-session.
	acceptedMu.Lock()
	accepted = tokB
	acceptedMu.Unlock()
	writeGlab(host, tokB)

	u, err := deps.Client.CurrentUser(context.Background())
	if err != nil {
		t.Fatalf("CurrentUser after glab rotation failed: %v", err)
	}
	if u.Username != "aylin" {
		t.Fatalf("username = %q, want aylin", u.Username)
	}
	if strings.Contains(logBuf.String(), tokA) || strings.Contains(logBuf.String(), tokB) {
		t.Fatal("token leaked into debug log")
	}
}

func danglingConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := "current-context: ghost\ncontexts:\n  - name: work\n    host: gitlab.com\n    project: g/p\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func prepareWith(path, ctxFlag string) error {
	res := auth.Resolver{Getenv: func(k string) string {
		if k == "GITLAB_TOKEN" {
			return "tok"
		}
		return ""
	}}
	_, err := prepare(path, ctxFlag, "", res, nil,
		func(string, string, ...gitlab.Option) (gitlab.Client, error) { return scopesClient(nil), nil },
		slog.New(slog.NewJSONHandler(io.Discard, nil)))
	return err
}

func TestPrepareDanglingContextHint(t *testing.T) {
	err := prepareWith(danglingConfig(t), "")
	if !errors.Is(err, config.ErrDanglingContext) || !strings.Contains(err.Error(), "config use-context") {
		t.Fatalf("err = %v", err)
	}
}

func TestPrepareExplicitContextIgnoresDangling(t *testing.T) {
	if err := prepareWith(danglingConfig(t), "work"); err != nil {
		t.Fatal(err)
	}
}

func TestConnectLogsTokenSource(t *testing.T) {
	const (
		envTok  = "glpat-env-secret-token"
		glabTok = "glpat-glab-secret-token"
	)
	glabPath := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(glabPath, []byte("hosts:\n  git.corp.example:\n    token: "+glabTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		env        map[string]string
		cx         config.Context
		wantTok    string
		wantSource string
	}{
		{
			name:       "GITLAB_TOKEN on gitlab.com logs source env",
			env:        map[string]string{"GITLAB_TOKEN": envTok},
			cx:         config.Context{Name: "work", Host: "gitlab.com", Project: "g/p"},
			wantTok:    envTok,
			wantSource: string(auth.SourceEnv),
		},
		{
			name:       "self-managed host falls back to glab and logs source glab",
			env:        map[string]string{"GITLAB_TOKEN": envTok},
			cx:         config.Context{Name: "corp", Host: "git.corp.example", Project: "g/p"},
			wantTok:    glabTok,
			wantSource: string(auth.SourceGlab),
		},
		{
			name:       "matching GITLAB_HOST on self-managed host logs source env",
			env:        map[string]string{"GITLAB_TOKEN": envTok, "GITLAB_HOST": "git.corp.example"},
			cx:         config.Context{Name: "corp", Host: "git.corp.example", Project: "g/p"},
			wantTok:    envTok,
			wantSource: string(auth.SourceEnv),
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&logBuf, nil))
			res := auth.Resolver{
				Getenv:         func(k string) string { return c.env[k] },
				GlabConfigPath: glabPath,
			}
			var gotTok string
			_, err := connect(context.Background(), c.cx, res, func(_, token string, _ ...gitlab.Option) (gitlab.Client, error) {
				gotTok = token
				return scopesClient(nil), nil
			}, log)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			if gotTok != c.wantTok {
				t.Fatalf("token match = false")
			}
			assertTokenLogSource(t, logBuf.Bytes(), c.wantSource, envTok, glabTok)
		})
	}
}

func assertTokenLogSource(t *testing.T, raw []byte, wantSource string, secrets ...string) {
	t.Helper()
	var rec struct {
		Msg    string `json:"msg"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(bytes.Split(raw, []byte("\n"))[0], &rec); err != nil {
		t.Fatalf("parse log JSON: %v", err)
	}
	if rec.Msg != "token resolved" || rec.Source != wantSource {
		t.Fatalf("log = %+v, want msg=%q source=%q", rec, "token resolved", wantSource)
	}
	logged := string(raw)
	for _, s := range secrets {
		if strings.Contains(logged, s) {
			t.Fatal("token leaked into debug log")
		}
	}
}
