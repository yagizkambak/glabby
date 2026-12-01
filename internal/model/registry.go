package model

import "time"

// ImageRepository is one container image repository of a project.
type ImageRepository struct {
	ID          string // GraphQL global id, used to list the tags
	Name        string // path below the project; the project's last segment for the root repository
	Location    string // address people pull from, as the server reports it
	Cleanup     string // expiration policy cleanup status, lower case
	ProjectPath string
	Tags        int // clamped to >= 0; gitlab.com stops counting at 10000
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ImageTag is one tag of an image repository.
type ImageTag struct {
	Name        string
	Digest      string // "sha256:" plus 64 hex characters, or ""
	Revision    string // short git revision, hex only
	Kind        string // "multi-arch", "image" or "-"
	Size        int64  // bytes; -1 when the server does not know
	PublishedAt time.Time
}
