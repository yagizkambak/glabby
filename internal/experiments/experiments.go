// Package experiments names the opt-in Labs features. A leaf package: both the
// CLI (flag and config validation) and the UI (feature checks) import it.
package experiments

import (
	"slices"
	"strings"
)

// Celebrate is the one known experiment.
const Celebrate = "celebrate"

// Known returns every experiment name, sorted.
func Known() []string {
	return []string{Celebrate}
}

// Parse splits names into the set of known experiments and the unknown names
// (in input order, without duplicates). Surrounding spaces are ignored, empty
// names are dropped and matching is case-sensitive.
func Parse(names []string) (on map[string]bool, unknown []string) {
	on = map[string]bool{}
	known := Known()
	for _, n := range names {
		n = strings.TrimSpace(n)
		switch {
		case n == "":
		case slices.Contains(known, n):
			on[n] = true
		case !slices.Contains(unknown, n):
			unknown = append(unknown, n)
		}
	}
	return on, unknown
}
