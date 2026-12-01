package app

import (
	"os"
	"runtime"
	"strings"
)

// secretEnv names the variables that carry the user's GitLab credentials and
// target. A child process (git, clip.exe) needs neither.
var secretEnv = [...]string{"GITLAB_TOKEN", "GITLAB_HOST"}

// ChildEnv is the current environment without the GitLab credential
// variables, for a child process that does not need them. The result is never
// nil: exec treats a nil Env as "inherit everything", an empty one as empty.
func ChildEnv() []string { return filterEnv(os.Environ(), runtime.GOOS == "windows") }

func filterEnv(env []string, foldCase bool) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		// A leading '=' belongs to the name (Windows "=C:=C:\dir" entries).
		name := kv
		if i := strings.IndexByte(kv[min(1, len(kv)):], '='); i >= 0 {
			name = kv[:i+min(1, len(kv))]
		}
		if !isSecretEnv(name, foldCase) {
			out = append(out, kv)
		}
	}
	return out
}

func isSecretEnv(name string, foldCase bool) bool {
	for _, s := range secretEnv {
		if name == s || foldCase && strings.EqualFold(name, s) {
			return true
		}
	}
	return false
}

// TakeSecretEnv removes the GitLab credential variables from the process
// environment and returns a getenv that still knows them. A library that
// starts a child with a nil Env (dbus-launch, /usr/bin/security) would
// otherwise hand them on. Call it once, first thing in main; from then on
// os.Getenv knows neither of them, only the returned getenv does. The block the
// process was started with stays readable for the same user
// (/proc/<pid>/environ).
func TakeSecretEnv() func(string) string {
	return takeSecretEnv(runtime.GOOS == "windows")
}

func takeSecretEnv(foldCase bool) func(string) string {
	taken := make(map[string]string, len(secretEnv))
	for _, name := range secretEnv {
		taken[name] = os.Getenv(name)
		// A failed unset still leaves the captured value usable; nothing is printed.
		_ = os.Unsetenv(name)
	}
	return func(name string) string {
		for _, s := range secretEnv {
			if name == s || foldCase && strings.EqualFold(name, s) {
				return taken[s]
			}
		}
		return os.Getenv(name)
	}
}
