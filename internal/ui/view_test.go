package ui

import "testing"

func TestConfirmHints(t *testing.T) {
	h := ConfirmHints()
	if len(h) != 2 || h[0].Key != "y/enter" || h[1].Key != "n/esc" {
		t.Fatalf("hints = %v", h)
	}
}

func TestDepsExperiment(t *testing.T) {
	var d Deps
	if d.Experiment("some-lab") {
		t.Fatal("nil set must be off")
	}
	d.Experiments = map[string]bool{"some-lab": true}
	if !d.Experiment("some-lab") || d.Experiment("celebrate") {
		t.Fatal("Experiment lookup wrong")
	}
}
