package registry

import (
	"errors"
	"strings"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

const (
	colGap = 1
	// boxLines is the detail box: two borders and six rows.
	boxLines = 8
	// legendMinWidth is the width above which the filter line shows its keys.
	legendMinWidth = 100
	none           = "-"
)

// errText renders a load error: the server's refusal gets the plain words,
// "container registry is disabled for this project" is its own text.
func errText(err error) string {
	if gitlab.StatusCode(err) == 403 || errors.Is(err, gitlab.ErrNoAccess) {
		return "insufficient permissions"
	}
	return ui.ErrText(err)
}

// errOutside is why a pull command is not offered: the address the server
// gave is not inside the project that was asked for.
var errOutside = errors.New("address outside this project: copy disabled")

// inside reports whether the server's location of a repository lies inside
// scope: its path (after the host) is the project's path or below it. GitLab
// lower-cases locations. For a group the repository's own project must be
// inside the group. The host cannot be checked: registry_host pins it.
func inside(location string, scope model.Scope, projectPath string) bool {
	i := strings.IndexByte(location, '/')
	if i < 0 {
		return false
	}
	root := strings.ToLower(scope.Path)
	if scope.Group {
		root = strings.ToLower(projectPath)
		if !strings.HasPrefix(root, strings.ToLower(scope.Path)+"/") {
			return false
		}
	}
	path := strings.ToLower(location[i+1:])
	return root != "" && (path == root || strings.HasPrefix(path, root+"/"))
}
