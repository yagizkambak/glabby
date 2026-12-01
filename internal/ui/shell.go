package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	minWidth, minHeight = 80, 20
	chromeRows          = 5
	tickEvery           = 100 * time.Millisecond
	toastFrames         = 30
	connectTimeout      = 15 * time.Second
	gaugeCells          = 6
	sweepWidth          = 16
	sweepPeriod         = 9 // ~900ms at 100ms per tick
)

// contextSwitchedMsg carries the result of an asynchronous context switch.
type contextSwitchedMsg struct {
	seq  int
	deps Deps
	err  error
}

// ctxPollerMsg tags a poller fetch result with the context generation active
// when the subscription was published, so in-flight results from an earlier
// context are dropped even when two contexts share the same project path.
type ctxPollerMsg struct {
	gen int
	msg tea.Msg
}

const ctxKeyPrefix = "ctx#"

func fenceKey(gen int, k poller.Key) poller.Key {
	if gen == 0 {
		return k
	}
	return poller.Key(fmt.Sprintf("%s%d:%s", ctxKeyPrefix, gen, k))
}

// UnfenceKey strips the context-generation fence the shell adds to poller keys
// and returns the key a view originally subscribed with.
func UnfenceKey(k poller.Key) poller.Key {
	_, orig := unfenceKey(k)
	return orig
}

func unfenceKey(k poller.Key) (gen int, orig poller.Key) {
	s := string(k)
	if !strings.HasPrefix(s, ctxKeyPrefix) {
		return 0, k
	}
	rest := s[len(ctxKeyPrefix):]
	sep := strings.IndexByte(rest, ':')
	if sep <= 0 {
		return 0, k
	}
	n, err := strconv.Atoi(rest[:sep])
	if err != nil {
		return 0, k
	}
	return n, poller.Key(rest[sep+1:])
}

// Shell is the root tea.Model: top bar, crumb stack, palette, hints, toasts.
type Shell struct {
	deps  Deps
	mods  []Module
	start string
	sub   Subscriber
	stack []View

	width, height int
	frame         int

	paletteOpen  bool
	query        string
	toast        string
	toastExpires int
	toastOK      bool
	toastFail    bool
	paletteErr   string
	published    []subKey
	bell         io.Writer
	connector    Connector
	switchSeq    int
	gone         chan struct{} // closed when a context switch replaces the deps
	ctxGen       int
	inFlight     map[poller.Key]int
	sweepStart   int
	activeClient atomic.Pointer[gitlab.Client]
	celeb        celebState
	consent      *consentGate
}

// ShellOption customises NewShell.
type ShellOption func(*Shell)

// WithBell sets where the terminal bell goes; nil disables the bell. The
// default is os.Stdout.
func WithBell(w io.Writer) ShellOption { return func(s *Shell) { s.bell = w } }

// WithConnector sets how the shell connects to another context on SwitchContextMsg.
func WithConnector(c Connector) ShellOption { return func(s *Shell) { s.connector = c } }

type subKey struct {
	key      poller.Key
	interval time.Duration
}

func keysOf(jobs []poller.Job) []subKey {
	out := make([]subKey, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, subKey{j.Key, j.Interval})
	}
	return out
}

// NewShell builds a shell whose stack starts with the module named start
// (or the first module when it is unknown).
func NewShell(deps Deps, mods []Module, start string, sub Subscriber, opts ...ShellOption) *Shell {
	s := &Shell{mods: mods, sub: sub, start: start, bell: os.Stdout, gone: make(chan struct{})}
	deps.Gone, s.deps = s.gone, deps
	s.storeClient(deps.Client)
	for _, o := range opts {
		o(s)
	}
	if root := s.startModule(); root != nil {
		s.stack = []View{root.New(deps)}
		s.countScreen()
	}
	return s
}

func (s *Shell) storeClient(c gitlab.Client) {
	if c == nil {
		s.activeClient.Store(nil)
		return
	}
	s.activeClient.Store(&c)
}

// RateLimit returns the active client's rate-limit stats; safe to call from
// poller goroutines across context switches.
func (s *Shell) RateLimit() ratelimit.Stats {
	if p := s.activeClient.Load(); p != nil && *p != nil {
		return (*p).RateLimit()
	}
	return ratelimit.Stats{}
}

// startModule is the module named by start (or the first one); while no project
// is selected it skips modules that need one, so the picker can be reached.
func (s *Shell) startModule() *Module {
	root := s.namedModule(s.start)
	if root == nil && len(s.mods) > 0 {
		root = &s.mods[0]
	}
	if root != nil && root.NeedsProject && s.deps.Project == "" {
		return s.projectFreeModule()
	}
	return root
}

// namedModule is the module whose name or alias is name, or nil.
func (s *Shell) namedModule(name string) *Module {
	for i := range s.mods {
		if s.mods[i].Name == name || s.mods[i].Alias == name {
			return &s.mods[i]
		}
	}
	return nil
}

// projectFreeModule is the projects picker, else the first module that needs
// no project, else nil.
func (s *Shell) projectFreeModule() *Module {
	for i := range s.mods {
		if s.mods[i].Name == "projects" {
			return &s.mods[i]
		}
	}
	for i := range s.mods {
		if !s.mods[i].NeedsProject {
			return &s.mods[i]
		}
	}
	return nil
}

// switchProject makes project current and restarts at the start module. A
// project is only recorded as recent after the switch, never during a fetch.
func (s *Shell) switchProject(project string) tea.Cmd {
	if project == "" {
		return nil
	}
	s.deps.Project = project
	cmds := []tea.Cmd{}
	if rec, name := s.deps.Recent, s.deps.Context.Name; rec.Path != "" {
		cmds = append(cmds, func() tea.Msg {
			if err := rec.Add(name, project); err != nil {
				return ToastMsg{Text: "could not save recent projects"}
			}
			return nil
		})
	}
	if root := s.startModule(); root != nil {
		cmds = append(cmds, s.setStack([]View{root.New(s.deps)}, true))
	}
	return tea.Batch(cmds...)
}

func (s *Shell) switchContext(name string) tea.Cmd {
	if name == "" {
		return nil
	}
	if s.connector == nil {
		s.showToast("context switching unavailable", toastFail)
		return nil
	}
	s.switchSeq++
	seq, cfgPath, conn := s.switchSeq, s.deps.ConfigPath, s.connector
	s.showToast("switching to "+name+"…", toastPlain)
	return func() tea.Msg {
		if cfgPath == "" {
			return contextSwitchedMsg{seq: seq, err: fmt.Errorf("no config file")}
		}
		cfg, err := config.LoadLenient(cfgPath)
		if err != nil {
			return contextSwitchedMsg{seq: seq, err: err}
		}
		cx, err := cfg.Get(name)
		if err == nil {
			err = cx.Problem()
		}
		if err != nil {
			return contextSwitchedMsg{seq: seq, err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		defer cancel()
		deps, err := conn(ctx, cx)
		return contextSwitchedMsg{seq: seq, deps: deps, err: err}
	}
}

func (s *Shell) onContextSwitched(m contextSwitchedMsg) tea.Cmd {
	if m.seq != 0 && m.seq != s.switchSeq {
		return nil
	}
	if m.err != nil {
		s.showToast(ErrText(m.err), toastFail)
		return nil
	}
	notice := m.deps.Notice
	m.deps.Notice = ""
	m.deps.ConfigPath = s.deps.ConfigPath
	m.deps.Recent, m.deps.Telemetry = s.deps.Recent, s.deps.Telemetry
	m.deps.Clipboard = s.deps.Clipboard
	m.deps.History, m.deps.PollerSnapshot, m.deps.Downloads = s.deps.History, s.deps.PollerSnapshot, s.deps.Downloads
	s.keepLabs(&m.deps)
	close(s.gone)
	s.gone = make(chan struct{})
	m.deps.Gone = s.gone
	s.deps = m.deps
	s.ctxGen++
	clear(s.inFlight)
	s.storeClient(s.deps.Client)

	toast := "context " + s.ctxName()
	if notice != "" {
		toast += " — " + notice
	}
	s.showToast(toast, toastPlain)

	// Cancel any running subscriptions from the old context even when the new
	// context happens to share the same project path.
	if s.sub != nil {
		s.published = nil
		s.sub.Set(nil)
	}
	if root := s.startModule(); root != nil {
		return s.setStack([]View{root.New(s.deps)}, true)
	}
	return nil
}

func (s *Shell) top() View {
	if len(s.stack) == 0 {
		return nil
	}
	return s.stack[len(s.stack)-1]
}

func (s *Shell) tick() tea.Cmd {
	return tea.Tick(tickEvery, func(time.Time) tea.Msg { return TickMsg{} })
}

// Init implements tea.Model.
func (s *Shell) Init() tea.Cmd {
	cmds := []tea.Cmd{s.tick()}
	if v := s.top(); v != nil {
		s.publish()
		cmds = append(cmds, ownCmd(v, v.Init()))
	}
	return tea.Batch(cmds...)
}

func (s *Shell) isBusy() bool { return len(s.inFlight) > 0 }

func (s *Shell) publish() {
	if s.sub != nil && s.top() != nil {
		jobs := s.top().Subscriptions()
		s.published = keysOf(jobs)
		if len(s.inFlight) > 0 {
			keep := make(map[poller.Key]struct{}, len(s.published))
			for _, sk := range s.published {
				keep[sk.key] = struct{}{}
			}
			for k := range s.inFlight {
				if _, ok := keep[k]; !ok {
					delete(s.inFlight, k)
				}
			}
		}
		s.sub.Set(s.fenceJobs(jobs))
	}
}

func (s *Shell) fenceJobs(jobs []poller.Job) []poller.Job {
	if len(jobs) == 0 {
		return jobs
	}
	gen := s.ctxGen
	out := make([]poller.Job, len(jobs))
	for i, j := range jobs {
		wrapped := j
		wrapped.Key = fenceKey(gen, j.Key)
		if j.Fetch != nil {
			origFetch := j.Fetch
			wrapped.Fetch = func(ctx context.Context) (tea.Msg, bool, error) {
				msg, done, err := origFetch(ctx)
				if err != nil || msg == nil {
					return msg, done, err
				}
				return ctxPollerMsg{gen: gen, msg: msg}, done, nil
			}
		}
		out[i] = wrapped
	}
	return out
}

// republishIfChanged publishes only when the top view's (Key, Interval) set
// differs from the last published one.
func (s *Shell) republishIfChanged() {
	if s.sub == nil || s.top() == nil {
		return
	}
	if !slices.Equal(keysOf(s.top().Subscriptions()), s.published) {
		s.publish()
	}
}

// setStack replaces the stack and publishes; Init runs only for new views.
func (s *Shell) setStack(st []View, initTop bool) tea.Cmd {
	s.stack = st
	s.publish()
	var init tea.Cmd
	if initTop {
		s.countScreen()
		init = ownCmd(s.top(), s.top().Init())
	}
	if s.width == 0 && s.height == 0 {
		return init // size not known yet; the first WindowSizeMsg delivers it
	}
	return tea.Batch(init, s.forward(s.resizeMsg()))
}

// resizeMsg is the body size views get; views keep it instead of reading it in View.
func (s *Shell) resizeMsg() ResizeMsg {
	return ResizeMsg{Width: s.width, Height: max(s.height-chromeRows, 0)}
}

func (s *Shell) forward(msg tea.Msg) tea.Cmd {
	if len(s.stack) == 0 {
		return nil
	}
	return s.deliver(len(s.stack)-1, msg)
}

// deliver gives msg to the view at stack index i and returns its command,
// wrapped so the result comes back to that view.
func (s *Shell) deliver(i int, msg tea.Msg) tea.Cmd {
	nv, cmd := s.stack[i].Update(msg)
	if nv != nil {
		s.stack[i] = nv
	}
	if i == len(s.stack)-1 {
		s.republishIfChanged()
	}
	return ownCmd(s.stack[i], cmd)
}

// ownedMsg is the result of a command a view returned, tagged with that view
// so the shell can deliver it even after other views were pushed on top.
type ownedMsg struct {
	owner View
	msg   tea.Msg
}

// ownCmd wraps cmd so its result arrives as ownedMsg. tea.BatchMsg is
// unpacked and each command re-wrapped. Messages defined by Bubble Tea itself
// (quit, screen control) are passed through because the runtime handles them
// before Update; a tea.Sequence is rebuilt with each child wrapped.
func ownCmd(owner View, cmd tea.Cmd) tea.Cmd {
	if cmd == nil || owner == nil {
		return nil
	}
	return func() tea.Msg {
		msg := cmd()
		if msg == nil {
			return nil
		}
		if m, ok := msg.(tea.BatchMsg); ok {
			out := make(tea.BatchMsg, len(m))
			for i, c := range m {
				out[i] = ownCmd(owner, c)
			}
			return out
		}
		rt := reflect.TypeOf(msg)
		if rt.PkgPath() != teaPkgPath {
			return ownedMsg{owner: owner, msg: msg}
		}
		if rt.Kind() == reflect.Slice && rt.ConvertibleTo(cmdSliceType) {
			return ownSequence(owner, msg)
		}
		return msg
	}
}

// ownSequence rebuilds a tea.Sequence message with each child wrapped.
func ownSequence(owner View, msg tea.Msg) tea.Msg {
	kids, ok := reflect.ValueOf(msg).Convert(cmdSliceType).Interface().([]tea.Cmd)
	if !ok {
		return msg
	}
	out := make([]tea.Cmd, len(kids))
	for i, c := range kids {
		out[i] = ownCmd(owner, c)
	}
	seq := tea.Sequence(out...)
	if seq == nil {
		return nil
	}
	return seq()
}

var cmdSliceType = reflect.TypeOf([]tea.Cmd(nil))

var teaPkgPath = reflect.TypeOf(tea.QuitMsg{}).PkgPath()

// isShellMsg reports messages handled by the shell rather than forwarded to a view.
func isShellMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case ToastMsg, PushMsg, BackMsg, RefreshMsg, ReplaceMsg, PopMsg, RaiseMsg,
		NotifyMsg, CelebrateMsg, SwitchProjectMsg, SwitchContextMsg, tea.QuitMsg:
		return true
	}
	return false
}

// isTopOnlyShellMsg reports shell messages that navigate the stack or reset
// subscriptions; only the current top view may trigger them.
func isTopOnlyShellMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case RefreshMsg, PushMsg, PopMsg, BackMsg, ReplaceMsg:
		return true
	}
	return false
}

// isTopOwner is true when owner is top, or when owner cannot be compared.
func isTopOwner(top, owner View) bool {
	if owner == nil {
		return false
	}
	if reflect.TypeOf(owner).Kind() != reflect.Pointer {
		return true
	}
	return sameView(top, owner)
}

func sameView(a, b View) bool {
	ta := reflect.TypeOf(a)
	return ta != nil && ta == reflect.TypeOf(b) && ta.Comparable() && a == b
}

// onOwned delivers a command result to its owner if it is still stacked.
func (s *Shell) onOwned(m ownedMsg) (tea.Model, tea.Cmd) {
	if isTopOnlyShellMsg(m.msg) && !isTopOwner(s.top(), m.owner) {
		return s, nil // a buried or popped view must not navigate the stack or reset the top view's subscriptions
	}
	if isShellMsg(m.msg) {
		return s.Update(m.msg)
	}
	if m.owner == nil {
		return s, nil
	}
	if reflect.TypeOf(m.owner).Kind() != reflect.Pointer {
		// Value views have no stable identity: deliver to the top view.
		return s, s.forward(m.msg)
	}
	for i := len(s.stack) - 1; i >= 0; i-- {
		if sameView(s.stack[i], m.owner) {
			return s, s.deliver(i, m.msg)
		}
	}
	return s, nil
}

// Update implements tea.Model.
func (s *Shell) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		return s, s.forward(s.resizeMsg())
	case TickMsg:
		return s, s.onTick()
	case ToastMsg:
		s.showToast(m.Text, toastPlain)
		s.countAction(m.Action)
		return s, nil
	case NotifyMsg:
		s.onNotify(m)
		return s, nil
	case CelebrateMsg:
		return s, s.onCelebrate(m)
	case SwitchProjectMsg:
		return s, s.switchProject(m.Project)
	case SwitchContextMsg:
		return s, s.switchContext(m.Name)
	case contextSwitchedMsg:
		return s, s.onContextSwitched(m)
	case ctxPollerMsg:
		if m.gen != s.ctxGen {
			return s, nil
		}
		return s, s.forward(m.msg)
	case poller.ErrMsg:
		return s, s.onPollerErr(m)
	case poller.ActivityMsg:
		if gen, orig := unfenceKey(m.Key); gen == s.ctxGen {
			s.onActivity(orig, m.Busy)
		}
		return s, nil
	case PushMsg:
		if m.View == nil {
			return s, nil
		}
		return s, s.setStack(append(append([]View{}, s.stack...), m.View), true)
	case BackMsg:
		return s, s.onBack()
	case RefreshMsg:
		s.onRefresh()
		return s, nil
	case ReplaceMsg:
		return s, s.onReplace(m)
	case RaiseMsg:
		return s, s.raise(m.Key)
	case PopMsg:
		cmd, _ := s.popTop()
		return s, cmd
	case ownedMsg:
		return s.onOwned(m)
	case tea.KeyMsg:
		return s.key(m)
	}
	// Poller results and everything else go to the top view only.
	return s, s.forward(msg)
}

func (s *Shell) onTick() tea.Cmd {
	s.frame++
	s.armConsent()
	if s.toast != "" && s.frame >= s.toastExpires {
		s.toast = ""
	}
	return tea.Batch(s.tick(), s.forward(TickMsg{Frame: s.frame}))
}

func (s *Shell) onNotify(m NotifyMsg) {
	kind := toastFail
	if m.OK {
		kind = toastOK
	}
	s.showToast(m.Text, kind)
	if s.bell != nil {
		_, _ = io.WriteString(s.bell, "\a") // direct write: a bell is not a rendered frame
	}
}

// onPollerErr forwards a poller error unless it belongs to an older context.
func (s *Shell) onPollerErr(m poller.ErrMsg) tea.Cmd {
	gen, orig := unfenceKey(m.Key)
	if gen != s.ctxGen {
		return nil
	}
	m.Key = orig
	return s.forward(m)
}

func (s *Shell) onBack() tea.Cmd {
	if cmd, ok := s.popTop(); ok {
		return cmd
	}
	if root := s.startModule(); root != nil {
		return s.setStack([]View{root.New(s.deps)}, true)
	}
	return nil
}

func (s *Shell) onRefresh() {
	if s.sub != nil && s.top() != nil {
		s.sub.Set(nil)
		s.publish()
	}
}

func (s *Shell) onReplace(m ReplaceMsg) tea.Cmd {
	if m.View == nil {
		return nil
	}
	if len(s.stack) == 0 {
		return s.setStack([]View{m.View}, true)
	}
	next := append([]View{}, s.stack[:len(s.stack)-1]...)
	next = append(next, m.View)
	return s.setStack(next, true)
}

type toastKind int

const (
	toastPlain toastKind = iota
	toastOK
	toastFail
)

func (s *Shell) showToast(text string, kind toastKind) {
	// Toasts quote context, project and server names: one sanitiser for all.
	s.toast, s.toastExpires = textsafe.Text(text), s.frame+toastFrames
	s.toastOK, s.toastFail = kind == toastOK, kind == toastFail
}

func (s *Shell) onActivity(key poller.Key, busy bool) {
	if s.inFlight == nil {
		s.inFlight = map[poller.Key]int{}
	}
	if busy {
		if !s.isBusy() {
			s.sweepStart = s.frame
		}
		s.inFlight[key]++
		return
	}
	if n := s.inFlight[key]; n <= 1 {
		delete(s.inFlight, key)
	} else {
		s.inFlight[key] = n - 1
	}
}

// raise pops the stack down to the view subscribed to key.
func (s *Shell) raise(key poller.Key) tea.Cmd {
	orig := UnfenceKey(key)
	for i := len(s.stack) - 1; i >= 0; i-- {
		for _, j := range s.stack[i].Subscriptions() {
			if j.Key == orig {
				return s.setStack(append([]View{}, s.stack[:i+1]...), false)
			}
		}
	}
	s.showToast("not on the stack", toastPlain)
	return nil
}

// popTop removes the top view when more than one is stacked.
func (s *Shell) popTop() (tea.Cmd, bool) {
	if len(s.stack) <= 1 {
		return nil, false
	}
	return s.setStack(append([]View{}, s.stack[:len(s.stack)-1]...), false), true
}

func (s *Shell) key(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	if s.consentActive() {
		return s.consentKey(m)
	}
	if s.paletteOpen {
		return s.paletteKey(m)
	}
	if c, ok := s.top().(InputCapturer); ok && c.CapturingInput() && m.String() != "ctrl+c" {
		return s, s.forward(m)
	}
	switch m.String() {
	case "ctrl+c":
		return s, tea.Quit
	case ":":
		s.paletteOpen, s.query, s.paletteErr = true, "", ""
		return s, nil
	case "esc":
		if cmd, ok := s.popTop(); ok {
			return s, cmd
		}
		return s, s.forward(m) // root view: let it clear its own state (e.g. a filter)
	}
	return s, s.forward(m)
}

func (s *Shell) paletteKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	s.paletteErr = ""
	switch m.Type {
	case tea.KeyCtrlC, tea.KeyEsc:
		s.paletteOpen = false
	case tea.KeyBackspace:
		if r := []rune(s.query); len(r) > 0 {
			s.query = string(r[:len(r)-1])
		}
	case tea.KeyTab:
		if c := exactCommand(s.query, builtinCommands()); c != nil {
			s.query = c.Name
		} else if ms := Match(s.query, s.mods); len(ms) > 0 {
			s.query = ms[0].Name
		} else if cs := MatchCommands(s.query, builtinCommands()); len(cs) > 0 {
			s.query = cs[0].Name
		}
	case tea.KeyEnter:
		cmds := builtinCommands()
		if c := exactCommand(s.query, cmds); c != nil {
			s.paletteOpen = false
			return s, c.Run(s)
		}
		ms := Match(s.query, s.mods)
		if len(ms) == 0 {
			s.paletteErr = fmt.Sprintf("no command or module %q", s.query)
			return s, nil
		}
		if ms[0].NeedsProject && s.deps.Project == "" {
			s.paletteErr = "select a project first (:projects)"
			return s, nil
		}
		s.paletteOpen = false
		return s, s.setStack([]View{ms[0].New(s.deps)}, true)
	case tea.KeyRunes, tea.KeySpace:
		s.query += textsafe.Typed(m.Runes)
	}
	return s, nil
}

func (s *Shell) effectivePoll(st ratelimit.Stats) string {
	d := time.Duration(float64(s.deps.Context.Poll()) * ratelimit.Multiplier(st))
	return d.Round(time.Second).String()
}

func (s *Shell) stats() ratelimit.Stats { return s.RateLimit() }

func (s *Shell) topBar() string {
	st := s.stats()
	// Left side: app badge, context badge, optional [ro], host / group/name.
	// Truncation cuts from the right, so the project goes first, then [ro] and
	// the context name; the app badge is last to go.
	roPart := ""
	if !s.deps.CanWrite {
		roPart = " " + theme.Dim.Render("[ro]")
	}
	left := theme.Badge.Render(" "+app.Name+" ") + " " +
		theme.CtxBadge.Render(" "+s.ctxName()+" ") + roPart + "  " +
		renderProject(s.deps.Context.Host, s.deps.Project)

	pollStyle := theme.Dim
	if s.isBusy() {
		pollStyle = theme.StatusStyle(model.StatusRunning)
	}
	pollPart := pollStyle.Render("⟳ " + s.effectivePoll(st))

	var apiPart string
	if st.Observed && st.Limit > 0 {
		filled := min(gaugeCells, max(0, st.Remaining*gaugeCells/st.Limit))
		filledStyle := theme.OK
		if st.Remaining*2 <= st.Limit {
			filledStyle = theme.Warn
		}
		bar := filledStyle.Render(strings.Repeat("▰", filled)) + theme.Dim.Render(strings.Repeat("▱", gaugeCells-filled))
		apiPart = theme.Dim.Render("API ") + bar + fmt.Sprintf(" %d", st.Remaining) + theme.Dim.Render(fmt.Sprintf("/%d", st.Limit))
	} else {
		apiPart = theme.Dim.Render("API —")
	}
	right := pollPart + "   " + apiPart + " "
	base := right
	right = s.withDownload(right, ansi.StringWidth(left))
	downloading := right != base
	right = s.withSnow(right, base, ansi.StringWidth(left))
	if downloading {
		left = s.fitLeft(left, roPart, s.width-ansi.StringWidth(right)-1)
	}
	left = ansi.Truncate(left, max(0, s.width-ansi.StringWidth(right)-1), "")
	return textfmt.JoinLR(left, right, s.width)
}

// ctxName is the context name safe to draw: it comes from a config file the
// user may have hand-edited or received from elsewhere.
func (s *Shell) ctxName() string { return textsafe.Ident(s.deps.Context.Name) }

func renderProject(host, project string) string {
	host, project = textsafe.Ident(host), textsafe.Ident(project)
	slash := theme.Border.Render(" / ")
	if project == "" {
		if host != "" {
			return theme.Dim.Render(host) + slash + theme.Dim.Render("no project")
		}
		return theme.Dim.Render("no project")
	}
	bold := lipgloss.NewStyle().Bold(true)
	var projPart string
	if i := strings.LastIndex(project, "/"); i >= 0 {
		projPart = theme.Dim.Render(project[:i+1]) + bold.Render(project[i+1:])
	} else {
		projPart = bold.Render(project)
	}
	if host != "" {
		return theme.Dim.Render(host) + slash + projPart
	}
	return projPart
}

func renderTrail(titles []string, ellipsize bool) string {
	sep := theme.Border.Render(" › ")
	parts := make([]string, 0, len(titles)+1)
	if ellipsize {
		parts = append(parts, theme.Dim.Render("…"))
	}
	for i, t := range titles {
		if i == len(titles)-1 {
			parts = append(parts, theme.Accent.Bold(true).Render(t))
		} else {
			parts = append(parts, theme.Dim.Render(t))
		}
	}
	return " " + strings.Join(parts, sep)
}

func (s *Shell) crumb() string {
	titles := make([]string, len(s.stack))
	for i, v := range s.stack {
		titles[i] = textsafe.Text(v.Title()) // titles can carry project paths and server names
	}
	maxLeft := max(s.width/2, 1)
	start := 0
	trail := renderTrail(titles, false)
	for ansi.StringWidth(trail) > maxLeft && start < len(titles)-1 {
		start++
		trail = renderTrail(titles[start:], true)
	}
	if ansi.StringWidth(trail) > maxLeft {
		trail = ansi.Truncate(trail, maxLeft, "…")
	}

	var right string
	if v := s.top(); v != nil {
		if sum, ok := v.(Summarizer); ok {
			avail := max(s.width-ansi.StringWidth(trail)-2, 0)
			if avail > 0 {
				if r := sum.Summary(avail); r != "" {
					right = ansi.Truncate(r, avail, "") + " "
				}
			}
		}
	}
	return textfmt.JoinLR(trail, right, s.width)
}

func (s *Shell) separator() string {
	if s.width <= 0 {
		return ""
	}
	if !s.isBusy() {
		return theme.Border.Render(strings.Repeat("─", s.width))
	}
	segW := min(sweepWidth, s.width)
	phase := (s.frame - s.sweepStart) % sweepPeriod
	if phase < 0 {
		phase += sweepPeriod
	}
	maxPos := max(s.width-segW, 0)
	pos := 0
	if sweepPeriod > 1 && maxPos > 0 {
		pos = phase * maxPos / (sweepPeriod - 1)
	}
	return theme.Border.Render(strings.Repeat("─", pos)) +
		theme.Accent.Render(strings.Repeat("━", segW)) +
		theme.Border.Render(strings.Repeat("─", s.width-pos-segW))
}

// View implements tea.Model.
func (s *Shell) View() string {
	if s.tooSmall() {
		s.consentHidden()
		return fmt.Sprintf("terminal too small (min %d×%d)", minWidth, minHeight)
	}
	sep := theme.Border.Render(strings.Repeat("─", s.width))
	bodyH := s.height - chromeRows

	var body []string
	if v := s.top(); v != nil {
		body = strings.Split(v.View(s.width, bodyH), "\n")
	}
	for len(body) < bodyH {
		body = append(body, "")
	}
	body = body[:bodyH]
	if s.paletteOpen {
		for i, l := range renderPalette(s.query, s.paletteErr, s.mods, builtinCommands(), s.width) {
			if i < bodyH {
				body[i] = l
			}
		}
	}
	s.consentOverlay(body)
	for i := range body {
		body[i] = textfmt.Fit(body[i], s.width)
	}
	if s.toast != "" && bodyH > 0 {
		st := theme.Selected
		switch {
		case s.toastOK:
			st = st.Foreground(theme.ColorOK)
		case s.toastFail:
			st = st.Foreground(theme.ColorFail)
		}
		t := st.Render(" " + fitToast(s.toast, s.width-2) + " ")
		w := ansi.StringWidth(t)
		body[bodyH-1] = ansi.Truncate(body[bodyH-1], s.width-w, "") + t
		body[bodyH-1] = textfmt.Fit(body[bodyH-1], s.width)
	}

	lines := []string{s.topBar(), s.crumb(), s.separator()}
	lines = append(lines, body...)
	lines = append(lines, sep, s.hints())
	return strings.Join(lines, "\n")
}
