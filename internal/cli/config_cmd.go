package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"gitlab.com/yagizkambak/glabby/internal/auth"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

func newConfigCmd(o *options) *cobra.Command {
	c := &cobra.Command{Use: "config", Short: "Manage contexts and tokens"}
	c.AddCommand(
		getContextsCmd(o),
		currentContextCmd(o),
		useContextCmd(o),
		setContextCmd(o),
		setTokenCmd(o),
		deleteContextCmd(o),
		setThemeCmd(o),
		setTelemetryCmd(o),
	)
	return c
}

func loadConfig(o *options) (*config.Config, string, error) {
	path, err := o.cfgPath()
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.LoadLenient(path)
	if err != nil {
		return nil, "", err
	}
	return cfg, path, nil
}

func getContextsCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "get-contexts",
		Short: "List contexts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, path, err := loadConfig(o)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "CURRENT\tNAME\tHOST\tPROJECT")
			for _, x := range cfg.Contexts {
				mark := ""
				if x.Name == cfg.CurrentContext {
					mark = "*"
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", mark, textsafe.Ident(x.Name), x.HostLabel(), textsafe.Ident(x.Project))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if verr := cfg.Validate(path); verr != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", SafeErrorText(verr))
			}
			return nil
		},
	}
}

func currentContextCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "current-context",
		Short: "Print the current context name",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, _, err := loadConfig(o)
			if err != nil {
				return err
			}
			cur, err := cfg.Current()
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), textsafe.Ident(cur.Name))
			return err
		},
	}
}

func useContextCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "use-context NAME",
		Short: "Select the current context",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := o.cfgPath()
			if err != nil {
				return err
			}
			if err := config.Update(path, func(cfg *config.Config) error { return cfg.Use(args[0]) }); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "switched to context %q\n", args[0])
			return err
		},
	}
}

const (
	flagPollInterval = "poll-interval"
	flagRegistryHost = "registry-host"
)

// contextFlags are the values of set-context's flags.
type contextFlags struct {
	host, project, registry string
	poll                    time.Duration
}

// validate rejects flag values that are set but unusable. It normalises host
// and registry-host.
func (cf *contextFlags) validate(changed func(string) bool) error {
	if changed("host") {
		if strings.TrimSpace(cf.host) == "" {
			return errors.New("--host must not be empty")
		}
		h, err := config.ParseHost(cf.host)
		if err != nil {
			return fmt.Errorf("--host: %w", err)
		}
		cf.host = h
	} else {
		cf.host = config.NormalizeHost(cf.host)
	}
	if changed(flagRegistryHost) {
		// The error must not echo the value (it may be hostile text).
		r, err := config.NormalizeRegistryHost(cf.registry)
		if err != nil {
			return fmt.Errorf("--registry-host %w", err)
		}
		cf.registry = r
	}
	if changed(flagPollInterval) && cf.poll < 0 {
		return errors.New("--poll-interval must not be negative")
	}
	return nil
}

// apply copies the flags the user set onto x.
func (cf *contextFlags) apply(changed func(string) bool, x config.Context) config.Context {
	if changed("host") {
		x.Host = cf.host
	}
	if changed("project") {
		x.Project = cf.project
	}
	if changed(flagRegistryHost) {
		x.RegistryHost = cf.registry
	}
	if changed(flagPollInterval) {
		x.PollInterval = cf.poll
	}
	return x
}

// upsertContext creates or updates the named context from the flags.
// hostChanged is set when an existing context's host differs from before;
// oldHost then holds the previous host.
func (cf *contextFlags) upsertContext(changed func(string) bool, name string, hostChanged *bool, oldHost *string) func(*config.Config) error {
	return func(cfg *config.Config) error {
		x, err := cfg.Get(name)
		if err != nil {
			if !errors.Is(err, config.ErrUnknownContext) {
				return err
			}
			if !changed("host") || cf.host == "" {
				return errors.New("--host is required for a new context")
			}
			x = config.Context{Name: name}
		}
		nx := cf.apply(changed, x)
		*oldHost = x.Host
		*hostChanged = x.Host != "" && config.NormalizeHost(x.Host) != config.NormalizeHost(nx.Host)
		cfg.Upsert(nx)
		return nil
	}
}

func setContextCmd(o *options) *cobra.Command {
	var cf contextFlags
	c := &cobra.Command{
		Use:   "set-context NAME --host HOST [--project PATH] [--registry-host HOST] [--poll-interval 10s]",
		Short: "Create or update a context",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f := cmd.Flags()
			if err := cf.validate(f.Changed); err != nil {
				return err
			}
			path, err := o.cfgPath()
			if err != nil {
				return err
			}
			var (
				hostChanged bool
				oldHost     string
			)
			if err := config.Update(path, cf.upsertContext(f.Changed, args[0], &hostChanged, &oldHost)); err != nil {
				return err
			}
			if hostChanged {
				// The stored token belongs to the old host. The keyring
				// binding already refuses it; deleting it is belt and braces.
				res, err := auth.ClearToken(o.keyringOrDefault(), args[0], oldHost)
				switch {
				case err != nil:
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: host changed; the keyring did not answer (missing or locked), so a stored token, if any, was not removed; it will not be used for the new host; run `config set-token %q`\n", args[0])
				case res == auth.ClearRemoved:
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: host changed, the stored token was removed; run `config set-token %q`\n", args[0])
				}
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "context %q saved\n", args[0])
			return err
		},
	}
	c.Flags().StringVar(&cf.host, "host", "", "GitLab host, e.g. gitlab.com")
	c.Flags().StringVar(&cf.project, "project", "", "project path, e.g. group/sub/project")
	c.Flags().StringVar(&cf.registry, flagRegistryHost, "", "registry address people pull from, e.g. registry.corp:5050 (empty clears)")
	c.Flags().DurationVar(&cf.poll, flagPollInterval, 0, "poll interval, e.g. 10s")
	return c
}

func setTokenCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "set-token NAME",
		Short: "Store a token (prompted, or first line of stdin) in the OS keyring",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _, err := loadConfig(o)
			if err != nil {
				return err
			}
			cx, err := cfg.Get(args[0])
			if err != nil {
				return err
			}
			if config.NormalizeHost(cx.Host) == "" {
				return fmt.Errorf("context %q has no usable host; fix it with `config set-context %q --host HOST` first", args[0], args[0])
			}
			if auth.OtherHostEntry(o.keyringOrDefault(), args[0], cx.Host) {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: replacing a token that was stored for another host\n")
			}
			line, err := readToken(cmd)
			if err != nil {
				return err
			}
			tok := strings.TrimSpace(line)
			if tok == "" {
				return errors.New("empty token on stdin")
			}
			if err := auth.StoreToken(o.keyringOrDefault(), args[0], cx.Host, tok); err != nil {
				return fmt.Errorf("could not store token in the OS keyring (%w); "+
					"use GITLAB_TOKEN or glab auth login instead (see README.md#token)", err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "token stored for context %q\n", args[0])
			return err
		},
	}
}

// readToken reads the token from stdin: without echo (prompting on stderr)
// when stdin is a terminal, otherwise the first line.
func readToken(cmd *cobra.Command) (string, error) {
	if f, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		_, _ = fmt.Fprint(cmd.ErrOrStderr(), "Token: ")
		b, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", fmt.Errorf("read token from terminal: %w", err)
		}
		return string(b), nil
	}
	line, err := bufio.NewReader(io.LimitReader(cmd.InOrStdin(), 64<<10)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read token from stdin: %w", err)
	}
	return line, nil
}

func deleteContextCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "delete-context NAME",
		Short: "Delete a context and its stored token",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := o.cfgPath()
			if err != nil {
				return err
			}
			var oldHost string
			err = config.Update(path, func(cfg *config.Config) error {
				if x, gerr := cfg.Get(args[0]); gerr == nil {
					oldHost = x.Host
				}
				return cfg.Delete(args[0])
			})
			if err != nil {
				return err
			}
			if _, err := auth.ClearToken(o.keyringOrDefault(), args[0], oldHost); err != nil {
				// A stale entry is harmless: it is bound to its host.
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: the keyring did not answer (missing or locked), so a stored token for %q, if any, was not removed\n", args[0])
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "context %q deleted\n", args[0])
			return err
		},
	}
}

func setThemeCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "set-theme NAME",
		Short: "Set the colour theme (" + strings.Join(theme.Names(), ", ") + "; \"" + theme.Alias + "\" means " + theme.Default + ")",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, ok := theme.Lookup(args[0])
			if !ok {
				return fmt.Errorf("unknown theme %q (valid: %s)", args[0], strings.Join(theme.Names(), ", "))
			}
			path, err := o.cfgPath()
			if err != nil {
				return err
			}
			err = config.Update(path, func(cfg *config.Config) error {
				cfg.Theme = p.Name
				return nil
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "theme set to %q\n", p.Name)
			return err
		},
	}
}
