// Package config reads and writes the kubectl-style contexts file.
package config

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

const defaultPoll = 5 * time.Second

// Context is one GitLab host/project target.
type Context struct {
	Name         string        `yaml:"name"`
	Host         string        `yaml:"host"`              // "gitlab.com"
	Project      string        `yaml:"project,omitempty"` // "group/sub/project"
	CACert       string        `yaml:"ca_cert,omitempty"` // reserved, not wired yet
	PollInterval time.Duration `yaml:"poll_interval,omitempty"`
	// RegistryHost replaces the host part of shown image addresses: host[:port][/prefix].
	RegistryHost string `yaml:"registry_host,omitempty"`
}

// Poll returns the poll interval, 5s when unset.
func (c Context) Poll() time.Duration {
	if c.PollInterval <= 0 {
		return defaultPoll
	}
	return c.PollInterval
}

// BaseURL returns the HTTPS base URL of the host.
func (c Context) BaseURL() string { return "https://" + NormalizeHost(c.Host) }

// ErrBadHost is returned for a host that is not a plain host[:port]. Its text
// never echoes the input, which may hold a password.
var ErrBadHost = errors.New("not a valid host: use host[:port], without credentials, spaces or special characters (write an internationalized name in punycode, xn--…)")

// ParseHost reduces user input such as " https://GitLab.com/group/ " to the
// bare lowercase host "gitlab.com": scheme, path and trailing slashes go. It
// refuses userinfo, control characters, spaces, backslashes, query, fragment,
// non-ASCII characters and an empty or non-numeric port, so the host a token
// is scoped to is the host the request goes to.
func ParseHost(h string) (string, error) {
	h = strings.TrimSpace(h)
	if h == "" {
		return "", errors.New("empty host")
	}
	if strings.IndexFunc(h, func(r rune) bool { return r < 0x21 || r > 0x7e || r == '\\' }) >= 0 {
		return "", ErrBadHost
	}
	rest := h
	if scheme, after, ok := strings.Cut(h, "://"); ok {
		if scheme == "" || strings.ContainsAny(scheme, "/@:?#[]%") {
			return "", ErrBadHost
		}
		rest = after
	}
	auth, _, _ := strings.Cut(rest, "/")
	auth = strings.TrimSuffix(auth, ":") // "host:" worked before; one empty port is dropped
	if auth == "" || strings.ContainsAny(auth, "@?#%") || strings.HasSuffix(auth, ":") {
		return "", ErrBadHost
	}
	u, err := url.Parse("https://" + auth)
	if err != nil || u.Host != auth || u.Hostname() == "" {
		return "", ErrBadHost
	}
	if !strings.HasPrefix(auth, "[") && strings.IndexFunc(u.Hostname(), notHostRune) >= 0 {
		return "", ErrBadHost
	}
	return strings.ToLower(auth), nil
}

func notHostRune(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return false
	}
	return r != '.' && r != '-' && r != '_'
}

// HostLabel is the host as shown to the user: normalized, or "(invalid host)"
// so a hand-edited value (it may hold a password) is never printed.
func (c Context) HostLabel() string {
	if strings.TrimSpace(c.Host) == "" {
		return ""
	}
	if h, err := ParseHost(c.Host); err == nil {
		return h
	}
	return "(invalid host)"
}

// NormalizeHost is ParseHost without the error: "" for an unusable host, so
// every caller fails closed.
func NormalizeHost(h string) string {
	n, err := ParseHost(h)
	if err != nil {
		return ""
	}
	return n
}

// Config is the on-disk contexts file.
type Config struct {
	CurrentContext string    `yaml:"current-context"`
	Contexts       []Context `yaml:"contexts"`
	// Theme names the colour theme (see internal/ui/theme); empty means default.
	Theme string `yaml:"theme,omitempty"`
	// DownloadDir is where artifacts are saved; empty means the default (see internal/download).
	DownloadDir string `yaml:"download_dir,omitempty"`
	// DownloadMaxSize caps one artifact download: "2GiB", "500MiB" or plain bytes.
	DownloadMaxSize string `yaml:"download_max_size,omitempty"`
	// Experimental lists opt-in Labs features (see internal/experiments).
	Experimental []string `yaml:"experimental,omitempty"`
	// CelebrateSound lets the celebrate experiment play its melody (see internal/celebrate).
	CelebrateSound bool `yaml:"celebrate_sound,omitempty"`
	// Telemetry is "on", "off" or "" (not asked yet, which counts as off); see internal/telemetry.
	Telemetry string `yaml:"telemetry,omitempty"`
	// TelemetryChosen is the local date (YYYY-MM-DD) the choice was made; `telemetry show` prints it.
	TelemetryChosen string `yaml:"telemetry_chosen,omitempty"`
}

const defaultMaxDownload = int64(2) << 30

var sizeUnits = map[string]int64{"": 1, "B": 1, "KIB": 1 << 10, "MIB": 1 << 20, "GIB": 1 << 30}

// ParseSize reads "2GiB", "500MiB", "10KiB", "1B" or plain bytes. It rejects
// values that are not positive or do not fit in an int64.
func ParseSize(s string) (int64, error) {
	t := strings.TrimSpace(s)
	i := 0
	for i < len(t) && t[i] >= '0' && t[i] <= '9' {
		i++
	}
	mult, ok := sizeUnits[strings.ToUpper(strings.TrimSpace(t[i:]))]
	if i == 0 || !ok {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	n, err := strconv.ParseInt(t[:i], 10, 64)
	if err != nil || n <= 0 || n > math.MaxInt64/mult {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	return n * mult, nil
}

// MaxDownload returns download_max_size in bytes, 2 GiB when unset. The error
// names the key.
func (c *Config) MaxDownload() (int64, error) {
	if strings.TrimSpace(c.DownloadMaxSize) == "" {
		return defaultMaxDownload, nil
	}
	n, err := ParseSize(c.DownloadMaxSize)
	if err != nil {
		return 0, fmt.Errorf("download_max_size: %w", err)
	}
	return n, nil
}

var (
	// ErrNoContext means no current context is selected.
	ErrNoContext = errors.New("no current context")
	// ErrDanglingContext means current-context names a context that does not exist.
	ErrDanglingContext = errors.New("current-context does not exist")
	// ErrUnknownContext means the named context does not exist.
	ErrUnknownContext = errors.New("unknown context")
)

// defaultDir is the app-owned config directory, "" when it cannot be resolved.
func defaultDir() string {
	p, err := DefaultPath()
	if err != nil {
		return ""
	}
	return filepath.Dir(p)
}

// tightenIfAppOwned chmods the config directory to 0700 only when it is the
// default one, never a user-chosen --config directory.
func tightenIfAppOwned(path string) error {
	dir := filepath.Dir(path)
	if d := defaultDir(); d == "" || dir != d {
		return nil
	}
	if err := fsutil.TightenDir(dir); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

// DefaultPath returns $XDG_CONFIG_HOME/<app>/config.yaml, falling back to ~/.config.
func DefaultPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home dir: %w", err)
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, app.Name, "config.yaml"), nil
}

// Load reads and validates the config; a missing file yields an empty config.
func Load(path string) (*Config, error) {
	cfg, err := load(path)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(path); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadLenient reads the config without validating it, so a broken file can be
// listed and repaired. Call Validate to learn what is wrong.
func LoadLenient(path string) (*Config, error) { return load(path) }

// readError is "read config: <reason> (<path>)": the reason of the failed read
// and where, with the home directory as ~. The chain stays unwrappable, so
// errors.Is still finds ErrNotRegular, ErrTooLarge and fs.ErrPermission.
type readError struct {
	path string
	err  error
}

func (e *readError) Error() string {
	return fmt.Sprintf("read config: %v (%s)", fsutil.Reason(e.err), fsutil.Tilde(e.path))
}

func (e *readError) Unwrap() error { return e.err }

var yamlLine = regexp.MustCompile(`line (\d+)`)

func load(path string) (*Config, error) {
	data, err := fsutil.ReadRegular(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, &readError{path: path, err: err}
	}
	cfg := &Config{}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		// The yaml error can quote file content; never forward it.
		if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
			return nil, fmt.Errorf("config is not valid YAML (line %s)", m[1])
		}
		return nil, errors.New("config is not valid YAML")
	}
	return cfg, nil
}

// Save writes the config atomically with mode 0600 (directory 0700). When path
// is a symlink the write goes to its final target and the link stays a link
// (fsutil.ResolveLink), whose directory is chmod-ed only when it is the app's own.
func (c *Config) Save(path string) error {
	if err := tightenIfAppOwned(path); err != nil {
		return err
	}
	target, err := fsutil.ResolveLink(path)
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return c.write(target)
}

func (c *Config) write(target fsutil.Target) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	if err := target.WriteFile(data, 0o600); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

// Update runs fn on the freshly loaded config under an exclusive lock
// (<path>.lock), then validates and saves it, so concurrent updates from
// several processes or goroutines cannot lose each other's changes. A symlinked
// path is resolved once under the lock; the path that was loaded is the path
// that is saved, even if the link changes while fn runs. The target's owner and
// permissions are not checked. The lock does not cover a writer that uses the
// target path directly.
func Update(path string, fn func(*Config) error) error {
	if err := tightenIfAppOwned(path); err != nil {
		return err
	}
	unlock, err := fsutil.Lock(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	target, err := fsutil.ResolveLink(path)
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	cfg, err := load(target.Path())
	if err != nil {
		return err
	}
	before := map[string]bool{}
	for _, p := range cfg.problems() {
		before[p.Error()] = true
	}
	if err := fn(cfg); err != nil {
		return err
	}
	// Only problems fn introduced block the save, so a file with several
	// problems can be repaired one command at a time.
	var added []error
	for _, p := range cfg.problems() {
		if !before[p.Error()] {
			added = append(added, p)
		}
	}
	if len(added) > 0 {
		return fmt.Errorf("invalid config (%s): %w", filepath.Base(path), problemList(added))
	}
	return cfg.write(target)
}

// Validate rejects an empty host, duplicate names and a dangling
// current-context. The error names the file, puts the reasons first and lists
// every problem.
func (c *Config) Validate(path string) error {
	if ps := c.problems(); len(ps) > 0 {
		return fmt.Errorf("invalid config (%s): %w", filepath.Base(path), problemList(ps))
	}
	return nil
}

// Shape reports the whole-file problems that make the config unusable whatever
// context is chosen: duplicate names and a dangling current-context. Per-context
// faults (host, registry_host) are left to Context.Problem.
func (c *Config) Shape() error {
	var out []error
	seen := map[string]bool{}
	for _, x := range c.Contexts {
		if seen[x.Name] {
			out = append(out, fmt.Errorf("duplicate context %q", x.Name))
		}
		seen[x.Name] = true
	}
	if c.CurrentContext != "" && !seen[c.CurrentContext] {
		out = append(out, fmt.Errorf("%w: %q", ErrDanglingContext, c.CurrentContext))
	}
	if len(out) == 0 {
		return nil
	}
	return problemList(out)
}

// problemList joins problems into one error; errors.Is sees each of them.
type problemList []error

func (l problemList) Error() string {
	parts := make([]string, len(l))
	for i, e := range l {
		parts[i] = e.Error()
	}
	return strings.Join(parts, "; ")
}

func (l problemList) Unwrap() []error { return l }

func (c *Config) problems() []error {
	var out []error
	seen := map[string]bool{}
	for _, x := range c.Contexts {
		if seen[x.Name] {
			out = append(out, fmt.Errorf("duplicate context %q", x.Name))
		}
		seen[x.Name] = true
		out = append(out, x.faults()...)
	}
	if c.CurrentContext != "" && !seen[c.CurrentContext] {
		out = append(out, fmt.Errorf("%w: %q", ErrDanglingContext, c.CurrentContext))
	}
	return out
}

func (c *Config) index(name string) int {
	for i, x := range c.Contexts {
		if x.Name == name {
			return i
		}
	}
	return -1
}

// Current returns the selected context.
func (c *Config) Current() (Context, error) {
	if c.CurrentContext == "" {
		return Context{}, ErrNoContext
	}
	i := c.index(c.CurrentContext)
	if i < 0 {
		return Context{}, ErrNoContext
	}
	return c.Contexts[i], nil
}

// Get returns the named context.
func (c *Config) Get(name string) (Context, error) {
	i := c.index(name)
	if i < 0 {
		return Context{}, fmt.Errorf("%w: %q", ErrUnknownContext, name)
	}
	return c.Contexts[i], nil
}

// Upsert replaces a context by name (keeping order) or appends it.
// The first context ever added becomes current.
func (c *Config) Upsert(ctx Context) {
	if i := c.index(ctx.Name); i >= 0 {
		c.Contexts[i] = ctx
	} else {
		c.Contexts = append(c.Contexts, ctx)
	}
	if c.CurrentContext == "" && len(c.Contexts) == 1 {
		c.CurrentContext = ctx.Name
	}
}

// Use selects the named context.
func (c *Config) Use(name string) error {
	if c.index(name) < 0 {
		return fmt.Errorf("%w: %q", ErrUnknownContext, name)
	}
	c.CurrentContext = name
	return nil
}

// Delete removes the named context, clearing the selection if it was current.
func (c *Config) Delete(name string) error {
	i := c.index(name)
	if i < 0 {
		return fmt.Errorf("%w: %q", ErrUnknownContext, name)
	}
	c.Contexts = append(c.Contexts[:i], c.Contexts[i+1:]...)
	if c.CurrentContext == name {
		c.CurrentContext = ""
	}
	return nil
}
