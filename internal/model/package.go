package model

import "time"

// Package is one package version of a project's package registry. It
// is filled from the server; every text field is textsafe at decode.
type Package struct {
	ID, Name, Version, Type, Status, StatusText string // Type lower-case, Status "default", "error", ...
	CreatedAt                                   time.Time
	Tags                                        []string
	PipelineIID                                 int
	Ref, Author                                 string
	ProjectID                                   int
	ProjectPath                                 string
}

// PackageVersion is another version of the same package name.
type PackageVersion struct {
	ID, Version string
	CreatedAt   time.Time
}

// PackageFile is one file of a package. SHA256 is the listed checksum,
// trimmed, lower-cased, safe to draw and at most 128 bytes, or "" when the
// server lists none. A malformed value is kept on purpose: the download then
// fails with a checksum mismatch instead of skipping the check.
type PackageFile struct {
	ID      int
	Name    string
	Size    int64
	SHA256  string
	Channel string
}

// PackageDetails is a package with its versions (newest first) and files.
// More* tell that the server holds more than the 100 listed.
type PackageDetails struct {
	Package                 Package
	Versions                []PackageVersion
	Files                   []PackageFile
	MoreVersions, MoreFiles bool
}
