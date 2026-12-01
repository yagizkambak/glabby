package filedialog

import (
	"context"
	"io"
	"strconv"

	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

// Target is the job whose artifacts the dialog offers.
type Target struct {
	Project, JobName string
	JobID            int
	Status           model.Status
	Bridge           bool
}

// Artifacts is the source for a job's artifact files. A bridge or a missing
// job has no List: Open shows the Empty toast (after the cancel question).
func Artifacts(deps ui.Deps, t Target) Source {
	s := Source{
		Title: "Download artifact", Subject: "#" + strconv.Itoa(t.JobID), Lead: t.JobName, Status: t.Status,
		NoteHead: "EXPIRES", ShowType: true, Loading: "loading artifacts…", Empty: "no artifacts",
	}
	switch {
	case t.Bridge:
		s.Empty = "bridge jobs have no artifacts"
		return s
	case t.JobID <= 0:
		return s
	}
	s.List = func(ctx context.Context) ([]Item, error) {
		arts, err := deps.Client.ListJobArtifacts(ctx, t.Project, t.JobID)
		items := make([]Item, len(arts))
		for i, a := range arts {
			items[i] = artifactItem(deps, t, a)
		}
		return items, err
	}
	return s
}

func artifactItem(deps ui.Deps, t Target, a model.Artifact) Item {
	client, project, id := deps.Client, t.Project, t.JobID
	return Item{
		Req: download.Request{
			File: download.ArtifactFile(deps.Context.Host, project, t.JobName, id, a),
			Open: func(ctx context.Context, limit int64) (rc io.ReadCloser, size int64, err error) {
				s, err := client.DownloadArtifact(ctx, project, id, a, limit)
				return s.Body, s.Size, err
			},
		},
		Type:     a.Type,
		ExpireAt: a.ExpireAt,
	}
}
