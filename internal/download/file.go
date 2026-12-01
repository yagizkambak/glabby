package download

import (
	"errors"
	"strconv"
	"strings"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// File is what to save and under which name.
type File struct {
	Key     string // identity for Saved: host, project, job or package, file
	Display string // server name, for the dialog and the progress
	Base    string // cleaned base name without extension
	Ext     string // from the allow-list
	Size    int64
	SHA256  string // as listed, compared in any case; "" skips the check, a malformed value fails it
}

// ArtifactFile is a job artifact: <project>-<job>-<id>[-<type>] with an
// extension from the artifact allow-list.
func ArtifactFile(host, project, job string, jobID int, a model.Artifact) File {
	return File{
		Key:     host + "\x00" + project + "\x00" + strconv.Itoa(jobID) + "\x00" + a.Type + "\x00" + a.Name,
		Display: a.Name,
		Base:    artifactBase(project, job, jobID, a.Type),
		Ext:     extension(a.Name, a.Type),
		Size:    a.Size,
		SHA256:  "",
	}
}

// PackageFile is a package file. It keeps its own name, reduced to
// [A-Za-z0-9._+-], because a renamed wheel or jar does not install; the
// extension must be on the allow-list (a package one included), else ".bin".
func PackageFile(host string, p model.Package, f model.PackageFile) File {
	ext := extensionIn(f.Name, packageAllowed)
	base := cleanPackage(strings.TrimSuffix(f.Name, ext)) // an unknown suffix stays in the name: x.exe becomes x.exe.bin
	if base == "" {
		base = "package-" + strconv.Itoa(f.ID)
	}
	return File{
		Key:     strings.Join([]string{host, strconv.Itoa(p.ProjectID), p.ID, strconv.Itoa(f.ID)}, "\x00"),
		Display: f.Name,
		Base:    fitBase(base),
		Ext:     ext,
		Size:    f.Size,
		SHA256:  f.SHA256,
	}
}

var errBadName = errors.New("invalid file name")

// valid is nil when the name is one the manager may create: a non-empty base
// that is already clean, not a reserved Windows name and within its cap, and
// an extension that is ".bin" or fully on an allow-list. The constructors
// guarantee this; the manager checks it again before it touches the disk.
func (f File) valid() error {
	b := f.Base
	ok := b != "" && len(b) <= maxPkgBase && isBaseStart(b[0]) && safeBase(b) == b && strings.Trim(b, pkgSafe) == "" &&
		(f.Ext == fallbackEx || f.Ext != "" && extensionIn(f.Ext, packageAllowed) == f.Ext)
	if !ok {
		return errBadName
	}
	return nil
}
