package ui

import (
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// A list that shows an older success instead of a newer blocked or failed
// deployment must not celebrate it.
func TestDeployedSinceIgnoresAnOlderDeployment(t *testing.T) {
	d := func(id int, status string) *model.Deployment { return &model.Deployment{ID: id, Status: status} }
	for name, tc := range map[string]struct {
		old, cur *model.Deployment
		want     bool
	}{
		"first":                  {nil, d(1, "success"), true},
		"same turned to success": {d(5, "running"), d(5, "success"), true},
		"same, still success":    {d(5, "success"), d(5, "success"), false},
		"new one":                {d(5, "failed"), d(6, "success"), true},
		"older after blocked":    {d(9, "blocked"), d(1, "success"), false},
		"older after success":    {d(9, "success"), d(1, "success"), false},
		"newer but running":      {d(5, "success"), d(6, "running"), false},
		"none":                   {d(5, "success"), nil, false},
	} {
		if got := deployedSince(tc.old, tc.cur); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
