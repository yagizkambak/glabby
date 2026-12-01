package cli_test

import (
	"bytes"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/cli"
)

func TestVersionCommand(t *testing.T) {
	var out, errb bytes.Buffer
	cmd := cli.NewRoot(cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errb})
	cmd.SetArgs([]string{"version"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if got, want := out.String(), app.Name+" dev\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}
