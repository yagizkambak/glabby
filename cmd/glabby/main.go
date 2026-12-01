// Command glabby is a keyboard-first terminal UI for GitLab.
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/cli"
)

// newRoot builds the command tree on the getenv that took the credentials out
// of the process environment (before any library can start a child with it).
func newRoot(getenv func(string) string, opts ...cli.Option) *cobra.Command {
	opts = append([]cli.Option{cli.WithGetenv(getenv)}, opts...)
	return cli.NewRoot(cli.Streams{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, opts...)
}

func main() {
	root := newRoot(app.TakeSecretEnv())
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", cli.SafeErrorText(err))
		os.Exit(1)
	}
}
