package cli

import (
	"fmt"
	"strings"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/experiments"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// resolveExperiments merges the --experimental flag values with config
// "experimental:". An unknown flag value is an error listing the known names;
// unknown config names are ignored and returned as a warning for a toast.
func resolveExperiments(flags []string, cfgPath string) (on map[string]bool, warn string, err error) {
	on, bad := experiments.Parse(flags)
	if len(bad) > 0 {
		return nil, "", fmt.Errorf("unknown experiment %s (known: %s)", shortName(bad[0]), strings.Join(experiments.Known(), ", "))
	}
	cfg, lerr := config.LoadLenient(cfgPath)
	if lerr != nil {
		return on, "", nil //nolint:nilerr // prepare reports an unreadable file
	}
	fromCfg, unknown := experiments.Parse(cfg.Experimental)
	for n := range fromCfg {
		on[n] = true
	}
	if len(unknown) > 0 {
		warn = fmt.Sprintf("unknown experiment %s in config; ignored", shortName(unknown[0]))
		if n := len(unknown) - 1; n > 0 {
			warn += fmt.Sprintf(" (+%d more)", n)
		}
	}
	return on, warn, nil
}

// joinToast appends each non-empty warning to base, separated by "; ".
func joinToast(base string, warns ...string) string {
	for _, w := range warns {
		if w == "" {
			continue
		}
		if base != "" {
			base += "; "
		}
		base += w
	}
	return base
}

const maxShownName = 40

// shortName quotes an unknown name for a message, cut to maxShownName runes.
func shortName(n string) string {
	if r := []rune(n); len(r) > maxShownName {
		n = string(r[:maxShownName]) + "…"
	}
	return textsafe.Value(n)
}
