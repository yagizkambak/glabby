// Package form provides a typed input form component with optional dynamic variables.
package form

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/internal/frame"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const maxFormWidth = 76

// Kind identifies the value type and editor behaviour of a form Field.
type Kind int

// Supported field kinds.
const (
	KindText Kind = iota
	KindNumber
	KindBool
	KindSelect
	KindArray
)

// Field describes one typed input in a form.
type Field struct {
	Key          string
	Label        string
	Description  string
	Kind         Kind
	Value        string
	Bool         bool
	Options      []string
	ArrayDefault []any
	Required     bool
}

// VarRow holds one dynamic CI/CD variable row in a form.
type VarRow struct {
	Key   string
	Value string
	File  bool
}

// Model holds form fields, optional dynamic variables, focus state and inline validation errors.
type Model struct {
	Title       string
	Warning     string
	SubmitLabel string

	fields    []Field
	vars      []VarRow
	allowVars bool
	focus     int
	err       string
}

func cloneAnySlice(s []any) []any {
	if s == nil {
		return nil
	}
	out := make([]any, len(s))
	for i, elem := range s {
		out[i] = cloneAny(elem)
	}
	return out
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case []any:
		return cloneAnySlice(x)
	case []string:
		return slices.Clone(x)
	case map[string]any:
		if x == nil {
			return x
		}
		out := make(map[string]any, len(x))
		for k, elem := range x {
			out[k] = cloneAny(elem)
		}
		return out
	default:
		return v
	}
}

func cloneField(f Field) Field {
	f.Options = slices.Clone(f.Options)
	f.ArrayDefault = cloneAnySlice(f.ArrayDefault)
	if f.Kind == KindSelect && f.Value == "" && len(f.Options) > 0 {
		f.Value = f.Options[0]
	}
	return f
}

// New creates a form model with the given title, typed fields and optional dynamic variable rows.
func New(title string, fields []Field, allowVars bool) *Model {
	copied := make([]Field, len(fields))
	for i, f := range fields {
		copied[i] = cloneField(f)
	}
	return &Model{
		Title:       title,
		SubmitLabel: "Submit",
		fields:      copied,
		allowVars:   allowVars,
	}
}

// CapturingInput implements ui.InputCapturer; a form always captures keyboard input while open.
func (m *Model) CapturingInput() bool {
	return true
}

// FieldValue returns the current raw string value of the field with the given key.
func (m *Model) FieldValue(key string) (string, bool) {
	for _, f := range m.fields {
		if f.Key == key {
			return f.Value, true
		}
	}
	return "", false
}

// ReplaceField updates the field with the given key in place without resetting other fields or variables.
func (m *Model) ReplaceField(key string, f Field) bool {
	for i := range m.fields {
		if m.fields[i].Key == key {
			m.fields[i] = cloneField(f)
			return true
		}
	}
	return false
}

// SetFields replaces the form's typed fields while preserving dynamic variable rows and focus.
func (m *Model) SetFields(fields []Field) {
	wasSubmit := m.focus == m.submitIndex()
	varRow, varIsVal, onVar := m.focusedVar()

	copied := make([]Field, len(fields))
	for i, f := range fields {
		copied[i] = cloneField(f)
	}
	m.fields = copied
	m.err = ""

	switch {
	case onVar:
		m.focus = len(m.fields) + 2*varRow + boolInt(varIsVal)
	case wasSubmit:
		m.focus = m.submitIndex()
	case len(m.fields) > 0:
		if m.focus >= len(m.fields) {
			m.focus = len(m.fields) - 1
		}
	default:
		m.focus = 0
	}
}

func (m *Model) stopCount() int {
	return len(m.fields) + 2*len(m.vars) + 1
}

func (m *Model) submitIndex() int {
	return len(m.fields) + 2*len(m.vars)
}

func (m *Model) focusedVar() (row int, isVal bool, ok bool) {
	if m.focus < len(m.fields) || m.focus >= m.submitIndex() {
		return 0, false, false
	}
	rel := m.focus - len(m.fields)
	return rel / 2, rel%2 == 1, true
}

func (m *Model) trySubmit() bool {
	if _, _, err := m.Values(); err != nil {
		m.err = err.Error()
		return false
	}
	m.err = ""
	return true
}

// Update processes keyboard navigation, field edits, variable row controls, submit and cancel.
func (m *Model) Update(msg tea.Msg) (submitted, canceled bool) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return false, false
	}
	switch k.Type {
	case tea.KeyEsc:
		return false, true
	case tea.KeyCtrlS:
		return m.trySubmit(), false
	case tea.KeyEnter:
		return m.enter(), false
	}
	if m.control(k.Type) {
		return false, false
	}
	return m.typeKey(k), false
}

// enter submits on the submit button and otherwise moves to the next stop.
func (m *Model) enter() bool {
	if m.focus == m.submitIndex() {
		return m.trySubmit()
	}
	m.stepFocus(1)
	return false
}

// stepFocus moves focus by delta (+1 or -1) without wrapping.
func (m *Model) stepFocus(delta int) {
	if next := m.focus + delta; next >= 0 && next < m.stopCount() {
		m.focus = next
	}
}

// control handles navigation and variable-row keys; it reports whether k was one of them.
func (m *Model) control(t tea.KeyType) bool {
	switch t {
	case tea.KeyCtrlA:
		m.addVar()
	case tea.KeyCtrlD:
		m.deleteVar()
	case tea.KeyCtrlF:
		if row, _, onVar := m.focusedVar(); onVar {
			m.vars[row].File = !m.vars[row].File
		}
	case tea.KeyTab:
		m.focus = (m.focus + 1) % m.stopCount()
	case tea.KeyShiftTab:
		n := m.stopCount()
		m.focus = (m.focus - 1 + n) % n
	case tea.KeyDown:
		m.stepFocus(1)
	case tea.KeyUp:
		m.stepFocus(-1)
	default:
		return false
	}
	return true
}

func (m *Model) addVar() {
	if !m.allowVars {
		return
	}
	m.vars = append(m.vars, VarRow{})
	m.focus = len(m.fields) + 2*(len(m.vars)-1)
	m.err = ""
}

func (m *Model) deleteVar() {
	row, _, onVar := m.focusedVar()
	if !onVar {
		return
	}
	m.vars = slices.Delete(m.vars, row, row+1)
	m.err = ""
	switch {
	case row < len(m.vars):
		m.focus = len(m.fields) + 2*row
	case len(m.vars) > 0:
		m.focus = len(m.fields) + 2*(len(m.vars)-1)
	case len(m.fields) > 0:
		m.focus = len(m.fields) - 1
	default:
		m.focus = 0
	}
}

// typeKey routes an editing key to the focused stop; it reports whether the form was submitted.
func (m *Model) typeKey(k tea.KeyMsg) bool {
	switch {
	case m.focus == m.submitIndex():
		return k.Type == tea.KeySpace && m.trySubmit()
	case m.focus < len(m.fields):
		m.editField(&m.fields[m.focus], k)
	default:
		if row, isVal, onVar := m.focusedVar(); onVar {
			m.editVar(row, isVal, k)
		}
	}
	return false
}

func (m *Model) editField(f *Field, k tea.KeyMsg) {
	switch f.Kind {
	case KindBool:
		switch k.Type {
		case tea.KeySpace, tea.KeyLeft, tea.KeyRight:
			f.Bool = !f.Bool
			m.err = ""
		}
	case KindSelect:
		switch k.Type {
		case tea.KeySpace, tea.KeyRight:
			stepSelect(f, 1)
			m.err = ""
		case tea.KeyLeft:
			stepSelect(f, -1)
			m.err = ""
		}
	default:
		m.editTextField(f, k)
	}
}

func (m *Model) editTextField(f *Field, k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyBackspace:
		f.Value = dropLastRune(f.Value)
	case tea.KeyCtrlU:
		f.Value = ""
	case tea.KeySpace:
		f.Value += " "
	case tea.KeyRunes:
		f.Value += string(k.Runes)
	default:
		return
	}
	if f.Kind == KindArray {
		f.ArrayDefault = nil
	}
	m.err = ""
}

func (m *Model) editVar(row int, isVal bool, k tea.KeyMsg) {
	v := &m.vars[row]
	cell := &v.Key
	if isVal {
		cell = &v.Value
	}
	switch k.Type {
	case tea.KeyBackspace:
		*cell = dropLastRune(*cell)
	case tea.KeyCtrlU:
		*cell = ""
	case tea.KeySpace:
		if !isVal {
			return
		}
		v.Value += " "
	case tea.KeyRunes:
		m.typeVarRunes(row, isVal, string(k.Runes))
	default:
		return
	}
	m.err = ""
}

// typeVarRunes appends typed text to a variable cell; "=" typed in the key cell
// splits the text and moves focus to the value cell.
func (m *Model) typeVarRunes(row int, isVal bool, s string) {
	v := &m.vars[row]
	if isVal {
		v.Value += s
		return
	}
	before, after, hasEq := strings.Cut(s, "=")
	v.Key += before
	if hasEq {
		v.Value += after
		m.focus = len(m.fields) + 2*row + 1
	}
}

func stepSelect(f *Field, delta int) {
	n := len(f.Options)
	if n == 0 {
		return
	}
	idx := slices.Index(f.Options, f.Value)
	if idx < 0 {
		if delta >= 0 {
			f.Value = f.Options[0]
		} else {
			f.Value = f.Options[n-1]
		}
		return
	}
	f.Value = f.Options[(idx+delta+n)%n]
}

func dropLastRune(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return string(r[:len(r)-1])
}

func fieldLabel(f Field) string {
	if f.Label != "" {
		return f.Label
	}
	return f.Key
}

// Values validates the form and returns typed field values and dynamic variables.
func (m *Model) Values() (map[string]any, []model.Variable, error) {
	vals := make(map[string]any, len(m.fields))
	for _, f := range m.fields {
		v, present, err := fieldValue(f)
		if err != nil {
			return nil, nil, err
		}
		if present {
			vals[f.Key] = v
		}
	}
	vars, err := m.variables()
	if err != nil {
		return nil, nil, err
	}
	return vals, vars, nil
}

// fieldValue converts one field to its typed value; present is false when the
// field is empty and optional.
func fieldValue(f Field) (v any, present bool, err error) {
	label := fieldLabel(f)
	switch f.Kind {
	case KindBool:
		return f.Bool, true, nil
	case KindText, KindSelect:
		if f.Required && strings.TrimSpace(f.Value) == "" {
			return nil, false, requiredError(label)
		}
		return f.Value, f.Value != "", nil
	case KindNumber:
		return numberValue(f, label)
	case KindArray:
		return arrayValue(f, label)
	}
	return nil, false, nil
}

func arrayValue(f Field, label string) (any, bool, error) {
	if f.ArrayDefault != nil {
		if f.Required && len(f.ArrayDefault) == 0 {
			return nil, false, requiredError(label)
		}
		return cloneAnySlice(f.ArrayDefault), len(f.ArrayDefault) > 0, nil
	}
	items := splitItems(f.Value)
	if f.Required && len(items) == 0 {
		return nil, false, requiredError(label)
	}
	return items, len(items) > 0, nil
}

func requiredError(label string) error {
	return fmt.Errorf("%s is required", label)
}

func numberValue(f Field, label string) (any, bool, error) {
	raw := strings.TrimSpace(f.Value)
	if raw == "" {
		if f.Required {
			return nil, false, requiredError(label)
		}
		return nil, false, nil
	}
	n, err := parseNumber(raw)
	if err != nil {
		return nil, false, fmt.Errorf("%s must be a valid number", label)
	}
	return n, true, nil
}

func splitItems(value string) []string {
	var items []string
	for _, part := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			items = append(items, trimmed)
		}
	}
	return items
}

// variables validates the dynamic variable rows; fully empty rows are skipped.
func (m *Model) variables() ([]model.Variable, error) {
	var vars []model.Variable
	for _, r := range m.vars {
		k := strings.TrimSpace(r.Key)
		if k == "" && r.Value == "" {
			continue
		}
		if k == "" {
			return nil, errors.New("variable key is required when value is set")
		}
		vars = append(vars, model.Variable{Key: k, Value: r.Value, File: r.File})
	}
	return vars, nil
}

func parseNumber(raw string) (any, error) {
	if i, err := strconv.Atoi(raw); err == nil {
		return i, nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, errors.New("invalid number")
	}
	if f == math.Trunc(f) && f >= math.MinInt && f < float64(math.MaxInt) {
		return int(f), nil
	}
	return f, nil
}

// View renders the form inside a rounded border fitting within width and height.
func (m *Model) View(width, height int) string {
	if m == nil || width <= 0 || height <= 0 {
		return ""
	}
	boxW := min(width, maxFormWidth)
	if boxW < 4 || height < 3 {
		return ansi.Truncate(m.Title, boxW, "")
	}

	inner := boxW - 2
	padX := 1
	if inner < 4 {
		padX = 0
	}
	contentW := inner - 2*padX

	header := m.headerLines(contentW)
	footer := m.footerLines(contentW)
	body, focusStart, focusEnd := m.renderBody(contentW)

	// Fit header + body + footer inside height-2 inner rows.
	avail := height - 2
	if len(header)+len(footer) > avail {
		return frame.Box(compactRows(header, footer, avail), boxW, padX)
	}

	bodyBudget := avail - len(header) - len(footer)
	// Add a blank divider between sections when space permits.
	var rows []string
	rows = append(rows, header...)
	if len(header) > 0 && len(body) > 0 && bodyBudget > len(body) {
		rows = append(rows, "")
		bodyBudget--
	}
	if bodyBudget > 0 && len(body) > 0 {
		rows = append(rows, sliceAroundFocus(body, bodyBudget, focusStart, focusEnd)...)
	}
	if len(rows) > 0 && len(rows)+len(footer) < avail {
		rows = append(rows, "")
	}
	rows = append(rows, footer...)
	return frame.Box(rows, boxW, padX)
}

func (m *Model) headerLines(contentW int) []string {
	var header []string
	if m.Title != "" {
		header = append(header, theme.Key.Render(m.Title))
	}
	if m.Warning != "" {
		for _, line := range frame.Wrap("⚠ "+m.Warning, contentW) {
			header = append(header, theme.Warn.Render(line))
		}
	}
	return header
}

// footerLines holds the error (if any), then the submit button and key hints; it is never empty.
func (m *Model) footerLines(contentW int) []string {
	var footer []string
	if m.err != "" {
		for _, line := range frame.Wrap("✕ "+m.err, contentW) {
			footer = append(footer, lipgloss.NewStyle().Foreground(theme.ColorFail).Render(line))
		}
	}
	hints := "tab next · ctrl+s submit · esc cancel"
	if m.allowVars {
		hints = "tab next · ctrl+a +var · ctrl+d -var · ctrl+s submit · esc cancel"
	}
	return append(footer, m.submitButton()+"  "+theme.Dim.Render(hints))
}

func (m *Model) submitButton() string {
	label := m.SubmitLabel
	if label == "" {
		label = "Submit"
	}
	if m.focus == m.submitIndex() {
		return theme.Badge.Render(" " + label + " ")
	}
	return theme.Dim.Render("[ " + label + " ]")
}

// compactRows keeps header[0] and the footer (submit/error) on very short terminals.
func compactRows(header, footer []string, avail int) []string {
	var compact []string
	if len(header) > 0 && avail > 0 {
		compact = append(compact, header[0])
	}
	for _, line := range footer {
		if len(compact) < avail {
			compact = append(compact, line)
		}
	}
	return compact
}

func (m *Model) renderBody(contentW int) (lines []string, focusStart, focusEnd int) {
	focusStart, focusEnd = -1, -1
	labelW := m.labelWidth(contentW)

	for i, f := range m.fields {
		focused := m.focus == i
		start := len(lines)
		lines = append(lines, fieldLines(f, focused, labelW)...)
		if focused {
			focusStart, focusEnd = start, len(lines)-1
		}
	}
	if !m.allowVars {
		return lines, focusStart, focusEnd
	}

	if len(lines) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, theme.Dim.Render("Variables (ctrl+a add, ctrl+d del, ctrl+f env/file)"))
	if len(m.vars) == 0 {
		lines = append(lines, "  "+theme.Dim.Render("(none)"))
	}
	for i, v := range m.vars {
		keyFocused := m.focus == len(m.fields)+2*i
		valFocused := m.focus == len(m.fields)+2*i+1
		lines = append(lines, varLine(v, keyFocused, valFocused))
		if keyFocused || valFocused {
			focusStart, focusEnd = len(lines)-1, len(lines)-1
		}
	}
	return lines, focusStart, focusEnd
}

// labelWidth is the widest field label (plus the required mark), capped at a third of contentW.
func (m *Model) labelWidth(contentW int) int {
	labelW := 0
	for _, f := range m.fields {
		w := ansi.StringWidth(textsafe.Text(fieldLabel(f)))
		if f.Required {
			w++
		}
		labelW = max(labelW, w)
	}
	return min(labelW, max(contentW/3, 8))
}

// fieldLines renders one field: its label and control, then its description when set.
func fieldLines(f Field, focused bool, labelW int) []string {
	prefix := "  "
	if focused {
		prefix = theme.Accent.Render("▸ ")
	}
	reqMark := ""
	if f.Required {
		reqMark = theme.Warn.Render("*")
	}
	lbl := ansi.Truncate(textsafe.Text(fieldLabel(f)), max(labelW-boolInt(f.Required), 1), "…") + reqMark
	pad := strings.Repeat(" ", max(labelW-ansi.StringWidth(lbl), 0))
	lines := []string{prefix + lbl + pad + "  " + renderFieldControl(f, focused)}
	if f.Description != "" {
		lines = append(lines, "  "+theme.Dim.Render(textsafe.Text(f.Description)))
	}
	return lines
}

func varLine(v VarRow, keyFocused, valFocused bool) string {
	prefix := "  "
	if keyFocused || valFocused {
		prefix = theme.Accent.Render("▸ ")
	}
	kindTag := theme.Dim.Render("[env]")
	if v.File {
		kindTag = theme.Accent.Render("[file]")
	}
	keyCell := renderTextCell(v.Key, "KEY", keyFocused)
	valCell := renderTextCell(v.Value, "VALUE", valFocused)
	return prefix + keyCell + " = " + valCell + " " + kindTag
}

func renderFieldControl(f Field, focused bool) string {
	switch f.Kind {
	case KindBool:
		var text string
		if f.Bool {
			text = theme.OK.Render("[✓ true]")
		} else {
			text = theme.Dim.Render("[  false]")
		}
		if focused {
			return theme.Selected.Render(text)
		}
		return text
	case KindSelect:
		val := textsafe.Value(f.Value)
		if val == "" {
			val = "(none)"
		}
		if focused {
			return theme.Accent.Render("◀ ") + theme.Selected.Render(" "+val+" ") + theme.Accent.Render(" ▶")
		}
		return theme.Dim.Render("◀ ") + val + theme.Dim.Render(" ▶")
	case KindNumber:
		return renderTextCell(f.Value, "number", focused)
	case KindArray:
		return renderTextCell(f.Value, "a, b, c", focused)
	default:
		return renderTextCell(f.Value, "text", focused)
	}
}

func renderTextCell(val, placeholder string, focused bool) string {
	val = textsafe.Value(val)
	if focused {
		return theme.Selected.Render("[" + val + theme.Accent.Render("█") + "]")
	}
	if val == "" {
		return theme.Dim.Render("[" + placeholder + "]")
	}
	return "[" + val + "]"
}

func sliceAroundFocus(lines []string, budget, focusStart, focusEnd int) []string {
	if len(lines) <= budget {
		return lines
	}
	start := 0
	if focusStart >= 0 {
		if focusEnd >= budget {
			start = focusEnd - budget + 1
		}
		if focusStart < start {
			start = focusStart
		}
	}
	if start+budget > len(lines) {
		start = len(lines) - budget
	}
	if start < 0 {
		start = 0
	}
	return lines[start : start+budget]
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
