//go:build linux

package e2e

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// moduleStep is one screen of the tour: the keys that open it and the text
// that proves the hostile strings reached it.
type moduleStep struct {
	name string
	keys []string // each is a key, or ":word" for a palette command
	want []string // canary texts, tag appended
	// route is what the app must have asked for: a canary from another
	// module's answer would prove nothing.
	route string
}

var moduleSteps = []moduleStep{
	{"pipelines", nil, []string{""}, "gql:pipelines"},
	{"graph", []string{"?#1428", "\r"}, []string{""}, "gql:graph"},
	{"joblog", []string{"?#1428", "\r", "?@gql:graph", "\r"}, []string{"red line ", ""}, "trace"},
	{"mr", []string{":mr"}, []string{""}, "gql:mrs"},
	{"env", []string{":env"}, []string{""}, "gql:envs"},
	{"jobs", []string{":j"}, []string{""}, "gql:projjobs"},
	{"schedules", []string{":sch"}, []string{""}, "gql:schedules"},
	{"runners", []string{":rn"}, []string{""}, "gql:runners"},
	{"packages", []string{":pkg"}, []string{""}, "gql:pkgs"},
	{"package detail", []string{":pkg", "?@gql:pkgs", "\r"}, []string{""}, "gql:pkgdetail"},
	{"registry", []string{":cr"}, []string{""}, "gql:repos"},
	{"registry tags", []string{":cr", "?@gql:repos", "\r"}, []string{""}, "gql:tags"},
	{"projects", []string{":proj"}, []string{""}, "groups"},
	{"user projects", []string{":proj", "?@user", "\r"}, []string{""}, "userprojects"},
	{"group projects", []string{":proj", "?@groups", "j", "\r"}, []string{""}, "groupprojects"},
	{"runner jobs", []string{":rn", "?@gql:runners", "\r"}, []string{""}, "runnerjobs"},
	{"env dock", []string{":env", "?@gql:envs", "\t"}, nil, "deployments"},
	{"about", []string{":about"}, []string{""}, "gql:serverinfo"},
}

// formSteps open a form or a dialog, which takes the keys of the other screens.
var formSteps = []moduleStep{
	{"new pipeline", []string{"?@gql:pipelines", "n"}, []string{""}, "gql:inputs"},
	{"refs", []string{"?@gql:pipelines", "n"}, nil, "branches"},
	{"artifact dialog", []string{"?@gql:pipelines", "\r", "?@gql:graph", "d"}, nil, "gql:artifacts"},
}

// drive presses the keys of a step. A key that starts with "?" is no key: it
// waits for that text on the screen.
func (s *session) drive(keys []string) {
	s.driveTagged(keys, "")
}

// driveTagged is drive where "?@route" waits for the canary of that route.
func (s *session) driveTagged(keys []string, tag string) {
	s.t.Helper()
	for _, k := range keys {
		if w, ok := strings.CutPrefix(k, "?@"); ok {
			s.mustSee(canary(routeTag(tag, w)), 10*time.Second)
			continue
		}
		if w, ok := strings.CutPrefix(k, "?"); ok {
			s.mustSee(w, 10*time.Second) // wait for data that the next key needs
			continue
		}
		if w, ok := strings.CutPrefix(k, ":"); ok {
			s.command(w)
		} else {
			s.send(k)
		}
		time.Sleep(250 * time.Millisecond) // the next screen needs its data; "?" keys wait for text
	}
}

// TestHostileStringsOnEveryModule serves every text value of every fixture as
// escape sequences around a canary. The canary must reach the screen, and the
// raw output must hold none of the sequences.
func TestHostileStringsOnEveryModule(t *testing.T) {
	t.Parallel()
	for _, st := range slices.Concat(moduleSteps, formSteps) {
		t.Run(st.name, func(t *testing.T) {
			t.Parallel()
			tag := tagOf(st.name)
			gl := newFake(t, true, hostileFixtures(tag))
			w := newWorld(t, gl)
			s := w.start()
			s.mustSee("pipelines", 8*time.Second)
			s.driveTagged(st.keys, tag)
			for _, want := range st.want {
				s.mustSee(want+canary(routeTag(tag, st.route)), 6*time.Second)
			}
			waitCount(t, gl, st.route)
			time.Sleep(300 * time.Millisecond)
			cleanScreen(t, s, false)
			s.quit()
			w.mustNotLeak()
		})
	}
}

// routesOf lists the routes a fake saw, for a failure message.
func routesOf(f *fake) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range f.requests() {
		if !seen[r.Route] {
			seen[r.Route] = true
			out = append(out, r.Route)
		}
	}
	return out
}

// TestHostileStatusesAndEnums replaces every status, type and enum of the
// fixtures with escape sequences. The screens must still draw, with nothing
// forbidden on them.
func TestHostileStatusesAndEnums(t *testing.T) {
	t.Parallel()
	for _, st := range moduleSteps {
		t.Run(st.name, func(t *testing.T) {
			t.Parallel()
			checkEnumStep(t, st)
		})
	}
}

func checkEnumStep(t *testing.T, st moduleStep) {
	t.Helper()
	script := func(route string, w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		if f := friendlyFiles[route]; f != "" {
			jsonOK(w, hostilizeOpt(fixture(f), "enum", true))
			return true
		}
		return false
	}
	gl := newFake(t, true, script)
	w := newWorld(t, gl)
	s := w.start()
	s.mustSee("glabby", 8*time.Second)
	for _, k := range st.keys {
		if !strings.HasPrefix(k, "?") { // statuses are hostile too: no text to wait for
			gl.waitIdle(300*time.Millisecond, 4*time.Second) // the screen of the key before has its data
			s.drive([]string{k})
			gl.waitIdle(300*time.Millisecond, 4*time.Second) // the answer to the key has come
		}
	}
	waitCount(t, gl, st.route)
	if !s.answersKeys(2 * time.Second) {
		t.Fatalf("no answer to a key on %s:\n%s", st.name, tail(s.text(), 600))
	}
	cleanScreen(t, s, false)
	s.quit()
}
