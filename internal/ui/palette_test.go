package ui

import (
	"reflect"
	"testing"
)

func testModules() []Module {
	return []Module{
		{Name: "pipelines", Alias: "pl", Description: "CI pipelines"},
		{Name: "merge_requests", Alias: "mr", Description: "Merge requests"},
		{Name: "environments", Alias: "env", Description: "Environments"},
	}
}

func names(ms []Module) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.Name)
	}
	return out
}

func TestMatch(t *testing.T) {
	mods := testModules()
	cases := []struct {
		q    string
		want []string
	}{
		{"me", []string{"merge_requests", "environments"}},
		{"mr", []string{"merge_requests"}},
		{"", []string{"pipelines", "merge_requests", "environments"}},
		{"zz", []string{}},
	}
	for _, c := range cases {
		if got := names(Match(c.q, mods)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Match(%q) = %v, want %v", c.q, got, c.want)
		}
	}
}
