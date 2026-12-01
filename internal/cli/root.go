// Package cli builds the cobra command tree.
package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/auth"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/experiments"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Streams are the standard I/O handles used by commands.
type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

type options struct {
	keyring        auth.Keyring
	getenv         func(string) string
	glabConfigPath string
	configPath     string
	telEnv         *telemetryEnv // tests; nil: the real machine
}

// Option customizes NewRoot (dependency injection for tests).
type Option func(*options)

// WithKeyring replaces the OS keyring.
func WithKeyring(k auth.Keyring) Option { return func(o *options) { o.keyring = k } }

// WithGetenv replaces os.Getenv for token resolution and telemetry; main passes
// the getenv that still knows the credentials.
func WithGetenv(f func(string) string) Option { return func(o *options) { o.getenv = f } }

// WithGlabConfigPath points token resolution at a glab config file.
func WithGlabConfigPath(p string) Option { return func(o *options) { o.glabConfigPath = p } }

// keyringOrDefault returns the injected keyring or the system one.
func (o *options) keyringOrDefault() auth.Keyring {
	if o.keyring != nil {
		return o.keyring
	}
	return auth.SystemKeyring()
}

// resolver builds the token resolver shared by all commands.
func (o *options) resolver() auth.Resolver {
	return auth.Resolver{Getenv: o.getenv, Keyring: o.keyringOrDefault(), GlabConfigPath: o.glabConfigPath}
}

// cfgPath returns --config, or the default path resolved at run time.
func (o *options) cfgPath() (string, error) {
	if o.configPath != "" {
		return o.configPath, nil
	}
	return config.DefaultPath()
}

// short is the one-line help text: the tagline as a sentence start.
var short = strings.ToUpper(app.Tagline[:1]) + app.Tagline[1:]

// helpText is what --help starts with: the banner, when the name has one.
func helpText(banner []string) string {
	if len(banner) == 0 {
		return short
	}
	return strings.Join(banner, "\n") + "\n\n" + short
}

// NewRoot builds the root command.
func NewRoot(s Streams, opts ...Option) *cobra.Command {
	o := &options{}
	var ctxFlag, projectFlag, themeFlag string
	var expFlags []string
	var debug, noBell, noTelemetry bool
	for _, opt := range opts {
		opt(o)
	}

	root := &cobra.Command{
		Use:           app.Name,
		Short:         short,
		Long:          helpText(app.Banner()),
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return runTUI(o, ctxFlag, projectFlag, themeFlag, expFlags, debug, noBell, noTelemetry)
		},
	}
	root.Flags().StringVar(&ctxFlag, "context", "", "context to use (default: current context)")
	root.Flags().StringVar(&projectFlag, "project", "", "project path, e.g. group/sub/project (default: context project or git remote)")
	root.Flags().StringVar(&themeFlag, "theme", "", "colour theme ("+strings.Join(theme.Names(), ", ")+"; \""+theme.Alias+"\" means "+theme.Default+"; default: config theme: or "+theme.Default+")")
	root.Flags().StringSliceVar(&expFlags, "experimental", nil, "enable an experimental feature ("+strings.Join(experiments.Known(), ", ")+"); repeatable, merged with config experimental:")
	root.Flags().BoolVar(&debug, "debug", false, "write debug logs to $XDG_STATE_HOME/"+app.Name+"/debug.log")
	root.Flags().BoolVar(&noBell, "no-bell", false, "do not ring the terminal bell when a watched pipeline or job finishes")
	root.Flags().BoolVar(&noTelemetry, "no-telemetry", false, "send no usage counts, whatever the config says (DO_NOT_TRACK=1 does the same)")
	root.PersistentFlags().StringVar(&o.configPath, "config", "", "config file (default $XDG_CONFIG_HOME/"+app.Name+"/config.yaml)")
	root.SetIn(s.In)
	root.SetOut(s.Out)
	root.SetErr(s.Err)

	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", app.Name, app.Version)
			return err
		},
	})
	root.AddCommand(newConfigCmd(o))
	root.AddCommand(newTelemetryCmd(o))
	return root
}
