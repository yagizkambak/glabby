// Package clipboard copies text to the system clipboard through OSC 52 and,
// under WSL, additionally through clip.exe.
package clipboard

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf16"

	"gitlab.com/yagizkambak/glabby/internal/app"
)

// Writer copies text to the clipboard.
type Writer interface{ Copy(text string) error }

type writer struct {
	out    io.Writer
	getenv func(string) string
	run    func(name string, stdin string) error
}

// New builds a Writer. out receives the OSC 52 sequence; getenv and run are
// injectable for tests (nil run uses os/exec, text always goes through stdin).
func New(out io.Writer, getenv func(string) string, run func(name string, stdin string) error) Writer {
	if getenv == nil {
		getenv = os.Getenv
	}
	if run == nil {
		run = execRun
	}
	return &writer{out: out, getenv: getenv, run: run}
}

// utf16le encodes text as UTF-16LE. There is no BOM: clip.exe would keep it as
// an invisible U+FEFF in front of the copied text, and a pasted command would
// not be found.
func utf16le(text string) string {
	u := utf16.Encode([]rune(text))
	b := make([]byte, 0, 2*len(u))
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8)) //nolint:gosec // splits a UTF-16 unit into its two bytes
	}
	return string(b)
}

const (
	// latinEnd is the first code unit after the Latin blocks.
	latinEnd = 0x0250
	// clipLatinPercent is the share of Latin units from which clip.exe, which
	// guesses the encoding of text without a BOM, guesses UTF-16 right.
	clipLatinPercent = 75
)

// clipReads reports whether clip.exe reads text without a BOM correctly.
func clipReads(text string) bool {
	u := utf16.Encode([]rune(text))
	latin := 0
	for _, c := range u {
		if c < latinEnd {
			latin++
		}
	}
	return len(u) > 0 && latin*100 >= len(u)*clipLatinPercent
}

// commandTimeout bounds clip.exe so a hung helper cannot block the copy cmd.
const commandTimeout = 3 * time.Second

func execRun(name, stdin string) error { return runCommand(name, stdin, commandTimeout) }

func runCommand(name, stdin string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = app.ChildEnv() // clip.exe needs no GitLab credentials
	// After the kill, stop waiting on the stdin copy even if a grandchild
	// still holds the pipe open.
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

// Copy writes OSC 52 and, when WSL_DISTRO_NAME is set, also runs clip.exe for
// text it reads correctly. Other text is left to OSC 52.
func (w *writer) Copy(text string) error {
	var errs []error
	if w.out != nil {
		seq := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\a"
		// Direct write: an escape sequence is not a rendered frame.
		if _, err := io.WriteString(w.out, seq); err != nil {
			errs = append(errs, err)
		}
	}
	if w.getenv("WSL_DISTRO_NAME") != "" && clipReads(text) {
		if err := w.run("clip.exe", utf16le(text)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
