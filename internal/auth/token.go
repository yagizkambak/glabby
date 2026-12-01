// Package auth resolves GitLab tokens from env, the OS keyring, or glab's config.
package auth

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

// Source says where a token came from.
type Source string

// Token sources.
const (
	SourceEnv     Source = "env"
	SourceKeyring Source = "keyring"
	SourceGlab    Source = "glab"
)

// defaultEnvHost is the host GITLAB_TOKEN applies to when GITLAB_HOST is unset.
const defaultEnvHost = "gitlab.com"

// ErrNoToken means no token could be found for a context.
var ErrNoToken = errors.New("no token in GITLAB_TOKEN, OS keyring or glab config; see README.md#token")

// Resolver finds a token for a context. Zero values pick sane defaults.
type Resolver struct {
	Getenv         func(string) string // nil: os.Getenv
	Keyring        Keyring             // nil: keyring step skipped
	GlabConfigPath string              // "": ~/.config/glab-cli/config.yml
}

// Token resolves env > keyring > glab. Errors never contain token values.
func (r Resolver) Token(ctx config.Context) (string, Source, error) {
	getenv := r.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if tok := envToken(ctx.Host, getenv); tok != "" {
		return tok, SourceEnv, nil
	}
	var refused error
	if r.Keyring != nil {
		tok, why := keyringToken(r.Keyring, ctx.Name, ctx.Host)
		if tok != "" {
			return tok, SourceKeyring, nil
		}
		if why != nil {
			// Names and a reason only, never values (nothing may reach stderr under the TUI).
			slog.Debug("keyring token refused", "context", ctx.Name, "reason", why.Error())
		}
		refused = why
	}
	if tok := r.glabToken(ctx.Host, getenv); tok != "" {
		return tok, SourceGlab, nil
	}
	if refused != nil {
		return "", "", refusedError{reason: refused, msg: fmt.Sprintf(
			"context %q (%s): %s, and GITLAB_TOKEN and glab have no token for it; "+
				"run `config set-token %q` again (with your --config flag, if you use one)",
			ctx.Name, ctx.HostLabel(), refused, ctx.Name)}
	}
	return "", "", fmt.Errorf("context %q (%s): %w", ctx.Name, ctx.HostLabel(), ErrNoToken)
}

func envToken(host string, getenv func(string) string) string {
	tok := getenv("GITLAB_TOKEN")
	if tok == "" {
		return ""
	}
	target := getenv("GITLAB_HOST")
	if target == "" {
		target = defaultEnvHost
	}
	norm := config.NormalizeHost(target)
	if norm == "" || norm != config.NormalizeHost(host) {
		return ""
	}
	return tok
}

func (r Resolver) glabToken(host string, getenv func(string) string) string {
	want := config.NormalizeHost(host)
	if want == "" {
		return ""
	}
	path := r.GlabConfigPath
	if dir := getenv("GLAB_CONFIG_DIR"); path == "" && dir != "" {
		path = filepath.Join(dir, "config.yml")
	}
	if path == "" {
		base := getenv("XDG_CONFIG_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return ""
			}
			base = filepath.Join(home, ".config")
		}
		path = filepath.Join(base, "glab-cli", "config.yml")
	}
	data, err := fsutil.ReadRegular(path)
	if err != nil {
		return ""
	}
	var cfg struct {
		Hosts map[string]struct {
			Token string `yaml:"token"`
		} `yaml:"hosts"`
	}
	if yaml.Unmarshal(data, &cfg) != nil {
		return ""
	}
	for k, v := range cfg.Hosts {
		if config.NormalizeHost(k) == want {
			return v.Token
		}
	}
	return ""
}

// refusedError reports a keyring entry that was refused. It matches both the
// reason and ErrNoToken, and its text names the reason instead of claiming
// that no token exists.
type refusedError struct {
	reason error
	msg    string
}

func (e refusedError) Error() string   { return e.msg }
func (e refusedError) Unwrap() []error { return []error{e.reason, ErrNoToken} }
