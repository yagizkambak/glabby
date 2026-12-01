package gitlab

import (
	"context"
	"strconv"

	gl "gitlab.com/gitlab-org/api/client-go"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const (
	pickerPageSize   = 50
	searchResultSize = 20
	guestAccessLevel = gl.GuestPermissions
)

func pageListOptions(page string) gl.ListOptions {
	n, err := strconv.ParseInt(page, 10, 64)
	if err != nil || n < 1 {
		n = 1
	}
	return gl.ListOptions{Page: n, PerPage: pickerPageSize}
}

func nextPage(resp *gl.Response) string {
	if resp == nil || resp.NextPage == 0 {
		return ""
	}
	return strconv.FormatInt(resp.NextPage, 10)
}

func (c *client) ListGroups(ctx context.Context, parent, page string) (model.Page[model.Group], error) {
	lo := pageListOptions(page)
	var (
		gs   []*gl.Group
		resp *gl.Response
		err  error
	)
	if parent == "" {
		gs, resp, err = c.rest.Groups.ListGroups(&gl.ListGroupsOptions{
			ListOptions:    lo,
			TopLevelOnly:   gl.Ptr(true),
			MinAccessLevel: gl.Ptr(guestAccessLevel),
		}, gl.WithContext(ctx))
	} else {
		gs, resp, err = c.rest.Groups.ListSubGroups(parent, &gl.ListSubGroupsOptions{ListOptions: lo}, gl.WithContext(ctx))
	}
	if err != nil {
		return model.Page[model.Group]{}, err
	}
	out := make([]model.Group, 0, len(gs))
	for _, g := range gs {
		if g == nil {
			continue
		}
		out = append(out, model.Group{ID: int(g.ID), FullPath: textsafe.Text(g.FullPath), Name: textsafe.Text(g.Name)})
	}
	return model.Page[model.Group]{Items: out, Next: nextPage(resp)}, nil
}

func (c *client) ListGroupProjects(ctx context.Context, group, page string) (model.Page[model.Project], error) {
	ps, resp, err := c.rest.Groups.ListGroupProjects(group, &gl.ListGroupProjectsOptions{
		ListOptions:      pageListOptions(page),
		IncludeSubGroups: gl.Ptr(false),
		OrderBy:          gl.Ptr("last_activity_at"),
		Archived:         gl.Ptr(false),
	}, gl.WithContext(ctx))
	if err != nil {
		return model.Page[model.Project]{}, err
	}
	return model.Page[model.Project]{Items: toProjects(ps), Next: nextPage(resp)}, nil
}

// ListUserProjects lists the projects of a user's personal namespace (the
// browse tree's "personal" row); userID is the numeric id from CurrentUser.
func (c *client) ListUserProjects(ctx context.Context, userID int, page string) (model.Page[model.Project], error) {
	ps, resp, err := c.rest.Projects.ListUserProjects(userID, &gl.ListProjectsOptions{
		ListOptions: pageListOptions(page),
		OrderBy:     gl.Ptr("last_activity_at"),
		Archived:    gl.Ptr(false),
	}, gl.WithContext(ctx))
	if err != nil {
		return model.Page[model.Project]{}, err
	}
	return model.Page[model.Project]{Items: toProjects(ps), Next: nextPage(resp)}, nil
}

func (c *client) SearchProjects(ctx context.Context, query string) ([]model.Project, error) {
	ps, _, err := c.rest.Projects.ListProjects(&gl.ListProjectsOptions{
		ListOptions:      gl.ListOptions{Page: 1, PerPage: searchResultSize},
		Membership:       gl.Ptr(true),
		Simple:           gl.Ptr(true),
		Search:           gl.Ptr(query),
		SearchNamespaces: gl.Ptr(true),
		OrderBy:          gl.Ptr("last_activity_at"),
	}, gl.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	return toProjects(ps), nil
}

func toProjects(ps []*gl.Project) []model.Project {
	out := make([]model.Project, 0, len(ps))
	for _, p := range ps {
		if p == nil {
			continue
		}
		mp := model.Project{ID: int(p.ID), FullPath: textsafe.Text(p.PathWithNamespace), Name: textsafe.Text(p.Name), Description: textsafe.Text(p.Description)}
		if p.LastActivityAt != nil {
			mp.LastActivity = *p.LastActivityAt
		}
		out = append(out, mp)
	}
	return out
}
