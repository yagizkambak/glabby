package ui

import (
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

func TestContextSwitchKeepsExperiments(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.deps.Experiments = map[string]bool{"some-lab": true}
	s.onContextSwitched(contextSwitchedMsg{deps: Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "other"}}})
	if !s.deps.Experiment("some-lab") {
		t.Fatal("experiments lost on context switch")
	}
}
