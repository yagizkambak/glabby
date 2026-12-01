//go:build linux

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stateFiles lists the files of the app's state directory.
func (w *world) stateFiles() []string {
	var out []string
	entries, _ := os.ReadDir(w.stateDir)
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// telemetryState is the word `telemetry show` prints first: on, off or unset.
func telemetryState(t *testing.T, w *world, args ...string) string {
	t.Helper()
	out, err := w.run(append([]string{"telemetry", "show"}, args...)...)
	if err != nil {
		t.Fatalf("telemetry show: %v\n%s", err, out)
	}
	f := strings.Fields(out)
	if len(f) < 2 || f[0] != "telemetry" {
		t.Fatalf("unexpected telemetry show output: %q", out)
	}
	return f[1]
}

// asked starts the app with the question due and waits until it is on screen.
func asked(t *testing.T, w *world) *session {
	t.Helper()
	w.tel = ""
	w.writeConfig(w.config(testProject, ""))
	s := w.start()
	s.mustSee("help improve glabby", 8*time.Second)
	return s
}

// TestTelemetryFirstRunQuestion answers the question with every key. Only y
// turns telemetry on; n, esc and enter turn it off; a y pressed at once, before
// the question has been readable for a second, answers nothing.
func TestTelemetryFirstRunQuestion(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, key, want string }{
		{"n", "n", "off"}, {"esc", "\x1b", "off"}, {"enter", "\r", "off"}, {"y", "y", "on"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, newFake(t, true, nil))
			s := asked(t, w)
			time.Sleep(1600 * time.Millisecond)
			s.send(c.key)
			for end := time.Now().Add(8 * time.Second); telemetryState(t, w) == "unset" && time.Now().Before(end); {
				time.Sleep(200 * time.Millisecond)
			}
			cleanScreen(t, s, false)
			s.quit()
			if got := telemetryState(t, w); got != c.want {
				t.Fatalf("after %q the state is %q, want %q", c.name, got, c.want)
			}
			if (c.want == "on") != fileExists(filepath.Join(w.stateDir, "telemetry.json")) {
				t.Fatalf("state files %v do not match %q", w.stateFiles(), c.want)
			}
			w.mustNotLeak()
		})
	}
	t.Run("too early", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, newFake(t, true, nil))
		s := asked(t, w)
		s.send("y")
		time.Sleep(400 * time.Millisecond)
		s.quit()
		if got := telemetryState(t, w); got != "unset" {
			t.Fatalf("an early y answered the question: %q", got)
		}
	})
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// TestTelemetryOffKeepsTheStateEmpty runs with telemetry off, with the
// do-not-track variable and with the flag: no question, no state file.
func TestTelemetryOffKeepsTheStateEmpty(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		tel  string
		env  []string
		args []string
		show []string
	}{
		{"off", "off", nil, nil, nil},
		{"do not track over on", "on", []string{"DO_NOT_TRACK=1"}, nil, nil},
		{"flag over on", "on", nil, []string{"--no-telemetry"}, []string{"--no-telemetry"}},
		{"do not track over unset", "", []string{"DO_NOT_TRACK=1"}, nil, nil},
		{"flag over unset", "", nil, []string{"--no-telemetry"}, []string{"--no-telemetry"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, newFake(t, true, nil))
			w.tel, w.extraEnv = c.tel, c.env
			w.writeConfig(w.config(testProject, ""))
			s := w.start(c.args...)
			s.mustSee("shop-api", 8*time.Second)
			time.Sleep(700 * time.Millisecond) // the question, if any, is drawn at once
			if strings.Contains(s.text(), "help improve") {
				t.Fatal("the question was asked")
			}
			cleanScreen(t, s, false)
			s.quit()
			if files := w.stateFiles(); len(files) != 0 {
				t.Fatalf("state files exist: %v", files)
			}
			if got := telemetryState(t, w, c.show...); got == "on" {
				t.Fatalf("telemetry show says %q", got)
			}
		})
	}
}

// TestTelemetryOptOutInAnotherProcess turns telemetry off with a second
// process while the first runs with it on. The first must not turn it back on.
func TestTelemetryOptOutInAnotherProcess(t *testing.T) {
	t.Parallel()
	w := newWorld(t, newFake(t, true, nil))
	w.tel = "on"
	w.writeConfig(w.config(testProject, ""))
	s := w.start()
	s.mustSee("shop-api", 8*time.Second)
	time.Sleep(time.Second)
	if out, err := w.run("config", "set-telemetry", "off"); err != nil {
		t.Fatalf("set-telemetry off: %v %s", err, out)
	}
	s.drive([]string{":mr"})
	time.Sleep(time.Second)
	cleanScreen(t, s, false)
	s.quit()
	if got := telemetryState(t, w); got != "off" {
		t.Fatalf("the first process undid the opt-out: %q", got)
	}
	b, _ := os.ReadFile(filepath.Join(w.stateDir, "telemetry.json"))
	if !strings.Contains(string(b), `"days":{}`) {
		t.Fatalf("counts are on disk after the opt-out: %s", b)
	}
}

// TestTelemetrySendsAFinishedDayOnlyWhenOn starts with counts of two days ago
// on disk, the one thing the app may send. With telemetry on exactly one
// request reaches the endpoint; in every other state none does.
func TestTelemetrySendsAFinishedDayOnlyWhenOn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		tel  string
		env  []string
		args []string
		want int
	}{
		{"on", "on", nil, nil, 1},
		{"off", "off", nil, nil, 0},
		{"unset", "", nil, nil, 0},
		{"do not track", "on", []string{"DO_NOT_TRACK=1"}, nil, 0},
		{"flag", "on", nil, []string{"--no-telemetry"}, 0},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checkFinishedDay(t, 7310+i, c.tel, c.env, c.args, c.want)
		})
	}
}

func checkFinishedDay(t *testing.T, count int, tel string, env, args []string, want int) {
	t.Helper()
	w := newWorld(t, newFake(t, true, nil))
	w.tel, w.extraEnv = tel, env
	w.writeConfig(w.config(testProject, ""))
	mark := fmt.Sprintf(`"pipelines":%d`, count) // tells the cases apart at the shared endpoint
	day := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")
	seed := fmt.Sprintf(`{"gen":7,"days":{%q:{"version":"1.0.0","screens":{%s}}}}`, day, mark)
	if err := os.WriteFile(filepath.Join(w.stateDir, "telemetry.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	s := w.start(args...)
	s.mustSee("shop-api", 8*time.Second)
	for end := time.Now().Add(6 * time.Second); want > 0 && len(telemetrySink.holding(mark)) < want && time.Now().Before(end); {
		time.Sleep(pollEvery)
	}
	time.Sleep(1500 * time.Millisecond) // anything that should not be sent
	s.quit()
	got := telemetrySink.holding(mark)
	if len(got) != want {
		t.Fatalf("%d requests, want %d: %v", len(got), want, got)
	}
	sinkExpected.Add(int64(len(got)))
	if want == 1 && (!strings.HasPrefix(got[0], "POST /v1/counts ") || strings.Contains(got[0], leakProbePart) || strings.Contains(got[0], "shop-api")) {
		t.Fatalf("sent %q", got[0])
	}
}
