// Package newpipeline is the form screen for triggering a new GitLab pipeline
// with selectable refs, typed spec:inputs and dynamic CI/CD variables.
package newpipeline

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/form"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/pipeline"
)

const (
	refFieldKey      = "__ref__"
	inputKeyPrefix   = "input:"
	requestTimeout   = 30 * time.Second
	refDebounceDelay = 350 * time.Millisecond
)

type refsMsg struct {
	refs []model.Ref
	err  error
}

type inputsTickMsg struct {
	seq int
	ref string
}

type inputsMsg struct {
	seq    int
	ref    string
	inputs []model.PipelineInput
	err    error
}

type createdMsg struct {
	pipeline model.Pipeline
	err      error
}

// View is the new-pipeline form screen.
type View struct {
	deps     ui.Deps
	debounce time.Duration

	form     *form.Model
	confirm  *modal.Confirm
	pending  *model.CreatePipelineRequest
	creating bool

	ref             string
	refs            []string
	loadingRefs     bool
	inputs          []model.PipelineInput
	loadingInputs   bool
	inputsRequested bool
	inputsSeq       int
	frame           int
}

// New creates the new-pipeline form view, optionally seeded with defaultRef.
func New(d ui.Deps, defaultRef string) ui.View {
	ref := strings.TrimSpace(defaultRef)
	f := form.New("New pipeline", []form.Field{{
		Key:      refFieldKey,
		Label:    "Ref",
		Kind:     form.KindText,
		Value:    ref,
		Required: true,
	}}, true)
	f.SubmitLabel = "Run pipeline"
	return &View{
		deps:     d,
		debounce: refDebounceDelay,
		form:     f,
		ref:      ref,
	}
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
)

// Title is the crumb label.
func (v *View) Title() string { return "new pipeline" }

// CapturingInput always returns true so form and modal keys never leak to the shell.
func (v *View) CapturingInput() bool { return true }

// Subscriptions returns nil: refs and spec:inputs are one-off commands, never polled.
func (v *View) Subscriptions() []poller.Job { return nil }

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	if v.confirm != nil {
		return []ui.Hint{
			{Key: "y/enter", Label: "confirm"},
			{Key: "n/esc", Label: "cancel"},
		}
	}
	return []ui.Hint{
		{Key: "tab", Label: "next"},
		{Key: "←/→", Label: "select"},
		{Key: "ctrl+a", Label: "+var"},
		{Key: "ctrl+d", Label: "-var"},
		{Key: "ctrl+s", Label: "run"},
		{Key: "esc", Label: "cancel"},
	}
}

// Init fires one-off fetches for refs and (when defaultRef is set) spec:inputs.
func (v *View) Init() tea.Cmd {
	if v.deps.Client == nil {
		return nil
	}
	v.loadingRefs = true
	cmds := []tea.Cmd{v.fetchRefs()}
	if v.ref != "" {
		v.inputsRequested = true
		v.inputsSeq++
		v.loadingInputs = true
		cmds = append(cmds, v.fetchInputs(v.ref, v.inputsSeq))
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return tea.Batch(cmds...)
}

func (v *View) fetchRefs() tea.Cmd {
	client, project := v.deps.Client, v.deps.Project
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		refs, err := client.ListRefs(ctx, project, "")
		return refsMsg{refs: refs, err: err}
	}
}

func (v *View) fetchInputs(ref string, seq int) tea.Cmd {
	client, project := v.deps.Client, v.deps.Project
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		inputs, err := client.PipelineInputs(ctx, project, ref)
		return inputsMsg{seq: seq, ref: ref, inputs: inputs, err: err}
	}
}

func (v *View) createPipeline(req model.CreatePipelineRequest) tea.Cmd {
	client, project := v.deps.Client, v.deps.Project
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		p, err := client.CreatePipeline(ctx, project, req)
		return createdMsg{pipeline: p, err: err}
	}
}

func (v *View) currentRef() string {
	val, _ := v.form.FieldValue(refFieldKey)
	return val
}

func (v *View) refField(current string) form.Field {
	if len(v.refs) == 0 {
		return form.Field{
			Key:      refFieldKey,
			Label:    "Ref",
			Kind:     form.KindText,
			Value:    current,
			Required: true,
		}
	}
	opts := slices.Clone(v.refs)
	if current != "" && !slices.Contains(opts, current) {
		opts = append([]string{current}, opts...)
	}
	return form.Field{
		Key:      refFieldKey,
		Label:    "Ref",
		Kind:     form.KindSelect,
		Value:    current,
		Options:  opts,
		Required: true,
	}
}

func (v *View) rebuildFields() {
	cur := strings.TrimSpace(v.currentRef())
	fields := make([]form.Field, 0, 1+len(v.inputs))
	fields = append(fields, v.refField(cur))
	for _, in := range v.inputs {
		fields = append(fields, inputToField(in))
	}
	v.form.SetFields(fields)
}

// Update handles refs/inputs responses, form edits, confirmation modal and pipeline creation.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case ui.TickMsg:
		v.frame = m.Frame
	case refsMsg:
		return v, v.onRefs(m)
	case inputsTickMsg:
		return v, v.onInputsTick(m)
	case inputsMsg:
		return v, v.onInputs(m)
	case createdMsg:
		return v.onCreated(m)
	case tea.KeyMsg:
		return v, v.handleKey(m)
	}
	return v, nil
}

func (v *View) onRefs(m refsMsg) tea.Cmd {
	v.loadingRefs = false
	if m.err != nil {
		return ui.Toast("could not load refs: " + ui.ErrText(m.err))
	}
	names, defName := extractRefs(m.refs)
	v.refs = names

	cur := strings.TrimSpace(v.currentRef())
	if cur == "" && defName != "" {
		cur = defName
		v.ref = cur
	}
	v.form.ReplaceField(refFieldKey, v.refField(cur))
	if cur != "" && !v.inputsRequested && v.deps.Client != nil {
		v.inputsRequested = true
		v.inputsSeq++
		v.loadingInputs = true
		return v.fetchInputs(cur, v.inputsSeq)
	}
	return nil
}

func (v *View) onInputsTick(m inputsTickMsg) tea.Cmd {
	if m.seq != v.inputsSeq || m.ref != strings.TrimSpace(v.currentRef()) || v.deps.Client == nil {
		return nil
	}
	return v.fetchInputs(m.ref, m.seq)
}

func (v *View) onInputs(m inputsMsg) tea.Cmd {
	if m.seq != v.inputsSeq || m.ref != strings.TrimSpace(v.currentRef()) {
		return nil
	}
	v.loadingInputs = false
	if m.err != nil {
		v.inputs = nil
		v.rebuildFields()
		return ui.Toast("could not load inputs: " + ui.ErrText(m.err))
	}
	v.inputs = m.inputs
	v.rebuildFields()
	return nil
}

func (v *View) onCreated(m createdMsg) (ui.View, tea.Cmd) {
	v.creating = false
	if m.err != nil {
		return v, ui.Toast(ui.ErrText(m.err))
	}
	gv := pipeline.New(v.deps, v.deps.Project, m.pipeline.IID)
	return v, tea.Batch(
		ui.ActionToast(fmt.Sprintf("created pipeline #%d", m.pipeline.IID), telemetry.ActionRunPipeline),
		func() tea.Msg { return ui.ReplaceMsg{View: gv} },
	)
}

func (v *View) handleKey(m tea.KeyMsg) tea.Cmd {
	if v.creating {
		return nil
	}
	if v.confirm != nil {
		return v.handleConfirmKey(m)
	}

	prevRef := strings.TrimSpace(v.currentRef())
	submitted, canceled := v.form.Update(m)
	if canceled {
		return func() tea.Msg { return ui.PopMsg{} }
	}
	if newRef := strings.TrimSpace(v.currentRef()); newRef != prevRef {
		return v.refChanged(newRef)
	}
	if submitted {
		return v.openConfirm()
	}
	return nil
}

func (v *View) handleConfirmKey(m tea.KeyMsg) tea.Cmd {
	switch v.confirm.Update(m) {
	case modal.Confirmed:
		req := v.pending
		v.confirm, v.pending = nil, nil
		if req == nil || v.deps.Client == nil {
			return nil
		}
		v.creating = true
		return v.createPipeline(*req)
	case modal.Canceled:
		v.confirm, v.pending = nil, nil
	}
	return nil
}

// refChanged reloads spec:inputs for the edited ref: at once when refs are
// known (a select), debounced when the user types it.
func (v *View) refChanged(newRef string) tea.Cmd {
	v.ref = newRef
	v.inputsSeq++
	v.inputs = nil
	v.rebuildFields()
	if newRef == "" {
		v.loadingInputs = false
		return nil
	}
	if v.deps.Client == nil {
		return nil
	}
	v.inputsRequested = true
	v.loadingInputs = true
	if len(v.refs) > 0 {
		return v.fetchInputs(newRef, v.inputsSeq)
	}
	seq := v.inputsSeq
	return tea.Tick(v.debounce, func(time.Time) tea.Msg {
		return inputsTickMsg{seq: seq, ref: newRef}
	})
}

func (v *View) openConfirm() tea.Cmd {
	if v.loadingInputs {
		return ui.Toast("loading spec:inputs…")
	}
	vals, vars, err := v.form.Values()
	if err != nil {
		return nil
	}
	ref, _ := vals[refFieldKey].(string)
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	inputs := extractInputs(v.inputs, vals)
	v.pending = &model.CreatePipelineRequest{
		Ref:       ref,
		Variables: vars,
		Inputs:    inputs,
	}
	body := fmt.Sprintf("Run pipeline on %s (%d inputs, %d variables)?", textsafe.Value(ref), len(inputs), len(vars))
	v.confirm = modal.NewConfirm("Run pipeline", body)
	return nil
}

// View renders the form or active confirmation modal fitting within width and height.
func (v *View) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	var out string
	if v.confirm != nil {
		out = v.confirm.View(width)
	} else {
		var prefix []string
		if status := v.statusLine(); status != "" && height > 4 {
			prefix = append(prefix, ansi.Truncate(status, width, "…"))
		}
		formH := max(height-len(prefix), 1)
		formView := v.form.View(width, formH)
		if len(prefix) > 0 {
			out = strings.Join(append(prefix, formView), "\n")
		} else {
			out = formView
		}
	}
	lines := strings.Split(out, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i, l := range lines {
		if ansi.StringWidth(l) > width {
			lines[i] = ansi.Truncate(l, width, "")
		}
	}
	return strings.Join(lines, "\n")
}

func (v *View) statusLine() string {
	spin := theme.StatusStyle(model.StatusRunning).Render(theme.StatusIcon(model.StatusRunning, v.frame))
	switch {
	case v.creating:
		return spin + " " + theme.Dim.Render("creating pipeline…")
	case v.loadingRefs && v.loadingInputs:
		return spin + " " + theme.Dim.Render("loading refs and spec:inputs…")
	case v.loadingRefs:
		return spin + " " + theme.Dim.Render("loading refs…")
	case v.loadingInputs:
		return spin + " " + theme.Dim.Render("loading spec:inputs…")
	default:
		return ""
	}
}

func extractRefs(refs []model.Ref) (names []string, defaultName string) {
	seen := make(map[string]bool, len(refs))
	for _, r := range refs {
		if r.Name == "" {
			continue
		}
		if r.Default && defaultName == "" {
			defaultName = r.Name
		}
		if !seen[r.Name] {
			seen[r.Name] = true
			names = append(names, r.Name)
		}
	}
	if defaultName == "" && len(names) > 0 {
		defaultName = names[0]
	}
	return names, defaultName
}

func inputToField(in model.PipelineInput) form.Field {
	f := form.Field{
		Key:         inputKeyPrefix + in.Name,
		Label:       in.Name,
		Description: in.Description,
		Required:    in.Required,
	}
	switch in.Type {
	case model.InputBoolean:
		f.Kind = form.KindBool
		f.Bool = defaultBool(in.Default)
	case model.InputNumber:
		f.Kind = form.KindNumber
		f.Value = defaultNumber(in.Default)
	case model.InputArray:
		f.Kind = form.KindArray
		f.Value = defaultArray(in.Default)
		if raw, ok := in.Default.([]any); ok {
			f.ArrayDefault = slices.Clone(raw)
		}
	default:
		if len(in.Options) > 0 {
			f.Kind = form.KindSelect
			f.Options = in.Options
			f.Value = defaultString(in.Default)
		} else {
			f.Kind = form.KindText
			f.Value = defaultString(in.Default)
		}
	}
	return f
}

func extractInputs(defs []model.PipelineInput, vals map[string]any) map[string]any {
	if len(defs) == 0 {
		return nil
	}
	out := make(map[string]any, len(defs))
	for _, in := range defs {
		if val, ok := vals[inputKeyPrefix+in.Name]; ok {
			out[in.Name] = val
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func defaultString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func defaultNumber(v any) string {
	if v == nil {
		return ""
	}
	switch n := v.(type) {
	case int:
		return strconv.Itoa(n)
	case int64:
		return strconv.FormatInt(n, 10)
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	case string:
		return n
	default:
		return fmt.Sprint(v)
	}
}

func defaultBool(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return strings.EqualFold(strings.TrimSpace(b), "true")
	default:
		return false
	}
}

func defaultArray(v any) string {
	switch a := v.(type) {
	case nil:
		return ""
	case []string:
		return strings.Join(a, ", ")
	case []any:
		parts := make([]string, 0, len(a))
		for _, elem := range a {
			parts = append(parts, fmt.Sprint(elem))
		}
		return strings.Join(parts, ", ")
	case string:
		return a
	default:
		return fmt.Sprint(v)
	}
}
