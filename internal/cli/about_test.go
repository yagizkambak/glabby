package cli

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/auth"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
)

func TestAboutSourceLabelClosedSet(t *testing.T) {
	tests := map[auth.Source]string{
		auth.SourceEnv: "GITLAB_TOKEN", auth.SourceKeyring: "keyring", auth.SourceGlab: "glab",
		"": "", "evil\x1b[31m": "",
	}
	for src, want := range tests {
		if got := sourceLabel(src); got != want {
			t.Errorf("%q: %q, want %q", src, got, want)
		}
	}
}

func TestAboutScopeClassClosedSet(t *testing.T) {
	tests := []struct {
		scopes []string
		want   string
	}{
		{[]string{"read_user", "api"}, "api"},
		{[]string{"read_api", "api"}, "api"},
		{[]string{"read_api"}, "read_api"},
		{[]string{"read_repository"}, ""},
		{[]string{"API", "read_api "}, ""},
		{nil, ""},
	}
	for _, tc := range tests {
		if got := scopeClass(tc.scopes); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.scopes, got, tc.want)
		}
	}
}

func TestAboutDebugLogPath(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	if got := debugLogPath(false); got != "" {
		t.Errorf("off: %q", got)
	}
	if got := debugLogPath(true); got != filepath.Join("/state", app.Name, "debug.log") {
		t.Errorf("on: %q", got)
	}
}

func TestAboutConnectSetsTokenSourceAndScope(t *testing.T) {
	const envTok = "glpat-about-token"
	res := auth.Resolver{Getenv: func(k string) string {
		if k == "GITLAB_TOKEN" {
			return envTok
		}
		return ""
	}}
	fake := func(scopes []string, err error) func(string, string, ...gitlab.Option) (gitlab.Client, error) {
		return func(string, string, ...gitlab.Option) (gitlab.Client, error) {
			return &gitlabtest.Fake{TokenScopesFn: func(context.Context) ([]string, error) { return scopes, err }}, nil
		}
	}
	cx := config.Context{Name: "work", Host: "gitlab.com", Project: "g/p"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := connect(context.Background(), cx, res, fake([]string{"read_api"}, nil), log)
	if err != nil || d.TokenSource != "GITLAB_TOKEN" || d.TokenScope != "read_api" || d.CanWrite {
		t.Fatalf("%+v %v", d, err)
	}
	d, err = connect(context.Background(), cx, res, fake([]string{"api"}, nil), log)
	if err != nil || d.TokenScope != "api" || !d.CanWrite {
		t.Fatalf("%+v %v", d, err)
	}
	d, err = connect(context.Background(), cx, res, fake(nil, context.DeadlineExceeded), log)
	if err != nil || d.TokenScope != "" || d.TokenSource != "GITLAB_TOKEN" {
		t.Fatalf("scopes unavailable: %+v %v", d, err)
	}
}
