package model

// Scope says where a registry or package listing looks: one project or a
// group (subgroups included). Path is the full path.
type Scope struct {
	Path  string
	Group bool
}
