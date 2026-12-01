package gitlab

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/time/rate"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// jsonBomb is far more array elements than any limit allows.
var jsonBomb = "[" + strings.Repeat("{},", 3<<20) + "{}]"

func fastClient(t *testing.T, h http.HandlerFunc) Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := newTestClient(t, srv)
	raw(c).transport.Limiter = rate.NewLimiter(rate.Inf, 0)
	return c
}

func wantLimitError(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), errTooManyItems.text) {
		t.Fatalf("err = %v, want %q", err, errTooManyItems.text)
	}
}

// Writes answer 201 or 202: the guard holds for every success status.
func TestGuardHoldsForEverySuccessStatus(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusCreated, http.StatusAccepted} {
		c := fastClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, jsonBomb)
		})
		_, err := c.CreatePipeline(context.Background(), "g/p", model.CreatePipelineRequest{Ref: "main"})
		wantLimitError(t, err)
	}
}

// Downloads set their own cap and are not JSON: the bytes stream through even
// when they look like a list of a million items.
func TestRawEndpointsStreamPastTheJSONLimits(t *testing.T) {
	c := fastClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, jsonBomb) })
	ctx := context.Background()
	if data, _, err := c.JobTrace(ctx, "g/p", 1, 0); err != nil || len(data) != len(jsonBomb) {
		t.Fatalf("trace: %d bytes, err = %v", len(data), err)
	}
	opens := map[string]func() (ArtifactStream, error){
		"artifact": func() (ArtifactStream, error) {
			return c.DownloadArtifact(ctx, "g/p", 1, model.Artifact{Type: "archive"}, 64<<20)
		},
		"package file": func() (ArtifactStream, error) {
			return c.DownloadPackageFile(ctx, model.Package{ID: "gid://gitlab/Packages::Package/7", ProjectID: 1}, model.PackageFile{ID: 2}, 64<<20)
		},
	}
	for name, open := range opens {
		s, err := open()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		n, err := io.Copy(io.Discard, s.Body)
		_ = s.Body.Close()
		if err != nil || n != int64(len(jsonBomb)) {
			t.Fatalf("%s: %d bytes, err = %v", name, n, err)
		}
	}
}

// A new endpoint is guarded without marking it, and the Content-Type does not
// matter: a hostile server picks it.
func TestGuardDoesNotDependOnContentType(t *testing.T) {
	for _, ct := range []string{"application/json", "text/plain", "text/html", ""} {
		c := fastClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", ct)
			_, _ = io.WriteString(w, jsonBomb)
		})
		_, err := c.CurrentUser(context.Background())
		wantLimitError(t, err)
	}
}

// A redirected answer is guarded like any other.
func TestGuardFollowsSameOriginRedirects(t *testing.T) {
	c := fastClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/final" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, jsonBomb)
	})
	_, err := c.ListGroups(context.Background(), "", "")
	wantLimitError(t, err)
}

// The OAuth fallback of TokenScopes decodes with encoding/json directly.
func TestTokenInfoAnswerIsGuarded(t *testing.T) {
	c := fastClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/oauth/token/info") {
			_, _ = io.WriteString(w, `{"scope":[`+strings.Repeat(`"a",`, 1<<20)+`"b"]}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"message":"401 Unauthorized"}`)
	})
	_, err := c.TokenScopes(context.Background())
	wantLimitError(t, err)
}

// A body that ends cleanly or fails for another reason keeps its own error
// text: the guard only adds its own for a limit.
func TestGuardLeavesOtherFailuresAlone(t *testing.T) {
	c := fastClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = io.WriteString(w, `[{}`)
	})
	_, err := c.ListGroups(context.Background(), "", "")
	if err == nil || strings.Contains(err.Error(), errTooManyItems.text) {
		t.Fatalf("err = %v", err)
	}
}

// Legitimate big answers pass through the client: a pipeline of 2000 jobs with
// 20 needs each is GraphQL (its own class), a page of projects is REST.
func TestLargeLegitimateAnswersReachTheDecoder(t *testing.T) {
	graph := largeGraphBody(2000)
	c := fastClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(graph) })
	g, err := c.GetPipelineGraph(context.Background(), "g/p", 1)
	if isLimitErr(err) {
		t.Fatalf("GraphQL class refused a pipeline of 2000 jobs: %v", err)
	}
	if err != nil || len(g.Stages) != 1 {
		t.Fatalf("graph: %d stages, err = %v", len(g.Stages), err)
	}

	page := `[` + strings.TrimSuffix(strings.Repeat(`{"id":1,"name":"p","path_with_namespace":"g/p","topics":["a","b"],"namespace":{"id":1}},`, 100), ",") + `]`
	c = fastClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, page) })
	ps, err := c.ListUserProjects(context.Background(), 1, "")
	if err != nil || len(ps.Items) != 100 {
		t.Fatalf("REST page of 100: %d items, err = %v", len(ps.Items), err)
	}
}

// Each API is checked with its own class: 1001 items are too many for a REST
// list and fine for a GraphQL connection.
func TestEachAPIUsesItsOwnLimits(t *testing.T) {
	list := "[" + strings.Repeat("{},", restLimits.array) + "{}]"
	c := fastClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/api/graphql") {
			_, _ = io.WriteString(w, `{"data":{"project":{"pipelines":{"nodes":`+list+`}}}}`)
			return
		}
		_, _ = io.WriteString(w, list)
	})
	_, err := c.ListGroups(context.Background(), "", "")
	wantLimitError(t, err)
	if _, err := c.ListPipelines(context.Background(), "g/p", ListPipelinesOptions{}); isLimitErr(err) {
		t.Fatalf("GraphQL: %v", err)
	}
}

// The text says which limit was passed.
func TestDeepAnswersHaveTheirOwnText(t *testing.T) {
	c := fastClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, strings.Repeat("[", 1000)) })
	_, err := c.ListGroups(context.Background(), "", "")
	if err == nil || !strings.Contains(err.Error(), errTooDeep.text) || strings.Contains(err.Error(), errTooManyItems.text) {
		t.Fatalf("err = %v, want %q", err, errTooDeep.text)
	}
}
