package schedules

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

var fixedNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func fixtures() []model.Schedule {
	return []model.Schedule{
		{
			ID: 401, Description: "Nightly build", Cron: "0 3 * * *", CronTZ: "Europe/Istanbul", Ref: "main", Active: true,
			NextRunAt: fixedNow.Add(15*time.Hour + 11*time.Minute + 30*time.Second), Owner: "aylin",
			Last:         &model.Pipeline{ID: 3000000664, IID: 132, Status: model.StatusSuccess, CreatedAt: fixedNow.Add(-9 * time.Hour)},
			VariableKeys: []string{"DEPLOY_ENV", "API_SECRET"},
			History:      []model.Status{model.StatusFailed, model.StatusSuccess, model.StatusSuccess},
		},
		{
			ID: 402, Description: "Weekly cleanup", Cron: "0 6 * * 1", CronTZ: "UTC", Ref: "main", Active: false, Owner: "alice",
		},
		{
			ID: 403, Description: "Poll upstream", Cron: "*/30 * * * *", CronTZ: "UTC", Ref: "develop", Active: true,
			NextRunAt: fixedNow.Add(-5 * time.Second), Owner: "bob",
		},
	}
}

func newTestView(canWrite bool, fake *gitlabtest.Fake) *View {
	d := ui.Deps{Client: fake, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p", CanWrite: canWrite}
	return newView(d, func() time.Time { return fixedNow })
}

func loaded(v *View, items []model.Schedule) *View {
	v.Update(loadedMsg{Key: v.key(), Items: items})
	return v
}

func key(s string) tea.KeyMsg {
	if s == " " {
		return uitest.Key("space")
	}
	return uitest.Key(s)
}

// run executes cmd and flattens batches, returning every produced message.
func run(cmd tea.Cmd) []tea.Msg { return uitest.Msgs(cmd) }

func toasts(msgs []tea.Msg) []string {
	var out []string
	for _, m := range msgs {
		if t, ok := m.(ui.ToastMsg); ok {
			out = append(out, t.Text)
		}
	}
	return out
}

func TestSchedulesCountdown(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{15*time.Hour + 11*time.Minute + 20*time.Second, "in 15h 11m"},
		{4*time.Minute + 12*time.Second, "in 4m 12s"},
		{50 * time.Hour, "in 2d 2h"},
		{0, "starting…"},
		{500 * time.Millisecond, "starting…"},
		{-time.Minute, "starting…"},
	}
	for _, tt := range tests {
		if got := countdown(fixedNow.Add(tt.d), fixedNow); got != tt.want {
			t.Fatalf("countdown(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
	if got := countdown(time.Time{}, fixedNow); got != "—" {
		t.Fatalf("zero next = %q", got)
	}

	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	v := loaded(newTestView(true, &gitlabtest.Fake{}), fixtures())
	if raw := v.View(118, 24); !strings.Contains(raw, lipgloss.NewStyle().Foreground(theme.ColorRunning).Render("starting…")) {
		t.Fatalf("starting… not in Running colour:\n%s", raw)
	}
	out := uitest.Strip(v.View(118, 24))
	if !strings.Contains(out, "in 15h 11m") {
		t.Fatalf("list missing countdown:\n%s", out)
	}
	if !strings.Contains(out, "starting…") {
		t.Fatalf("passed schedule should read starting…:\n%s", out)
	}
	// The countdown follows the injected clock on the next tick.
	now := fixedNow
	v.now = func() time.Time { return now }
	now = fixedNow.Add(11 * time.Minute)
	v.Update(ui.TickMsg{Frame: 1})
	if out := uitest.Strip(v.View(118, 24)); !strings.Contains(out, "in 15h 0m") {
		t.Fatalf("countdown did not advance:\n%s", out)
	}
}

func TestSchedulesDetailCountdownMatchesRow(t *testing.T) {
	items := fixtures()
	items[0].NextRunAt = fixedNow.Add(300 * time.Millisecond)
	v := loaded(newTestView(true, &gitlabtest.Fake{}), items)
	out := uitest.Strip(v.View(118, 24))
	if !strings.Contains(out, "next starting…") {
		t.Fatalf("detail box should say starting…:\n%s", out)
	}
}

func TestSchedulesInactiveDim(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	v := loaded(newTestView(true, &gitlabtest.Fake{}), fixtures())
	out := v.View(118, 24)
	var line string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "Weekly cleanup") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("inactive row missing:\n%s", uitest.Strip(out))
	}
	if !strings.Contains(line, theme.Dim.Render("Weekly cleanup")) {
		t.Fatalf("description not Dim: %q", line)
	}
	if !strings.Contains(line, theme.Dim.Render("— inactive")) {
		t.Fatalf("next run not Dim: %q", line)
	}
	if !strings.Contains(uitest.Strip(line), "○") {
		t.Fatalf("inactive dot missing: %q", uitest.Strip(line))
	}
	// Selecting the inactive row shows the hint in the detail box.
	v.Update(key("j"))
	if d := uitest.Strip(v.View(118, 24)); !strings.Contains(d, "inactive: space turns it back on") {
		t.Fatalf("detail missing inactive hint:\n%s", d)
	}
}

func TestSchedulesRunNowConfirm(t *testing.T) {
	var played []int
	var proj string
	fake := &gitlabtest.Fake{PlayScheduleFn: func(_ context.Context, p string, id int) error {
		proj = p
		played = append(played, id)
		return nil
	}}
	v := loaded(newTestView(true, fake), fixtures())

	v.Update(key("R"))
	if !v.pending.Active() || !v.CapturingInput() {
		t.Fatal("R must open a confirm modal")
	}
	if got := uitest.Strip(v.View(100, 24)); !strings.Contains(got, "Nightly build") {
		t.Fatalf("modal does not name the schedule:\n%s", got)
	}
	if len(fake.CallNames()) != 0 {
		t.Fatalf("API called before confirming: %v", fake.CallNames())
	}

	// Cancel: nothing is called.
	v.Update(key("n"))
	if v.pending.Active() || len(played) != 0 {
		t.Fatal("cancel must close the modal without calling")
	}

	v.Update(key("R"))
	_, cmd := v.Update(key("y"))
	msgs := run(cmd)
	if !slices.Equal(played, []int{401}) || proj != "g/p" {
		t.Fatalf("PlaySchedule calls = %v (project %q)", played, proj)
	}
	if got := toasts(msgs); len(got) != 1 || !strings.Contains(got[0], "started schedule") {
		t.Fatalf("toasts = %v", got)
	}
	hasRefresh := false
	for _, m := range msgs {
		_, ok := m.(ui.RefreshMsg)
		hasRefresh = hasRefresh || ok
	}
	if !hasRefresh {
		t.Fatal("success should refresh the list")
	}
	wantAction(t, msgs, telemetry.ActionScheduleAction)

	// API errors become a toast, never a success.
	fake.PlayScheduleFn = func(context.Context, string, int) error { return errors.New("boom") }
	v.Update(key("R"))
	_, cmd = v.Update(key("y"))
	if got := toasts(run(cmd)); len(got) != 1 || strings.Contains(got[0], "started") {
		t.Fatalf("error toast = %v", got)
	}
}

func TestSchedulesToggleActiveConfirm(t *testing.T) {
	type call struct {
		id     int
		active bool
	}
	var calls []call
	fake := &gitlabtest.Fake{SetScheduleActiveFn: func(_ context.Context, _ string, id int, active bool) error {
		calls = append(calls, call{id, active})
		return nil
	}}
	v := loaded(newTestView(true, fake), fixtures())

	v.Update(key(" "))
	if !v.pending.Active() {
		t.Fatal("space must open a confirm modal")
	}
	if got := uitest.Strip(v.View(100, 24)); !strings.Contains(got, "Turn off schedule") {
		t.Fatalf("modal wording:\n%s", got)
	}
	if len(calls) != 0 {
		t.Fatal("API called before confirming")
	}
	_, cmd := v.Update(key("y"))
	msgs := run(cmd)
	if got := toasts(msgs); !slices.Equal(got, []string{`turned off schedule "Nightly build"`}) {
		t.Fatalf("toasts = %v", got)
	}
	if !slices.ContainsFunc(msgs, func(m tea.Msg) bool { _, ok := m.(ui.RefreshMsg); return ok }) {
		t.Fatal("success should refresh the list")
	}

	v.Update(key("j")) // inactive schedule: turns it on
	v.Update(key(" "))
	if got := uitest.Strip(v.View(100, 24)); !strings.Contains(got, "Turn on schedule") {
		t.Fatalf("modal wording:\n%s", got)
	}
	_, cmd = v.Update(key("enter"))
	if got := toasts(run(cmd)); !slices.Equal(got, []string{`turned on schedule "Weekly cleanup"`}) {
		t.Fatalf("toasts = %v", got)
	}

	want := []call{{401, false}, {402, true}}
	if !slices.Equal(calls, want) {
		t.Fatalf("SetScheduleActive calls = %v, want %v", calls, want)
	}

	fake.SetScheduleActiveFn = func(context.Context, string, int, bool) error { return errors.New("boom") }
	v.Update(key(" "))
	_, cmd = v.Update(key("y"))
	if got := toasts(run(cmd)); len(got) != 1 || strings.Contains(got[0], "turned") {
		t.Fatalf("error toast = %v", got)
	}
}

func TestSchedulesReadOnlyBlocksWrites(t *testing.T) {
	fake := &gitlabtest.Fake{}
	v := loaded(newTestView(false, fake), fixtures())
	for _, k := range []string{"R", " "} {
		_, cmd := v.Update(key(k))
		if v.pending.Active() {
			t.Fatalf("%q opened a modal on a read-only token", k)
		}
		got := toasts(run(cmd))
		if len(got) != 1 || got[0] != "read-only token (needs api scope)" {
			t.Fatalf("%q toasts = %v", k, got)
		}
	}
	if calls := fake.CallNames(); len(calls) != 0 {
		t.Fatalf("write endpoints called: %v", calls)
	}
}

func TestSchedulesEnterPushesLastPipeline(t *testing.T) {
	v := loaded(newTestView(true, &gitlabtest.Fake{}), fixtures())
	_, cmd := v.Update(key("enter"))
	msgs := run(cmd)
	if len(msgs) != 1 {
		t.Fatalf("msgs = %v", msgs)
	}
	push, ok := msgs[0].(ui.PushMsg)
	if !ok {
		t.Fatalf("got %T, want PushMsg", msgs[0])
	}
	if push.View.Title() == "" {
		t.Fatal("pushed view has no title")
	}
	// No last pipeline: toast instead of pushing.
	v.Update(key("j"))
	_, cmd = v.Update(key("enter"))
	if got := toasts(run(cmd)); len(got) != 1 {
		t.Fatalf("toasts = %v", got)
	}
}

func TestSchedulesSubscriptionAndStale(t *testing.T) {
	fake := &gitlabtest.Fake{ListSchedulesFn: func(context.Context, string) ([]model.Schedule, error) { return fixtures(), nil }}
	v := newTestView(true, fake)
	jobs := v.Subscriptions()
	if len(jobs) != 1 || jobs[0].Interval != 30*time.Second {
		t.Fatalf("jobs = %+v", jobs)
	}
	msg, _, err := jobs[0].Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	v.Update(msg)
	if len(v.items) != 3 {
		t.Fatalf("items = %d", len(v.items))
	}
	v.Update(loadedMsg{Key: "schedules:other/project", Items: nil})
	if len(v.items) != 3 {
		t.Fatal("stale result applied")
	}
	if sum := uitest.Strip(v.Summary(80)); sum != "3 schedules   ● 2 active  ○ 1 inactive" {
		t.Fatalf("Summary = %q", sum)
	}
}

func TestSchedulesNoValuesInView(t *testing.T) {
	v := loaded(newTestView(true, &gitlabtest.Fake{}), fixtures())
	out := uitest.Strip(v.View(118, 24))
	if !strings.Contains(out, "variables DEPLOY_ENV, API_SECRET   values hidden") {
		t.Fatalf("detail missing variable keys:\n%s", out)
	}
}

func TestSchedulesWidths(t *testing.T) {
	v := loaded(newTestView(true, &gitlabtest.Fake{}), fixtures())
	v.Update(key("R"))
	for _, modalOpen := range []bool{true, false} {
		if !modalOpen {
			v.Update(key("n"))
		}
		uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
			for _, h := range []int{24, 12, 5} {
				uitest.AssertFits(t, v.View(w, h), w, h)
			}
		})
	}
}

func TestSchedulesColumnsByWidth(t *testing.T) {
	v := loaded(newTestView(true, &gitlabtest.Fake{}), fixtures())
	// At 118 every column fits, at 80 the low-priority ones are gone.
	wide := uitest.Strip(v.View(118, 24))
	for _, want := range []string{"DESCRIPTION", "CRON", "WHEN", "REF", "NEXT RUN", "LAST PIPELINE", "OWNER", "daily 03:00 Istanbul", "run now"} {
		if !strings.Contains(wide, want) {
			t.Fatalf("118 cols missing %q:\n%s", want, wide)
		}
	}
	if narrow := uitest.Strip(v.View(80, 24)); strings.Contains(narrow, "OWNER") || !strings.Contains(narrow, "NEXT RUN") {
		t.Fatalf("80 cols dropped the wrong columns:\n%s", narrow)
	}
}

func TestSchedulesOtherTheme(t *testing.T) {
	v := loaded(newTestView(true, &gitlabtest.Fake{}), fixtures())
	t.Cleanup(func() { _ = theme.Apply("") })
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		uitest.AssertFits(t, v.View(w, 24), w, 24)
	})
}

func TestSchedulesNarrowWidths(t *testing.T) {
	loadedView := loaded(newTestView(true, &gitlabtest.Fake{}), fixtures())
	unloadedView := newTestView(true, &gitlabtest.Fake{})

	uitest.ForWidths(t, []int{1, 2, 3}, func(t *testing.T, w int) {
		for _, h := range []int{3, 20} {
			uitest.AssertFits(t, loadedView.View(w, h), w, h)
			uitest.AssertFits(t, unloadedView.View(w, h), w, h)
		}
	})
}

func wantAction(t *testing.T, msgs []tea.Msg, action string) {
	t.Helper()
	if got := viewtest.ToastActions(msgs); !slices.Equal(got, []string{action}) {
		t.Fatalf("toast actions = %v, want [%s]", got, action)
	}
}
