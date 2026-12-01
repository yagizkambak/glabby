package newpipeline

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func typeStr(v ui.View, s string) ui.View {
	for _, r := range s {
		v, _ = v.Update(uitest.Key(string(r)))
	}
	return v
}

func testDeps(client gitlab.Client) ui.Deps {
	return ui.Deps{
		Client:   client,
		Context:  config.Context{Name: "work", Host: "gitlab.com"},
		Project:  "grp/proj",
		CanWrite: true,
	}
}

func TestNewPipelineLoadsRefsAndInputs(t *testing.T) {
	var gotRefProject, gotInputsProject, gotInputsRef string
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, project, _ string) ([]model.Ref, error) {
			gotRefProject = project
			return []model.Ref{
				{Name: "develop"},
				{Name: "main", Default: true},
				{Name: "v1.0.0", Tag: true},
			}, nil
		},
		PipelineInputsFn: func(_ context.Context, project, ref string) ([]model.PipelineInput, error) {
			gotInputsProject = project
			gotInputsRef = ref
			return []model.PipelineInput{
				{Name: "env", Type: model.InputString, Default: "staging", Options: []string{"dev", "staging", "prod"}, Required: true},
				{Name: "replicas", Type: model.InputNumber, Default: float64(3)},
				{Name: "dry_run", Type: model.InputBoolean, Default: true},
				{Name: "targets", Type: model.InputArray, Default: []any{"api", "web"}},
			}, nil
		},
	}

	v := New(testDeps(fake), "")
	if v.Title() != "new pipeline" {
		t.Fatalf("Title() = %q, want %q", v.Title(), "new pipeline")
	}
	if subs := v.Subscriptions(); len(subs) != 0 {
		t.Fatalf("Subscriptions() = %+v, want nil/empty", subs)
	}
	capView, ok := v.(ui.InputCapturer)
	if !ok || !capView.CapturingInput() {
		t.Fatal("newpipeline must implement ui.InputCapturer returning true")
	}

	// Init fires ListRefs (and waits for default ref before fetching inputs).
	initMsgs := uitest.Msgs(v.Init())
	if len(initMsgs) != 1 {
		t.Fatalf("Init() produced %d msgs, want 1 (refs)", len(initMsgs))
	}
	if gotRefProject != "grp/proj" {
		t.Fatalf("ListRefs project = %q, want grp/proj", gotRefProject)
	}

	// Deliver refsMsg -> picks default branch "main" and fires PipelineInputs.
	var cmd tea.Cmd
	v, cmd = v.Update(initMsgs[0])
	inputMsgs := uitest.Msgs(cmd)
	if len(inputMsgs) != 1 {
		t.Fatalf("after refsMsg expected 1 inputs cmd, got %d", len(inputMsgs))
	}
	if gotInputsProject != "grp/proj" || gotInputsRef != "main" {
		t.Fatalf("PipelineInputs(%q, %q), want (grp/proj, main)", gotInputsProject, gotInputsRef)
	}

	v, _ = v.Update(inputMsgs[0])
	out := uitest.Strip(v.View(100, 30))
	for _, want := range []string{"main", "env", "staging", "replicas", "3", "dry_run", "true", "targets", "api, web"} {
		if !strings.Contains(out, want) {
			t.Errorf("View missing %q:\n%s", want, out)
		}
	}

	// Pressing esc on the form emits ui.PopMsg{}.
	_, popCmd := v.Update(uitest.Key("esc"))
	if popCmd == nil {
		t.Fatal("esc on form returned nil cmd, want PopMsg")
	}
	if _, ok := popCmd().(ui.PopMsg); !ok {
		t.Fatalf("esc returned %#v, want ui.PopMsg", popCmd())
	}
}

func TestNewPipelineRefChangeReloadsInputs(t *testing.T) {
	var fetchedRefs []string
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return []model.Ref{
				{Name: "main", Default: true},
				{Name: "release"},
				{Name: "v2.0", Tag: true},
			}, nil
		},
		PipelineInputsFn: func(_ context.Context, _, ref string) ([]model.PipelineInput, error) {
			fetchedRefs = append(fetchedRefs, ref)
			switch ref {
			case "main":
				return []model.PipelineInput{{Name: "main_input", Type: model.InputString, Default: "m"}}, nil
			case "release":
				return []model.PipelineInput{{Name: "release_channel", Type: model.InputString, Default: "stable"}}, nil
			case "v2.0":
				return nil, nil // null / no spec:inputs degrades gracefully
			}
			return nil, nil
		},
	}

	v := New(testDeps(fake), "main")
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}
	if !strings.Contains(uitest.Strip(v.View(100, 30)), "main_input") {
		t.Fatalf("expected main_input:\n%s", uitest.Strip(v.View(100, 30)))
	}

	// Add a variable before switching refs; it must be preserved across reloads.
	v, _ = v.Update(uitest.Key("ctrl+a"))
	v = typeStr(v, "KEEP_ME=hello")
	// Move focus back to Ref (shift+tab twice: val -> key -> main_input -> ref).
	v, _ = v.Update(uitest.Key("shift+tab"))
	v, _ = v.Update(uitest.Key("shift+tab"))
	v, _ = v.Update(uitest.Key("shift+tab"))

	// Switch ref main -> release, capture cmd1 (do not deliver yet).
	var cmdRelease, cmdTag tea.Cmd
	v, cmdRelease = v.Update(uitest.Key("right"))
	releaseMsgs := uitest.Msgs(cmdRelease)
	if len(releaseMsgs) != 1 {
		t.Fatalf("expected 1 cmd on ref change to release, got %d", len(releaseMsgs))
	}

	// Immediately switch ref release -> v2.0 before release response arrives.
	v, cmdTag = v.Update(uitest.Key("right"))
	tagMsgs := uitest.Msgs(cmdTag)
	if len(tagMsgs) != 1 {
		t.Fatalf("expected 1 cmd on ref change to v2.0, got %d", len(tagMsgs))
	}

	// Deliver v2.0 response first, then stale release response second.
	v, _ = v.Update(tagMsgs[0])
	v, _ = v.Update(releaseMsgs[0])

	out := uitest.Strip(v.View(100, 30))
	if strings.Contains(out, "release_channel") {
		t.Fatalf("stale release inputs overwrote v2.0:\n%s", out)
	}
	if strings.Contains(out, "main_input") {
		t.Fatalf("old main_input still shown after v2.0 null inputs:\n%s", out)
	}
	if !strings.Contains(out, "KEEP_ME") || !strings.Contains(out, "hello") {
		t.Fatalf("variable row lost after inputs reload:\n%s", out)
	}
	wantRefs := []string{"main", "release", "v2.0"}
	if !reflect.DeepEqual(fetchedRefs, wantRefs) {
		t.Fatalf("fetchedRefs = %v, want %v", fetchedRefs, wantRefs)
	}
}

func TestNewPipelineValidatesRequiredInputs(t *testing.T) {
	created := 0
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return []model.Ref{{Name: "main", Default: true}}, nil
		},
		PipelineInputsFn: func(_ context.Context, _, _ string) ([]model.PipelineInput, error) {
			return []model.PipelineInput{
				{Name: "release_tag", Type: model.InputString, Required: true},
				{Name: "count", Type: model.InputNumber, Required: true},
			}, nil
		},
		CreatePipelineFn: func(_ context.Context, _ string, _ model.CreatePipelineRequest) (model.Pipeline, error) {
			created++
			return model.Pipeline{ID: 1, IID: 1}, nil
		},
	}

	v := New(testDeps(fake), "main")
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}

	// Submitting while required inputs are empty must stay on form with inline error and NOT open confirm or call API.
	var cmd tea.Cmd
	v, cmd = v.Update(uitest.Key("ctrl+s"))
	if cmd != nil {
		t.Fatalf("expected nil cmd on invalid submit, got %v", cmd)
	}
	out := uitest.Strip(v.View(100, 30))
	if !strings.Contains(out, "required") {
		t.Fatalf("expected inline required error in form view:\n%s", out)
	}
	if strings.Contains(out, "Run pipeline on main") {
		t.Fatalf("confirm modal should not open when validation fails:\n%s", out)
	}
	if created != 0 {
		t.Fatalf("CreatePipeline called %d times on invalid form", created)
	}
}

func TestNewPipelineCreatesAndOpensGraph(t *testing.T) {
	var gotProject string
	var gotReq model.CreatePipelineRequest
	createCalls := 0

	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return []model.Ref{{Name: "main", Default: true}, {Name: "release"}}, nil
		},
		PipelineInputsFn: func(_ context.Context, _, _ string) ([]model.PipelineInput, error) {
			return []model.PipelineInput{
				{Name: "env", Type: model.InputString, Default: "staging", Options: []string{"dev", "staging", "prod"}, Required: true},
				{Name: "replicas", Type: model.InputNumber, Default: float64(2), Required: true},
				{Name: "dry_run", Type: model.InputBoolean, Default: false},
				{Name: "targets", Type: model.InputArray, Default: []string{"api", "web"}},
			}, nil
		},
		CreatePipelineFn: func(_ context.Context, project string, req model.CreatePipelineRequest) (model.Pipeline, error) {
			createCalls++
			gotProject = project
			gotReq = req
			return model.Pipeline{ID: 500, IID: 42, Ref: req.Ref, Status: model.StatusPending}, nil
		},
	}

	v := New(testDeps(fake), "main")
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}

	// Toggle dry_run to true (tab to env, tab to replicas, tab to dry_run, space).
	v, _ = v.Update(uitest.Key("tab"))
	v, _ = v.Update(uitest.Key("tab"))
	v, _ = v.Update(uitest.Key("tab"))
	v, _ = v.Update(uitest.Key("space"))

	// Add a variable: DEPLOY_SECRET=s3cr3t
	v, _ = v.Update(uitest.Key("ctrl+a"))
	v = typeStr(v, "DEPLOY_SECRET=s3cr3t")

	// Submit form -> opens confirm modal (must NOT leak variable value in confirm dialog).
	var cmd tea.Cmd
	v, cmd = v.Update(uitest.Key("ctrl+s"))
	if cmd != nil {
		t.Fatalf("form submit should open confirm modal, not call API yet")
	}
	assertConfirmDialog(t, v)

	// Pressing esc in confirm modal cancels ONLY the confirm modal back to the form.
	v, cmd = v.Update(uitest.Key("esc"))
	if cmd != nil {
		t.Fatalf("esc in confirm modal must not pop view: %v", cmd)
	}
	if strings.Contains(uitest.Strip(v.View(100, 30)), "Run pipeline on main") {
		t.Fatalf("confirm modal stayed open after esc")
	}

	// Submit again and confirm with 'y'.
	v, _ = v.Update(uitest.Key("ctrl+s"))
	v, cmd = v.Update(uitest.Key("y"))
	if cmd == nil {
		t.Fatal("confirm y returned nil cmd")
	}

	// Double-submit while creating is in flight must be ignored.
	v, dupCmd := v.Update(uitest.Key("ctrl+s"))
	if dupCmd != nil {
		t.Fatal("double submit while creating must be ignored")
	}

	msgs := uitest.Msgs(cmd)
	if len(msgs) != 1 {
		t.Fatalf("create cmd returned %d msgs, want 1", len(msgs))
	}
	_, afterCmd := v.Update(msgs[0])
	if createCalls != 1 {
		t.Fatalf("createCalls = %d, want 1", createCalls)
	}
	if gotProject != "grp/proj" || gotReq.Ref != "main" {
		t.Fatalf("got project=%q ref=%q", gotProject, gotReq.Ref)
	}
	assertCreatedRequest(t, gotReq)
	assertCreatedMsgs(t, uitest.Msgs(afterCmd))
}

// assertConfirmDialog checks the confirm modal text and that it hides variable values.
func assertConfirmDialog(t *testing.T, v ui.View) {
	t.Helper()
	confirmView := uitest.Strip(v.View(100, 30))
	if !strings.Contains(confirmView, "Run pipeline on main (4 inputs, 1 variables)?") {
		t.Fatalf("unexpected confirm view:\n%s", confirmView)
	}
	if strings.Contains(confirmView, "s3cr3t") {
		t.Fatalf("confirm modal leaked variable value:\n%s", confirmView)
	}
}

func assertCreatedRequest(t *testing.T, gotReq model.CreatePipelineRequest) {
	t.Helper()
	wantInputs := map[string]any{
		"env":      "staging",
		"replicas": int(2),
		"dry_run":  true,
		"targets":  []string{"api", "web"},
	}
	if !reflect.DeepEqual(gotReq.Inputs, wantInputs) {
		t.Fatalf("Inputs =\n%#v\nwant:\n%#v", gotReq.Inputs, wantInputs)
	}
	wantVars := []model.Variable{{Key: "DEPLOY_SECRET", Value: "s3cr3t"}}
	if !reflect.DeepEqual(gotReq.Variables, wantVars) {
		t.Fatalf("Variables = %#v, want %#v", gotReq.Variables, wantVars)
	}
}

// assertCreatedMsgs checks the toast and the replacement graph view after creation.
func assertCreatedMsgs(t *testing.T, msgs []tea.Msg) {
	t.Helper()
	var gotToast ui.ToastMsg
	var gotReplace ui.ReplaceMsg
	for _, m := range msgs {
		switch x := m.(type) {
		case ui.ToastMsg:
			gotToast = x
		case ui.ReplaceMsg:
			gotReplace = x
		}
	}
	if gotToast.Text != "created pipeline #42" {
		t.Fatalf("toast = %q, want %q", gotToast.Text, "created pipeline #42")
	}
	if gotToast.Action != telemetry.ActionRunPipeline {
		t.Fatalf("toast action = %q, want %q", gotToast.Action, telemetry.ActionRunPipeline)
	}
	if gotReplace.View == nil || gotReplace.View.Title() != "#42" {
		t.Fatalf("ReplaceMsg view = %#v, want graph #42", gotReplace.View)
	}
}

func TestNewPipelineErrorKeepsForm(t *testing.T) {
	const secret = "top-secret-token-value"
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return []model.Ref{{Name: "main", Default: true}}, nil
		},
		PipelineInputsFn: func(_ context.Context, _, _ string) ([]model.PipelineInput, error) {
			return []model.PipelineInput{
				{Name: "note", Type: model.InputString},
			}, nil
		},
		CreatePipelineFn: func(_ context.Context, _ string, _ model.CreatePipelineRequest) (model.Pipeline, error) {
			return model.Pipeline{}, errors.New("400 Bad Request: reference not found")
		},
	}

	v := New(testDeps(fake), "main")
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}

	// Enter an input value and a variable.
	v, _ = v.Update(uitest.Key("tab"))
	v = typeStr(v, "my-release")
	v, _ = v.Update(uitest.Key("ctrl+a"))
	v = typeStr(v, "API_KEY="+secret)

	// Submit and confirm.
	v, _ = v.Update(uitest.Key("ctrl+s"))
	var cmd tea.Cmd
	v, cmd = v.Update(uitest.Key("enter"))
	createMsgs := uitest.Msgs(cmd)
	v, errCmd := v.Update(createMsgs[0])

	msgs := uitest.Msgs(errCmd)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 toast msg on error, got %#v", msgs)
	}
	toast, ok := msgs[0].(ui.ToastMsg)
	if !ok {
		t.Fatalf("got %#v, want ui.ToastMsg", msgs[0])
	}
	if !strings.Contains(toast.Text, "400 Bad Request: reference not found") {
		t.Fatalf("toast = %q", toast.Text)
	}
	if strings.Contains(toast.Text, secret) {
		t.Fatalf("error toast leaked variable value: %q", toast.Text)
	}

	// Form and entered values must remain intact after error.
	out := uitest.Strip(v.View(100, 30))
	if !strings.Contains(out, "my-release") || !strings.Contains(out, "API_KEY") {
		t.Fatalf("form lost user entries after create error:\n%s", out)
	}
}

func TestNewPipelineEmptyRefsFallbackAndBounds(t *testing.T) {
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return nil, nil
		},
		PipelineInputsFn: func(_ context.Context, _, _ string) ([]model.PipelineInput, error) {
			return nil, nil
		},
	}

	v := New(testDeps(fake), "")
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}

	// Empty refs list keeps Ref editable as text.
	v = typeStr(v, "feat/custom")
	out := uitest.Strip(v.View(100, 30))
	if !strings.Contains(out, "feat/custom") {
		t.Fatalf("expected typed ref in fallback text field:\n%s", out)
	}

	// View must stay within width and height bounds across sizes.
	for _, sz := range [][2]int{{0, 0}, {20, 6}, {60, 15}, {100, 30}} {
		rendered := v.View(sz[0], sz[1])
		if sz[0] == 0 || sz[1] == 0 {
			if rendered != "" {
				t.Errorf("View(%d, %d) = %q, want empty", sz[0], sz[1], rendered)
			}
			continue
		}
		uitest.AssertFits(t, rendered, sz[0], sz[1])
	}
}

func TestNewPipelineTextRefDebouncesInputFetches(t *testing.T) {
	var fetched []string
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return nil, nil // empty refs keeps Ref as KindText
		},
		PipelineInputsFn: func(_ context.Context, _, ref string) ([]model.PipelineInput, error) {
			fetched = append(fetched, ref)
			return []model.PipelineInput{{Name: "env", Type: model.InputString, Default: "prod"}}, nil
		},
	}

	v := New(testDeps(fake), "")
	v.(*View).debounce = time.Millisecond
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}

	// Type a multi-character ref; each keystroke schedules a debounced tick without firing PipelineInputs immediately.
	var ticks []tea.Cmd
	for _, r := range "feat/abc" {
		var cmd tea.Cmd
		v, cmd = v.Update(uitest.Key(string(r)))
		if cmd != nil {
			ticks = append(ticks, cmd)
		}
	}
	if len(fetched) != 0 {
		t.Fatalf("PipelineInputs called %d times while typing (%v), want 0", len(fetched), fetched)
	}

	// Deliver all tick messages (simulating timer expiry); only the latest seq should trigger a single fetch.
	var fetchCmds []tea.Cmd
	for _, tc := range ticks {
		for _, m := range uitest.Msgs(tc) {
			var cmd tea.Cmd
			v, cmd = v.Update(m)
			if cmd != nil {
				fetchCmds = append(fetchCmds, cmd)
			}
		}
	}
	if len(fetchCmds) != 1 {
		t.Fatalf("debounce produced %d fetch cmds, want 1", len(fetchCmds))
	}
	for _, m := range uitest.Msgs(fetchCmds[0]) {
		v, _ = v.Update(m)
	}
	want := []string{"feat/abc"}
	if !reflect.DeepEqual(fetched, want) {
		t.Fatalf("fetched = %v, want %v", fetched, want)
	}
	if !strings.Contains(uitest.Strip(v.View(100, 30)), "env") {
		t.Fatalf("expected loaded input after debounce:\n%s", uitest.Strip(v.View(100, 30)))
	}
}

func TestNewPipelineBlocksSubmitWhileLoadingInputsAndClearsStale(t *testing.T) {
	created := 0
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return []model.Ref{{Name: "main", Default: true}, {Name: "release"}}, nil
		},
		PipelineInputsFn: func(_ context.Context, _, ref string) ([]model.PipelineInput, error) {
			if ref == "main" {
				return []model.PipelineInput{{Name: "main_only_input", Type: model.InputString, Default: "x"}}, nil
			}
			return []model.PipelineInput{{Name: "release_input", Type: model.InputString, Required: true}}, nil
		},
		CreatePipelineFn: func(_ context.Context, _ string, _ model.CreatePipelineRequest) (model.Pipeline, error) {
			created++
			return model.Pipeline{ID: 1, IID: 1}, nil
		},
	}

	v := New(testDeps(fake), "main")
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}
	if !strings.Contains(uitest.Strip(v.View(100, 30)), "main_only_input") {
		t.Fatalf("setup missing main_only_input:\n%s", uitest.Strip(v.View(100, 30)))
	}

	// Switch ref from main -> release without delivering release's inputsMsg yet.
	var loadCmd tea.Cmd
	v, loadCmd = v.Update(uitest.Key("right"))
	if loadCmd == nil {
		t.Fatal("expected fetchInputs cmd on KindSelect ref change")
	}

	// Stale input from main must already be cleared from the form.
	if strings.Contains(uitest.Strip(v.View(100, 30)), "main_only_input") {
		t.Fatalf("stale main_only_input still rendered while loading release inputs:\n%s", uitest.Strip(v.View(100, 30)))
	}

	// Attempting to submit while loadingInputs is true must be blocked with a toast and never open confirm modal.
	var submitCmd tea.Cmd
	v, submitCmd = v.Update(uitest.Key("ctrl+s"))
	msgs := uitest.Msgs(submitCmd)
	if len(msgs) != 1 {
		t.Fatalf("submit while loading produced %#v, want 1 ToastMsg", msgs)
	}
	toastMsg, ok := msgs[0].(ui.ToastMsg)
	if !ok || toastMsg.Text != "loading spec:inputs…" {
		t.Fatalf("toast = %#v, want loading spec:inputs…", msgs[0])
	}
	if strings.Contains(uitest.Strip(v.View(100, 30)), "Run pipeline on release") {
		t.Fatalf("confirm modal must not open while inputs are loading")
	}
	if created != 0 {
		t.Fatalf("CreatePipeline called %d times while loading", created)
	}

	// Once release's inputs arrive, release_input is rendered and required validation applies.
	for _, m := range uitest.Msgs(loadCmd) {
		v, _ = v.Update(m)
	}
	if !strings.Contains(uitest.Strip(v.View(100, 30)), "release_input") {
		t.Fatalf("release_input missing after load:\n%s", uitest.Strip(v.View(100, 30)))
	}
}

func TestNewPipelineWidthsShortAndTheme(t *testing.T) {
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return []model.Ref{{Name: "main", Default: true}, {Name: "release"}}, nil
		},
		PipelineInputsFn: func(_ context.Context, _, _ string) ([]model.PipelineInput, error) {
			return []model.PipelineInput{
				{Name: "env", Type: model.InputString, Default: "staging", Options: []string{"dev", "staging", "prod"}, Required: true},
				{Name: "replicas", Type: model.InputNumber, Default: float64(3)},
				{Name: "dry_run", Type: model.InputBoolean, Default: true},
			}, nil
		},
	}

	v := New(testDeps(fake), "main")
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}

	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		out := v.View(w, 30)
		uitest.AssertFits(t, out, w, 30)
		plain := uitest.Strip(out)
		if !strings.Contains(plain, "main") || !strings.Contains(plain, "env") {
			t.Fatalf("width %d missing form fields:\n%s", w, plain)
		}
		uitest.AssertFits(t, v.View(w, 5), w, 5)
	})

	uitest.AssertFits(t, v.View(80, 4), 80, 4)

	t.Cleanup(func() { _ = theme.Apply("") })
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	themed := v.View(118, 30)
	uitest.AssertFits(t, themed, 118, 30)
	if !strings.Contains(uitest.Strip(themed), "env") {
		t.Fatalf("tech-innovation render missing fields:\n%s", uitest.Strip(themed))
	}
}

// Refs, defaults and options are values that go back to the API: they must
// reach CreatePipeline untouched, while the form draws them sanitised.
func TestNewPipelineRawValuesRoundTripAndRenderSafe(t *testing.T) {
	var gotReq model.CreatePipelineRequest
	const ref = "feat\u00adx"
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return []model.Ref{{Name: ref, Default: true}}, nil
		},
		PipelineInputsFn: func(_ context.Context, _, _ string) ([]model.PipelineInput, error) {
			return []model.PipelineInput{
				{Name: "multi", Type: model.InputString, Default: "line1\nline2"},
				{Name: "pick", Type: model.InputString, Default: "x\u200cy", Options: []string{"x\u200cy", "z"}},
				{Name: "evil", Type: model.InputString, Default: "\x1b]52;c;aGk=\x07\x1b[2Jvisible"},
			}, nil
		},
		CreatePipelineFn: func(_ context.Context, _ string, req model.CreatePipelineRequest) (model.Pipeline, error) {
			gotReq = req
			return model.Pipeline{ID: 1, IID: 1}, nil
		},
	}
	v := New(testDeps(fake), ref)
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}
	form := v.View(100, 30)
	confirm := ""
	v, _ = v.Update(uitest.Key("ctrl+s"))
	confirm = v.View(100, 30)
	for name, out := range map[string]string{"form": form, "confirm": confirm} {
		for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J", "\u00ad", "\u200c"} {
			if strings.Contains(out, bad) {
				t.Fatalf("%s render contains %q:\n%q", name, bad, out)
			}
		}
	}
	// A ref that differs from its sanitised form is shown escaped, so it
	// cannot pass for another ref (a hostile answer).
	if !strings.Contains(uitest.Strip(confirm), `"feat\u00adx"`) {
		t.Fatalf("confirm does not show the escaped ref:\n%s", uitest.Strip(confirm))
	}
	if !strings.Contains(uitest.Strip(form), "visible") {
		t.Fatalf("visible default text missing:\n%s", uitest.Strip(form))
	}
	_, cmd := v.Update(uitest.Key("y"))
	for _, m := range uitest.Msgs(cmd) {
		_, _ = v.Update(m)
	}
	if gotReq.Ref != ref {
		t.Fatalf("Ref = %q, want %q", gotReq.Ref, ref)
	}
	if gotReq.Inputs["multi"] != "line1\nline2" || gotReq.Inputs["pick"] != "x\u200cy" {
		t.Fatalf("Inputs = %#v", gotReq.Inputs)
	}
}

func runArrayDefaultPipeline(t *testing.T, edit func(ui.View) ui.View) any {
	t.Helper()
	var gotReq model.CreatePipelineRequest
	fake := &gitlabtest.Fake{
		ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
			return []model.Ref{{Name: "main", Default: true}}, nil
		},
		PipelineInputsFn: func(_ context.Context, _, _ string) ([]model.PipelineInput, error) {
			return []model.PipelineInput{
				{Name: "mix", Type: model.InputArray, Default: []any{"a", 1.0, true}},
			}, nil
		},
		CreatePipelineFn: func(_ context.Context, _ string, req model.CreatePipelineRequest) (model.Pipeline, error) {
			gotReq = req
			return model.Pipeline{ID: 1, IID: 1}, nil
		},
	}

	v := New(testDeps(fake), "main")
	for _, m := range uitest.Msgs(v.Init()) {
		v, _ = v.Update(m)
	}
	if edit != nil {
		v = edit(v)
	}
	v, _ = v.Update(uitest.Key("ctrl+s"))
	_, cmd := v.Update(uitest.Key("y"))
	for _, m := range uitest.Msgs(cmd) {
		_, _ = v.Update(m)
	}
	return gotReq.Inputs["mix"]
}

func TestNewPipelineArrayInputPreservesElementTypesUntilEdited(t *testing.T) {
	untouched := runArrayDefaultPipeline(t, nil)
	wantUntouched := []any{"a", 1.0, true}
	if !reflect.DeepEqual(untouched, wantUntouched) {
		t.Fatalf("untouched mix = %#v (%T), want %#v", untouched, untouched, wantUntouched)
	}

	edited := runArrayDefaultPipeline(t, func(v ui.View) ui.View {
		v, _ = v.Update(uitest.Key("tab"))
		v, _ = v.Update(uitest.Key("ctrl+u"))
		return typeStr(v, "x, y")
	})
	wantEdited := []string{"x", "y"}
	if !reflect.DeepEqual(edited, wantEdited) {
		t.Fatalf("edited mix = %#v (%T), want %#v", edited, edited, wantEdited)
	}
}

// Refs with a zero-width space or a trailing joiner are shown escaped in the
// confirm, so they cannot pass for the clean ref (audit finding 4).
func TestNewPipelineConfirmEscapesHiddenRefCharacters(t *testing.T) {
	for ref, want := range map[string]string{"ma\u200bin": `"ma\u200bin"`, "main\u200d": `"main\u200d"`, "main": "on main (0"} {
		fake := &gitlabtest.Fake{
			ListRefsFn: func(_ context.Context, _, _ string) ([]model.Ref, error) {
				return []model.Ref{{Name: ref, Default: true}}, nil
			},
			PipelineInputsFn: func(_ context.Context, _, _ string) ([]model.PipelineInput, error) { return nil, nil },
		}
		v := New(testDeps(fake), ref)
		for _, m := range uitest.Msgs(v.Init()) {
			v, _ = v.Update(m)
		}
		v, _ = v.Update(uitest.Key("ctrl+s"))
		raw := v.View(100, 30)
		if out := uitest.Strip(raw); !strings.Contains(out, want) || strings.ContainsAny(raw, "\u200b\u200d") {
			t.Errorf("ref %q: want %s in confirm:\n%s", ref, want, out)
		}
	}
}
