package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/auth"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/project"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/state"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/clipboard"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/about"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/contexts"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/environments"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/jobs"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/mergerequests"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/packages"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/pipelines"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/projects"
	ratelimitview "gitlab.com/yagizkambak/glabby/internal/ui/views/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/registry"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/runners"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/schedules"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/themes"
)

// scopesTimeout stays above net/http's 10 s TLS handshake timeout, so on a
// network that drops large ClientHellos the gitlab client can still retry the
// handshake without the post-quantum key share.
const scopesTimeout = 20 * time.Second

// clientFactory builds a GitLab client (tests inject fakes).
type clientFactory func(baseURL, token string, opts ...gitlab.Option) (gitlab.Client, error)

// historyClientFactory builds clients that all record into h.
func historyClientFactory(h *ratelimit.History) clientFactory {
	return func(baseURL, token string, opts ...gitlab.Option) (gitlab.Client, error) {
		all := append([]gitlab.Option{gitlab.WithHistory(h)}, opts...)
		return gitlab.New(baseURL, token, all...)
	}
}

// prepared is the result of prepare: shell dependencies plus start-up notices.
type prepared struct {
	deps  ui.Deps
	toast string
	start string // configured start module; the shell shows the picker instead while no project is set
}

// connect resolves the token for cx, constructs a client and checks token scopes.
// A 401 fails the connection; other scope errors leave CanWrite=false and record
// a notice on the returned Deps.
func connect(ctx context.Context, cx config.Context, res auth.Resolver,
	newClient clientFactory, log *slog.Logger,
) (ui.Deps, error) {
	tok, src, err := res.Token(cx)
	if err != nil {
		return ui.Deps{}, err
	}
	log.Info("token resolved", "context", cx.Name, "source", string(src))
	refresher := func() (string, error) {
		refreshed, rsrc, rerr := res.Token(cx)
		if rerr != nil {
			return "", rerr
		}
		log.Info("token re-resolved", "context", cx.Name, "source", string(rsrc))
		return refreshed, nil
	}
	client, err := newClient(cx.BaseURL(), tok, gitlab.WithTokenRefresher(refresher))
	if err != nil {
		return ui.Deps{}, err
	}
	deps := ui.Deps{Client: client, Context: cx, Project: cx.Project, TokenSource: sourceLabel(src)}
	sctx, cancel := context.WithTimeout(ctx, scopesTimeout)
	defer cancel()
	scopes, err := client.TokenScopes(sctx)
	if gitlab.StatusCode(err) == http.StatusUnauthorized {
		return ui.Deps{}, fmt.Errorf("token rejected for %s: create a new token (see README.md#token)", cx.HostLabel())
	}
	if gitlab.IsRedirectRefused(err) {
		// Every call would fail the same way: say so instead of starting a dead UI.
		var ut interface{ UserText() string }
		text := "the server redirects the request"
		if errors.As(err, &ut) {
			text = ut.UserText()
		}
		return ui.Deps{}, fmt.Errorf("%s: %s (see README.md#token)", cx.HostLabel(), text)
	}
	if err != nil {
		logErr(log, slog.LevelWarn, "token scopes unavailable", err)
		deps.Notice = "could not read token scopes; actions disabled"
	} else {
		deps.CanWrite, deps.TokenScope = slices.Contains(scopes, "api"), scopeClass(scopes)
	}
	return deps, nil
}

func newConnector(res auth.Resolver, newClient clientFactory, log *slog.Logger) ui.Connector {
	return func(ctx context.Context, cx config.Context) (ui.Deps, error) {
		return connect(ctx, cx, res, newClient, log)
	}
}

// loadContext loads the config and picks the context: the explicit one when
// ctxFlag is set (leniently, so problems elsewhere do not block it), else the
// current one.
func loadContext(cfgPath, ctxFlag string) (config.Context, error) {
	// Problems of contexts that are not used must not block the start; the
	// whole-file ones (unreadable YAML, duplicates, a dangling current-context)
	// still do, and the chosen context is checked below.
	cfg, err := config.LoadLenient(cfgPath)
	if err == nil && ctxFlag == "" {
		err = cfg.Shape()
	}
	if errors.Is(err, config.ErrDanglingContext) {
		return config.Context{}, fmt.Errorf("%w; fix it with \"%s config use-context <name>\" or \"%s config set-context <name> --host gitlab.com\"", err, app.Name, app.Name)
	}
	if err != nil {
		return config.Context{}, err
	}
	var cx config.Context
	if ctxFlag != "" {
		cx, err = cfg.Get(ctxFlag)
	} else {
		cx, err = cfg.Current()
	}
	if err != nil {
		if errors.Is(err, config.ErrNoContext) {
			return config.Context{}, fmt.Errorf("no context configured: run \"%s config set-context <name> --host gitlab.com\" (see README.md#token)", app.Name)
		}
		return config.Context{}, err
	}
	if err := cx.Problem(); err != nil {
		return config.Context{}, err
	}
	return cx, nil
}

// logErr logs err's text with controls removed: it may carry a server's bytes
// (C1 and bidi controls reach a debug log as they are otherwise).
func logErr(log *slog.Logger, level slog.Level, msg string, err error) {
	log.Log(context.Background(), level, msg, "err", textsafe.Text(err.Error()))
}

// resolveProject picks the project: the flag, else the context's, else the
// git remote of the working directory. "" means none (the picker is shown).
func resolveProject(projectFlag string, cx config.Context, getwd func() (string, error), log *slog.Logger) string {
	if projectFlag != "" {
		return projectFlag
	}
	if cx.Project != "" {
		return cx.Project
	}
	dir, err := getwd()
	if err == nil {
		var proj string
		if proj, err = project.Detect(dir, cx.Host); err == nil {
			return proj
		}
	}
	logErr(log, slog.LevelInfo, "no project detected", err)
	return ""
}

// prepare resolves context, token, client, project and token scopes. It never
// starts the program, so tests can stop before the terminal is touched.
func prepare(cfgPath, ctxFlag, projectFlag string, res auth.Resolver,
	getwd func() (string, error), newClient clientFactory, log *slog.Logger,
) (prepared, error) {
	cx, err := loadContext(cfgPath, ctxFlag)
	if err != nil {
		return prepared{}, err
	}
	deps, err := connect(context.Background(), cx, res, newClient, log)
	if err != nil {
		return prepared{}, err
	}
	proj := resolveProject(projectFlag, cx, getwd, log)

	toast := deps.Notice
	deps.Notice = ""
	deps.Project = proj
	deps.ConfigPath = cfgPath
	log.Info("prepared", "host", cx.Host, "project", proj, "can_write", deps.CanWrite)
	return prepared{deps: deps, toast: toast, start: "pipelines"}, nil
}

// lazySub forwards to a poller created after the program (the poller needs
// program.Send, the shell needs the subscriber).
type lazySub struct{ p *poller.Poller }

// snapshot reports the poller's subscriptions; empty before the poller exists.
func (l *lazySub) snapshot() []poller.JobInfo {
	if l.p == nil {
		return nil
	}
	return l.p.Snapshot()
}

func (l *lazySub) Set(jobs []poller.Job) {
	if l.p != nil {
		l.p.Set(jobs)
	}
}

// openSafeDebugLog ensures dir exists, opens debug.log inside it without
// following symlinks, confirms it is a regular file and tightens its mode.
func openSafeDebugLog(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create log dir: %w", err)
	}
	f, err := openDebugLogInDir(dir)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat debug log: %w", err)
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, errors.New("debug log is not a regular file")
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("chmod debug log: %w", err)
	}
	return f, nil
}

// debugLogger returns a JSON file logger when enabled, else a discard logger.
func debugLogger(enabled bool) (*slog.Logger, func(), error) {
	if !enabled {
		noClose := func() {
			// Nothing to close: the discard logger holds no file.
		}
		return slog.New(slog.NewJSONHandler(io.Discard, nil)), noClose, nil
	}
	dir, err := debugStateDir()
	if err != nil {
		return nil, nil, fmt.Errorf("resolve home dir: %w", err)
	}
	f, err := openSafeDebugLog(dir)
	if err != nil {
		return nil, nil, err
	}
	h := slog.NewJSONHandler(f, &slog.HandlerOptions{Level: slog.LevelDebug})
	return slog.New(h), func() { _ = f.Close() }, nil
}

// resolveTheme applies the theme: --theme flag, else config "theme:", else
// default. An unknown flag value is an error; an unknown config value falls
// back to default and returns a warning for a toast.
func resolveTheme(flag, cfgPath string) (warn string, err error) {
	if flag != "" {
		return "", theme.Apply(flag)
	}
	cfg, lerr := config.Load(cfgPath)
	if lerr != nil || cfg.Theme == "" {
		return "", theme.Apply("") // prepare reports config errors
	}
	if aerr := theme.Apply(cfg.Theme); aerr != nil {
		_ = theme.Apply("")
		//nolint:nilerr // a bad theme name in the config is a warning, not a startup failure
		return fmt.Sprintf("unknown theme %q in config; using %s", cfg.Theme, theme.Default), nil
	}
	return "", nil
}

// runTUI prepares dependencies and runs the shell until the user quits.
// The TUI always uses the real TTY (os.Stdin/os.Stdout), not Streams.
func runTUI(o *options, ctxFlag, projectFlag, themeFlag string, expFlags []string, debug, noBell, noTelemetry bool) error {
	log, closeLog, err := startLogging(debug)
	if err != nil {
		return err
	}
	defer closeLog()

	path, err := o.cfgPath()
	if err != nil {
		return err
	}
	dl, err := newDownloads(path)
	if err != nil {
		return err
	}
	themeWarn, err := resolveTheme(themeFlag, path)
	if err != nil {
		return err
	}
	exps, expWarn, err := resolveExperiments(expFlags, path)
	if err != nil {
		return err
	}
	res := o.resolver()
	hist := &ratelimit.History{}
	newClient := historyClientFactory(hist)
	p, err := prepare(path, ctxFlag, projectFlag, res, os.Getwd, newClient, log)
	if err != nil {
		return err
	}

	if rec, rerr := state.DefaultRecent(); rerr == nil {
		p.deps.Recent = rec
	} else {
		logErr(log, slog.LevelWarn, "recent projects unavailable", rerr)
	}
	p.toast = joinToast(p.toast, themeWarn, expWarn)
	sub := &lazySub{}
	p.deps.History, p.deps.PollerSnapshot = hist, sub.snapshot
	p.deps.Downloads, p.deps.Experiments, p.deps.DebugLog = dl, exps, debugLogPath(debug)
	telEnv := o.env()
	var consentOpts []ui.ShellOption
	if tel := wireTelemetry(&p.deps, path, noTelemetry, telEnv); tel != nil {
		go tel.Flush()
		defer tel.Stop()
		tty := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
		consentOpts = consentOptions(tel, path, noTelemetry, tty, telEnv)
	}
	player := wireCelebrate(&p.deps, exps, path, noBell, realLabEnv())
	stopSignals := watchSignals(player, realSigHook())
	// One serialised writer for everything that reaches the terminal, so the
	// bell and OSC 52 never interleave with a renderer frame.
	out := ui.NewSyncWriter(os.Stdout)
	p.deps.Clipboard = clipboard.New(out, os.Getenv, nil)
	bell := io.Writer(out)
	if noBell {
		bell = nil
	}
	shellOpts := []ui.ShellOption{
		ui.WithBell(bell),
		ui.WithConnector(newConnector(res, newClient, log)),
	}
	modules := []ui.Module{
		pipelines.Module(),
		jobs.Module(),
		schedules.Module(),
		projects.Module(),
		contexts.Module(),
		mergerequests.Module(),
		environments.Module(),
		packages.Module(),
		registry.Module(),
		runners.Module(),
		themes.Module(),
		ratelimitview.Module(),
		about.Module(),
	}
	shellOpts = append(shellOpts, consentOpts...)
	shell := ui.NewShell(p.deps, modules, p.start, sub, shellOpts...)
	prog := tea.NewProgram(shell, tea.WithAltScreen(), tea.WithOutput(out))
	sub.p = poller.New(prog.Send, func() float64 { return ratelimit.Multiplier(shell.RateLimit()) }, time.After)
	if p.toast != "" {
		go prog.Send(ui.ToastMsg{Text: p.toast})
	}
	stopHangup := onHangup(prog.Quit)
	runErr := runClosing(func() (tea.Model, error) { return prog.Run() }, dl, player)
	stopSignals()
	stopHangup()
	sub.p.Stop() // only after Run returns: Stop can block on a pending Send
	logErr(log, slog.LevelInfo, "exit", errors.New(fmt.Sprint(runErr)))
	return runErr
}

// newDownloads builds the artifact download manager from the config file. The
// file is read leniently: other problems surface where they matter.
func newDownloads(cfgPath string) (*download.Manager, error) {
	cfg, err := config.LoadLenient(cfgPath)
	if err != nil {
		return nil, err
	}
	limit, err := cfg.MaxDownload()
	if err != nil {
		return nil, err
	}
	dir, configured := cfg.DownloadDir, cfg.DownloadDir != ""
	if !configured {
		home, _ := os.UserHomeDir()
		dir = download.DefaultDir(os.Getenv, home)
	}
	return download.New(dir, configured, limit), nil
}

// onHangup calls quit when the terminal goes away (SIGHUP), which Bubble Tea
// does not handle: a running download must still remove its .part. A hangup
// ignored by the parent (nohup) stays ignored.
func onHangup(quit func()) (stop func()) {
	if signal.Ignored(syscall.SIGHUP) {
		return func() {}
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		select {
		case <-ch:
			quit()
		case <-done:
		}
	}()
	return func() {
		signal.Stop(ch)
		close(done)
	}
}

// closer is something that must be shut down on every exit path.
type closer interface{ Close() }

// runClosing runs the program and then closes every closer, a panic included:
// the download manager cancels a running download and waits at most 2 s for
// its .part cleanup; the celebration player stops its helper.
func runClosing(run func() (tea.Model, error), closers ...closer) error {
	for _, c := range closers {
		defer c.Close()
	}
	_, err := run()
	return err
}
