package cli

import "testing"

func TestHelpText(t *testing.T) {
	if got := helpText(nil); got != short {
		t.Errorf("no banner: %q", got)
	}
	if got, want := helpText([]string{"a", "b"}), "a\nb\n\n"+short; got != want {
		t.Errorf("banner: %q, want %q", got, want)
	}
}
