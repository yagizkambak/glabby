package gitlab_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

func TestDownloadArtifactErrTextHasNoURL(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	target := dead.URL + "/blob?X-Amz-Signature=sekret"
	dead.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c, err := gitlab.New(srv.URL, "tok", gitlab.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.DownloadArtifact(context.Background(), "g/p", 7, model.Artifact{Type: "archive", Size: 5}, 100)
	got := ui.ErrText(err)
	for _, bad := range []string{"sekret", "X-Amz", "127.0.0.1", "http"} {
		if strings.Contains(got, bad) {
			t.Fatalf("ErrText %q contains %q", got, bad)
		}
	}
}
