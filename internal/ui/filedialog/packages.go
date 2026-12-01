package filedialog

import (
	"context"
	"io"
	"regexp"

	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

// shaChars is how many hex characters of a SHA-256 the dialog shows.
const shaChars = 12

var sumRE = regexp.MustCompile(`^[a-f0-9]{64}$`)

// ValidSum reports whether s is a SHA-256 in lower-case hex: the only form
// that is drawn or copied. The raw value still goes to the download check,
// so a malformed one fails with a checksum mismatch.
func ValidSum(s string) bool { return sumRE.MatchString(s) }

// SumNote is the SHA-256 column: its first shaChars characters, "-" when s is not valid hex.
func SumNote(s string) string {
	if !ValidSum(s) {
		return "-"
	}
	return s[:shaChars]
}

// Opener starts the transfer of one package file.
type Opener func(f model.PackageFile) func(ctx context.Context, limit int64) (io.ReadCloser, int64, error)

// Packages is the source for the files of package p; sel is the row selected
// first. open starts the transfer of a file (the packages client).
func Packages(deps ui.Deps, p model.Package, files []model.PackageFile, sel int, open Opener) Source {
	items := make([]Item, len(files))
	for i, f := range files {
		note := SumNote(f.SHA256)
		items[i] = Item{
			Req:  download.Request{File: download.PackageFile(deps.Context.Host, p, f), Open: open(f)},
			Note: note,
		}
	}
	return Source{
		Title: "Download file", Subject: p.Name + " " + p.Version, NoteHead: "SHA-256",
		Items: items, Empty: "no files", Select: sel,
	}
}
