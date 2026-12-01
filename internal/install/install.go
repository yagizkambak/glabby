// Package install builds the commands people copy. Pure: no I/O, no token.
// Every value put into a command is validated first; a value that is not
// plainly safe makes the whole result ErrUnsafe.
package install

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// Form is one way to install a package: a chip label, the text to copy and an
// optional note for the screen. Text is one line, except the terraform form,
// whose two lines are joined with "\n": the only newline any template may
// contain (the screen splits it for display). Target is the file a snippet
// belongs in ("pom.xml"); "" means Text is a shell command and the screen
// draws it behind "$ ". Only shell commands may look like a prompt.
type Form struct{ Label, Text, Note, Target string }

// registryNote tells that the tool must already know the GitLab registry.
const registryNote = "needs this registry in your tool's configuration"

var (
	// ErrUnsafe means a name, version, file or host would change the command's meaning.
	ErrUnsafe = errors.New("unsafe name: copy disabled")
	// ErrNoCommand is the sentinel behind "no install command for <type>".
	ErrNoCommand = errors.New("no install command")
	// ErrPickFile means generic and helm commands need a file the list does not carry.
	ErrPickFile = errors.New("enter to pick a file")
)

type noCommandError struct{ typ string }

func (e noCommandError) Error() string        { return "no install command for " + e.typ }
func (e noCommandError) Is(target error) bool { return target == ErrNoCommand }

// builder collects the validated values of one command set; the first
// invalid value sticks in err and the result is dropped.
type builder struct {
	host string
	p    model.Package
	f    *model.PackageFile
	err  error
}

type formsFunc func(b *builder) []Form

// needsFile lists the types whose command needs a chosen file.
var needsFile = map[string]bool{"generic": true, "helm": true}

var builders = map[string]formsFunc{
	"npm":              (*builder).npm,
	"nuget":            (*builder).nuget,
	"maven":            (*builder).maven,
	"pypi":             (*builder).pypi,
	"composer":         (*builder).composer,
	"conan":            (*builder).conan,
	"helm":             (*builder).helm,
	"golang":           (*builder).golang,
	"cargo":            (*builder).cargo,
	"generic":          (*builder).generic,
	"terraform_module": (*builder).terraform,
}

// Package returns the install forms of p. host is config.NormalizeHost output
// (a port is allowed); f is the chosen file, nil when none is chosen.
func Package(host string, p model.Package, f *model.PackageFile) ([]Form, error) {
	build, ok := builders[p.Type]
	if !ok {
		return nil, noCommandError{typ: cleanType(p.Type)}
	}
	if needsFile[p.Type] && f == nil {
		return nil, ErrPickFile
	}
	b := &builder{host: host, p: p, f: f}
	forms := build(b)
	if b.err != nil {
		return nil, b.err
	}
	return forms, nil
}

// cleanType keeps the type name printable: a server may send anything.
func cleanType(t string) string {
	if len(t) == 0 || len(t) > 40 || !typeRe.MatchString(t) {
		return "this type"
	}
	return t
}

func form(label, format string, args ...any) Form {
	return Form{Label: label, Text: fmt.Sprintf(format, args...)}
}

// snippet is a form that is not a shell command: it belongs in target.
func snippet(label, target, format string, args ...any) Form {
	f := noted(label, format, args...)
	f.Target = target
	return f
}

// snippetPlain is a snippet without the registry note.
func snippetPlain(label, target, format string, args ...any) Form {
	f := form(label, format, args...)
	f.Target = target
	return f
}

// noted is form plus the registry note, for tools whose command names no registry.
func noted(label, format string, args ...any) Form {
	f := form(label, format, args...)
	f.Note = registryNote
	return f
}

// ver returns v when it matches the tool's own version grammar.
func (b *builder) ver(re *regexp.Regexp) string {
	v := b.p.Version
	if !validSegment(v) || !re.MatchString(v) {
		b.err = ErrUnsafe
		return ""
	}
	return v
}

// base is "https://<host>/api/v4/projects/<id>/packages".
func (b *builder) base() string {
	if !validHost(b.host) || b.p.ProjectID <= 0 {
		b.err = ErrUnsafe
		return ""
	}
	return "https://" + b.host + "/api/v4/projects/" + strconv.Itoa(b.p.ProjectID) + "/packages"
}

// seg returns v when it is one safe path segment.
func (b *builder) seg(v string) string {
	if !validSegment(v) {
		b.err = ErrUnsafe
		return ""
	}
	return v
}

// path returns v when it is a safe "/"-separated path.
func (b *builder) path(v string) string {
	if !validPath(v) {
		b.err = ErrUnsafe
		return ""
	}
	return v
}

func (b *builder) fail() { b.err = ErrUnsafe }
