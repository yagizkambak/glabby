package telemetry_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

// fillStrings gives every string reachable in v a distinctive value and
// returns them all, so the test follows Deps when fields are added.
func fillStrings(v reflect.Value, path string, out *[]string) {
	switch v.Kind() {
	case reflect.String:
		if v.CanSet() {
			s := "DEPSVALUE-" + strings.ReplaceAll(path, ".", "-")
			v.SetString(s)
			*out = append(*out, s)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			fillStrings(v.Field(i), path+"."+v.Type().Field(i).Name, out)
		}
	}
}

type sinkView struct{}

func (*sinkView) Init() tea.Cmd                     { return nil }
func (*sinkView) Update(tea.Msg) (ui.View, tea.Cmd) { return nil, nil }
func (*sinkView) View(int, int) string              { return "" }
func (*sinkView) Title() string                     { return "" }
func (*sinkView) Hints() []ui.Hint                  { return nil }
func (*sinkView) Subscriptions() []poller.Job       { return nil }

type capture struct{ got []telemetry.Payload }

func (c *capture) Send(_ context.Context, p telemetry.Payload) error {
	c.got = append(c.got, p)
	return nil
}

func TestPayloadHasNoDepsValues(t *testing.T) {
	var deps ui.Deps
	var values []string
	fillStrings(reflect.ValueOf(&deps).Elem(), "Deps", &values)
	if len(values) < 8 {
		t.Fatalf("only %d Deps strings found; the reflection walk is broken", len(values))
	}
	day := time.Date(2026, 11, 27, 10, 0, 0, 0, time.Local)
	clock := &day
	store := telemetry.NewFileStore(filepath.Join(t.TempDir(), "telemetry.json"))
	c := telemetry.New(store, func() bool { return true }, func() time.Time { return *clock })
	c.SetMeta(telemetry.Meta{InstallID: "3f1c9a2e-7b4d-4e21-9c0a-5d8e1f6a2b70", Version: "0.5.0", OS: "linux", Arch: "amd64", Theme: "default"})
	c.SyncGeneration()
	deps.Telemetry = c
	mod := ui.Module{Name: "pipelines", New: func(ui.Deps) ui.View { return &sinkView{} }}
	sh := ui.NewShell(deps, []ui.Module{mod}, "pipelines", nil)
	sh.Update(ui.PushMsg{View: &sinkView{}})
	sh.Update(ui.ToastMsg{Text: "ok", Action: telemetry.ActionRetryJob})
	sh.Update(ui.ToastMsg{Text: "ok", Action: deps.Context.Host}) // a host-like name must be dropped
	next := day.AddDate(0, 0, 1)
	clock = &next
	s := &capture{}
	if err := c.Flush(t.Context(), s); err != nil || len(s.got) != 1 {
		t.Fatalf("flush: %v, sent %d", err, len(s.got))
	}
	body, err := json.Marshal(s.got[0])
	if err != nil {
		t.Fatal(err)
	}
	// A view from a package that is not an app screen is not counted at all.
	if !strings.Contains(string(body), `"retry_job":1`) || strings.Contains(string(body), "telemetry_test") {
		t.Fatalf("hooks did not count: %s", body)
	}
	for _, v := range values {
		if strings.Contains(string(body), v) {
			t.Errorf("payload contains Deps value %q: %s", v, body)
		}
	}
}
