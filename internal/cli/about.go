package cli

import (
	"os"
	"path/filepath"
	"slices"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/auth"
)

// The closed sets the about screen shows; nothing else reaches ui.Deps.
const (
	sourceKeyring = "keyring"
	sourceEnv     = "GITLAB_TOKEN"
	sourceGlab    = "glab"
	scopeAPI      = "api"
	scopeReadAPI  = "read_api"
)

// sourceLabel names a token source for display; an unknown source is "".
func sourceLabel(s auth.Source) string {
	switch s {
	case auth.SourceEnv:
		return sourceEnv
	case auth.SourceKeyring:
		return sourceKeyring
	case auth.SourceGlab:
		return sourceGlab
	}
	return ""
}

// scopeClass reduces the token's scopes to what the screen can say: "api"
// (read and write), "read_api" (read only) or "" (unknown or neither).
func scopeClass(scopes []string) string {
	switch {
	case slices.Contains(scopes, scopeAPI):
		return scopeAPI
	case slices.Contains(scopes, scopeReadAPI):
		return scopeReadAPI
	}
	return ""
}

// debugStateDir is the directory that holds the debug log: the state
// directory (XDG_STATE_HOME or ~/.local/state) plus the app name.
func debugStateDir() (string, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, app.Name), nil
}

// debugLogPath is the debug log's path when logging is on, else "".
func debugLogPath(enabled bool) string {
	dir, err := debugStateDir()
	if !enabled || err != nil {
		return ""
	}
	return filepath.Join(dir, "debug.log")
}
