package form_test

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/form"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func typeText(m *form.Model, s string) {
	for _, r := range s {
		if r == ' ' {
			m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
		} else {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
}

func TestFormTypesAndValues(t *testing.T) {
	fields := []form.Field{
		{Key: "env", Label: "Environment", Kind: form.KindSelect, Options: []string{"dev", "staging", "prod"}, Required: true},
		{Key: "replicas", Label: "Replicas", Kind: form.KindNumber, Required: true},
		{Key: "ratio", Label: "Canary Ratio", Kind: form.KindNumber},
		{Key: "dry_run", Label: "Dry Run", Kind: form.KindBool, Bool: false},
		{Key: "targets", Label: "Targets", Kind: form.KindArray, Required: true},
		{Key: "note", Label: "Note", Kind: form.KindText, Value: "hi"},
	}

	m := form.New("New Pipeline", fields, false)

	// Field 0 (KindSelect): defaults to "dev"; right -> "staging", space -> "prod", left -> "staging".
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	m.Update(tea.KeyMsg{Type: tea.KeyLeft})

	// Tab to Field 1 (replicas): type "3" -> int(3).
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	typeText(m, "3")

	// Tab to Field 2 (ratio): type "0.25" -> float64(0.25).
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	typeText(m, "0.25")

	// Tab to Field 3 (dry_run): toggle true via space.
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeySpace})

	// Tab to Field 4 (targets): type "api, web , , worker".
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	typeText(m, "api, web , , worker")

	// Tab to Field 5 (note): backspace twice and type "release".
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	typeText(m, "release")

	// Tab to Submit button and press enter.
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	submitted, canceled := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !submitted || canceled {
		t.Fatalf("submit on Submit button: submitted=%v canceled=%v, want true/false", submitted, canceled)
	}

	vals, vars, err := m.Values()
	if err != nil {
		t.Fatalf("Values() unexpected error: %v", err)
	}
	if len(vars) != 0 {
		t.Fatalf("vars = %v, want empty", vars)
	}

	want := map[string]any{
		"env":      "staging",
		"replicas": int(3),
		"ratio":    float64(0.25),
		"dry_run":  true,
		"targets":  []string{"api", "web", "worker"},
		"note":     "release",
	}
	if !reflect.DeepEqual(vals, want) {
		t.Fatalf("Values() =\n%#v\nwant:\n%#v", vals, want)
	}
}

func press(m *form.Model, types ...tea.KeyType) {
	for _, k := range types {
		m.Update(tea.KeyMsg{Type: k})
	}
}

// wantSubmit presses ctrl+s and checks the submitted result (never canceled).
func wantSubmit(t *testing.T, m *form.Model, want bool, what string) {
	t.Helper()
	submitted, canceled := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if submitted != want || canceled {
		t.Fatalf("%s: submitted=%v canceled=%v, want %v/false", what, submitted, canceled, want)
	}
}

func wantValuesError(t *testing.T, m *form.Model, what string) {
	t.Helper()
	if _, _, err := m.Values(); err == nil {
		t.Fatalf("Values() expected error for %s", what)
	}
}

func TestFormValidationBlocksEmptyRequiredAndBadNumber(t *testing.T) {
	fields := []form.Field{
		{Key: "name", Label: "Release Name", Kind: form.KindText, Required: true},
		{Key: "count", Label: "Count", Kind: form.KindNumber, Required: true},
		{Key: "items", Label: "Items", Kind: form.KindArray, Required: true},
	}

	m := form.New("Deploy", fields, true)

	// Ctrl+S while required fields are empty must block submit and render an inline error.
	wantSubmit(t, m, false, "empty required submit")
	wantValuesError(t, m, "missing required field")
	if !strings.Contains(ansi.Strip(m.View(80, 24)), "required") {
		t.Fatalf("View should show inline validation error:\n%s", ansi.Strip(m.View(80, 24)))
	}

	// Fill name, put invalid number "not-a-num" in count, fill items.
	typeText(m, "v1.0")
	press(m, tea.KeyDown)
	typeText(m, "not-a-num")
	press(m, tea.KeyDown)
	typeText(m, "a, b")

	wantSubmit(t, m, false, "bad number submit")
	wantValuesError(t, m, "bad number")

	// Reject NaN and Inf as well.
	press(m, tea.KeyUp) // back to count
	for _, bad := range []string{"NaN", "Inf", "-Inf"} {
		press(m, tea.KeyCtrlU)
		typeText(m, bad)
		wantValuesError(t, m, strconv.Quote(bad))
	}

	// 2^63 must stay float64 instead of overflowing int(f) to math.MinInt.
	press(m, tea.KeyCtrlU)
	typeText(m, "9223372036854775808")
	vals, _, err := m.Values()
	if err != nil {
		t.Fatalf("Values() unexpected error for 2^63: %v", err)
	}
	if got, ok := vals["count"].(float64); !ok || got <= 0 {
		t.Fatalf("count for 2^63 = %#v (%T), want positive float64", vals["count"], vals["count"])
	}

	// Fix count to a valid integer.
	press(m, tea.KeyCtrlU)
	typeText(m, "42")

	// Add a variable with empty key and secret value: must fail without leaking the secret value.
	press(m, tea.KeyCtrlA, tea.KeyTab) // tab moves to value while key stays empty
	const secretVal = "super-secret-value-999"
	typeText(m, secretVal)

	wantSubmit(t, m, false, "empty var key submit")
	wantValuesError(t, m, "variable with value and empty key")
	_, _, err = m.Values()
	if strings.Contains(err.Error(), secretVal) {
		t.Fatalf("validation error leaked variable value: %v", err)
	}

	// Delete the invalid var row and submit cleanly.
	press(m, tea.KeyCtrlD)
	wantSubmit(t, m, true, "valid submit")
}

// assertViewFits renders m at several sizes including zero, narrow and short ones.
func assertViewFits(t *testing.T, m *form.Model) {
	t.Helper()
	for _, sz := range [][2]int{{0, 0}, {80, 0}, {0, 20}, {10, 5}, {40, 10}, {80, 24}} {
		out := m.View(sz[0], sz[1])
		if sz[0] == 0 || sz[1] == 0 {
			if out != "" {
				t.Errorf("View(%d, %d) = %q, want empty", sz[0], sz[1], out)
			}
			continue
		}
		lines := strings.Split(out, "\n")
		if len(lines) > sz[1] {
			t.Errorf("View(%d, %d) height=%d exceeds %d", sz[0], sz[1], len(lines), sz[1])
		}
		for i, line := range lines {
			if lw := ansi.StringWidth(line); lw > sz[0] {
				t.Errorf("View(%d, %d) line %d width=%d exceeds %d (%q)", sz[0], sz[1], i, lw, sz[0], ansi.Strip(line))
			}
		}
	}
}

func TestFormDynamicVariables(t *testing.T) {
	// When allowVars is false, ctrl+a does nothing.
	noVars := form.New("No Vars", nil, false)
	press(noVars, tea.KeyCtrlA)
	typeText(noVars, "IGNORED")
	_, vars, err := noVars.Values()
	if err != nil || len(vars) != 0 {
		t.Fatalf("allowVars=false: vars=%v err=%v, want empty/nil", vars, err)
	}

	// With allowVars=true: add 3 rows, delete the middle one, leave an empty one ignored.
	m := form.New("Play Manual Job", nil, true)

	// Row 0: FOO=bar (using tab between key and value)
	press(m, tea.KeyCtrlA)
	typeText(m, "FOO")
	press(m, tea.KeyTab)
	typeText(m, "bar")

	// Row 1: DELETE_ME=123 (will be removed via ctrl+d)
	press(m, tea.KeyCtrlA)
	typeText(m, "DELETE_ME")
	press(m, tea.KeyTab)
	typeText(m, "123")
	press(m, tea.KeyCtrlD)

	// Row 1 (new): CERT=pem-data with File=true (using '=' jump and ctrl+f)
	press(m, tea.KeyCtrlA)
	typeText(m, "CERT=pem-data")
	press(m, tea.KeyCtrlF)

	// Row 2: completely empty row (should be ignored on Values())
	press(m, tea.KeyCtrlA)

	wantSubmit(t, m, true, "submit with vars")

	_, gotVars, err := m.Values()
	if err != nil {
		t.Fatalf("Values() unexpected error: %v", err)
	}
	wantVars := []model.Variable{
		{Key: "FOO", Value: "bar", File: false},
		{Key: "CERT", Value: "pem-data", File: true},
	}
	if !reflect.DeepEqual(gotVars, wantVars) {
		t.Fatalf("vars = %#v, want %#v", gotVars, wantVars)
	}

	assertViewFits(t, m)
}

type formHostView struct {
	form      *form.Model
	leaked    []string
	submitted bool
	canceled  bool
}

func (v *formHostView) Init() tea.Cmd               { return nil }
func (v *formHostView) Title() string               { return "form-host" }
func (v *formHostView) Hints() []ui.Hint            { return nil }
func (v *formHostView) Subscriptions() []poller.Job { return nil }
func (v *formHostView) View(w, h int) string {
	if v.form == nil {
		return ""
	}
	return v.form.View(w, h)
}

func (v *formHostView) CapturingInput() bool { return v.form != nil && v.form.CapturingInput() }

func (v *formHostView) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	if v.form != nil {
		sub, can := v.form.Update(msg)
		if sub || can {
			v.submitted, v.canceled = sub, can
			v.form = nil
		}
		return v, nil
	}
	if k, ok := msg.(tea.KeyMsg); ok {
		v.leaked = append(v.leaked, k.String())
	}
	return v, nil
}

func TestFormCapturesInput(t *testing.T) {
	var _ ui.InputCapturer = (*form.Model)(nil)

	f := form.New("Run", []form.Field{
		{Key: "ref", Label: "Ref", Kind: form.KindText},
	}, true)
	if !f.CapturingInput() {
		t.Fatal("CapturingInput() = false, want true")
	}

	host := &formHostView{form: f}
	root := &formHostView{}
	mods := []ui.Module{{
		Name: "root",
		New:  func(ui.Deps) ui.View { return root },
	}}
	sh := ui.NewShell(ui.Deps{}, mods, "root", nil, ui.WithBell(nil))
	sh.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	sh.Update(ui.PushMsg{View: host})

	// Typing ':', 'j', 'k', 'q' must go into the focused text field, never trigger shell palette or leak.
	for _, r := range []rune{':', 'j', 'k', 'q'} {
		_, cmd := sh.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		if cmd != nil {
			t.Fatalf("key %q returned unexpected cmd while form open", string(r))
		}
	}
	if strings.Contains(ansi.Strip(sh.View()), " :█") {
		t.Fatal("palette opened while form was capturing input")
	}
	if len(host.leaked) != 0 || len(root.leaked) != 0 {
		t.Fatalf("keys leaked while form open: host=%v root=%v", host.leaked, root.leaked)
	}
	vals, _, err := f.Values()
	if err != nil {
		t.Fatalf("Values() unexpected error: %v", err)
	}
	if got := vals["ref"]; got != ":jkq" {
		t.Fatalf("ref = %q, want %q", got, ":jkq")
	}

	// ctrl+c must still quit the shell.
	_, quitCmd := sh.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if quitCmd == nil {
		t.Fatal("ctrl+c did not return quit command while form open")
	}
	if _, ok := quitCmd().(tea.QuitMsg); !ok {
		t.Fatalf("ctrl+c command did not produce tea.QuitMsg")
	}

	// esc cancels the form instead of popping the shell stack.
	sh.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !host.canceled || host.submitted {
		t.Fatalf("esc: submitted=%v canceled=%v, want false/true", host.submitted, host.canceled)
	}
	if !strings.Contains(ansi.Strip(sh.View()), "form-host") {
		t.Fatalf("esc popped view stack instead of canceling form:\n%s", ansi.Strip(sh.View()))
	}
}

func TestFormSetFieldsAndReplaceFieldPreserveVars(t *testing.T) {
	m := form.New("New Pipeline", []form.Field{
		{Key: "__ref__", Label: "Ref", Kind: form.KindText, Value: "main", Required: true},
	}, true)

	if got, ok := m.FieldValue("__ref__"); !ok || got != "main" {
		t.Fatalf("FieldValue(__ref__) = %q, %v", got, ok)
	}

	// Add a variable row and leave focus on its value.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	typeText(m, "DEPLOY=yes")

	// Replace fields with ref + a required spec:input; variables and focus on var value must stay intact.
	m.SetFields([]form.Field{
		{Key: "__ref__", Label: "Ref", Kind: form.KindSelect, Value: "main", Options: []string{"main", "release"}, Required: true},
		{Key: "input:env", Label: "env", Kind: form.KindText, Value: "staging", Required: true},
	})
	typeText(m, "!")

	// Replace only field 0 in-place without clobbering input:env.
	if !m.ReplaceField("__ref__", form.Field{Key: "__ref__", Label: "Ref", Kind: form.KindSelect, Value: "release", Options: []string{"main", "release"}, Required: true}) {
		t.Fatal("ReplaceField returned false")
	}

	vals, vars, err := m.Values()
	if err != nil {
		t.Fatalf("Values() err = %v", err)
	}
	if vals["__ref__"] != "release" || vals["input:env"] != "staging" {
		t.Fatalf("vals = %#v", vals)
	}
	wantVars := []model.Variable{{Key: "DEPLOY", Value: "yes!"}}
	if !reflect.DeepEqual(vars, wantVars) {
		t.Fatalf("vars = %#v, want %#v", vars, wantVars)
	}
}

func assertFormValues(t *testing.T, m *form.Model, want map[string]any, what string) {
	t.Helper()
	vals, _, err := m.Values()
	if err != nil {
		t.Fatalf("%s: Values() err = %v", what, err)
	}
	if !reflect.DeepEqual(vals, want) {
		t.Fatalf("%s: vals = %#v, want %#v", what, vals, want)
	}
}

func TestFormArrayDefaultPreservesTypesUntilEdited(t *testing.T) {
	nested := map[string]any{"k": "v"}
	raw := []any{"a", 1.0, true, nested}
	m := form.New("Inputs", []form.Field{
		{Key: "mix", Label: "Mix", Kind: form.KindArray, Value: "a, 1, true", ArrayDefault: raw, Required: true},
		{Key: "opt", Label: "Opt", Kind: form.KindArray, ArrayDefault: []any{}},
	}, false)
	raw[0] = "mutated" // New must deep-clone ArrayDefault
	nested["k"] = "mutated"

	// Non-editing key keeps ArrayDefault intact; mutating returned nested map must not affect form state.
	press(m, tea.KeyRight)
	wantNew := map[string]any{"mix": []any{"a", 1.0, true, map[string]any{"k": "v"}}}
	assertFormValues(t, m, wantNew, "untouched after New")
	gotVals, _, _ := m.Values()
	gotVals["mix"].([]any)[3].(map[string]any)["k"] = "caller-mutated"
	assertFormValues(t, m, wantNew, "after mutating returned Values")

	// Required field with empty ArrayDefault must fail validation.
	reqEmpty := form.New("Empty", []form.Field{
		{Key: "req", Label: "Req", Kind: form.KindArray, ArrayDefault: []any{}, Required: true},
	}, false)
	wantValuesError(t, reqEmpty, "required empty ArrayDefault")

	// Any editing key (ctrl+u, runes, backspace, space) clears ArrayDefault and returns []string.
	press(m, tea.KeyCtrlU)
	typeText(m, "x, y")
	assertFormValues(t, m, map[string]any{"mix": []string{"x", "y"}}, "edited via ctrl+u and runes")

	// SetFields clones ArrayDefault (including nested maps).
	setNested := map[string]any{"env": "prod"}
	setArr := []any{"b", 2.0, setNested}
	m.SetFields([]form.Field{{Key: "mix", Kind: form.KindArray, Value: "b, 2", ArrayDefault: setArr}})
	setArr[0] = "mutated"
	setNested["env"] = "mutated"
	assertFormValues(t, m, map[string]any{"mix": []any{"b", 2.0, map[string]any{"env": "prod"}}}, "after SetFields")

	// ReplaceField clones ArrayDefault (including nested slices); backspace then clears it.
	repNested := []string{"sub"}
	repArr := []any{"a", 1.0, repNested}
	if !m.ReplaceField("mix", form.Field{Key: "mix", Kind: form.KindArray, Value: "a, 1", ArrayDefault: repArr}) {
		t.Fatal("ReplaceField returned false")
	}
	repArr[0] = "mutated"
	repNested[0] = "mutated"
	assertFormValues(t, m, map[string]any{"mix": []any{"a", 1.0, []string{"sub"}}}, "after ReplaceField")

	press(m, tea.KeyBackspace)
	assertFormValues(t, m, map[string]any{"mix": []string{"a"}}, "after backspace")
}

// A pasted value goes to GitLab unchanged (a variable may hold newlines), so
// the form keeps it and only draws it safely.
func TestPasteKeptButDrawnSafe(t *testing.T) {
	m := form.New("Deploy", []form.Field{{Key: "note", Label: "Note", Kind: form.KindText}}, true)
	m.Update(uitest.Paste(uitest.HostilePaste))
	if got, _ := m.FieldValue("note"); got != uitest.HostilePaste {
		t.Fatalf("field value = %q, want the paste unchanged", got)
	}
	if out := m.View(80, 24); uitest.Dirty(out) {
		t.Fatalf("form frame carries a control sequence:\n%q", out)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(uitest.Paste(uitest.HostilePaste))
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(uitest.Paste(uitest.HostilePaste))
	if out := m.View(80, 24); uitest.Dirty(out) {
		t.Fatalf("variable row carries a control sequence:\n%q", out)
	}
}
