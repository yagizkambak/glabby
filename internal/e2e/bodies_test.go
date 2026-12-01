//go:build linux

package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type restRoute struct {
	method, name string
	re           *regexp.Regexp
}

func rr(method, name, re string) restRoute { return restRoute{method, name, regexp.MustCompile(re)} }

// restRoutes name the REST endpoints the app calls, first match wins.
var restRoutes = []restRoute{
	rr("GET", "scopes", `^/api/v4/personal_access_tokens/self$`),
	rr("GET", "oauthinfo", `^/oauth/token/info$`),
	rr("GET", "user", `^/api/v4/user$`),
	rr("GET", "trace", `^/api/v4/projects/.+/jobs/\d+/trace$`),
	rr("GET", "artifact", `^/api/v4/projects/.+/jobs/\d+/artifacts$`),
	rr("GET", "jobrest", `^/api/v4/projects/.+/jobs/\d+$`),
	rr("POST", "job-retry", `^/api/v4/projects/.+/jobs/\d+/retry$`),
	rr("POST", "job-cancel", `^/api/v4/projects/.+/jobs/\d+/cancel$`),
	rr("POST", "job-play", `^/api/v4/projects/.+/jobs/\d+/play$`),
	rr("POST", "pipe-retry", `^/api/v4/projects/.+/pipelines/\d+/retry$`),
	rr("POST", "pipe-cancel", `^/api/v4/projects/.+/pipelines/\d+/cancel$`),
	rr("GET", "pkgfile", `^/api/v4/projects/\d+/packages/.+/package_files/\d+/download$`),
	rr("GET", "protenv", `^/api/v4/projects/.+/protected_environments$`),
	rr("GET", "deployments", `^/api/v4/projects/.+/deployments$`),
	rr("GET", "runnerjobs", `^/api/v4/runners/\d+/jobs$`),
	rr("GET", "groups", `^/api/v4/groups$`),
	rr("GET", "subgroups", `^/api/v4/groups/.+/subgroups$`),
	rr("GET", "groupprojects", `^/api/v4/groups/.+/projects$`),
	rr("GET", "userprojects", `^/api/v4/users/\d+/projects$`),
	rr("GET", "projects", `^/api/v4/projects$`),
	rr("GET", "branches", `^/api/v4/projects/.+/repository/branches$`),
	rr("GET", "tags", `^/api/v4/projects/.+/repository/tags$`),
}

type gqlRoute struct{ name, needle string }

// gqlRoutes name the GraphQL operations by a distinctive piece of their query.
var gqlRoutes = []gqlRoute{
	{"gql:schema", "__type"},
	{"gql:serverinfo", "metadata {"},
	{"gql:inputs", "ciPipelineCreationInputs"},
	{"gql:graph", "pipeline(iid"},
	{"gql:mrs", "mergeRequests("},
	{"gql:envs", "environments(first"},
	{"gql:schedules", "pipelineSchedules("},
	{"gql:runners", "projectRunners"},
	{"gql:projjobs", "jobs(statuses"},
	{"gql:artifacts", "artifacts { nodes"},
	{"gql:pkgdetail", "package(id"},
	{"gql:pkgs", "packages(first"},
	{"gql:repos", "containerRepositories("},
	{"gql:tags", "containerRepository(id"},
	{"gql:pipelines", "pipelines(first"}, // last: package and MR queries select pipelines too
}

// fixture reads a recorded gitlab.com response of internal/gitlab.
func fixture(name string) []byte {
	b, err := os.ReadFile(filepath.Join("..", "gitlab", "testdata", name))
	if err != nil {
		panic(err)
	}
	return b
}

// friendlyFiles maps a route to the fixture that answers it.
var friendlyFiles = map[string]string{
	"gql:serverinfo": "server_info.json", "gql:graph": "graph.json", "gql:pipelines": "pipelines.json",
	"gql:mrs": "mergerequests.json", "gql:envs": "environments.json", "gql:schedules": "schedules.json",
	"gql:runners": "runners_graphql.json", "gql:projjobs": "project_jobs.json", "gql:artifacts": "job_artifacts.json",
	"gql:pkgdetail": "package_details.json", "gql:pkgs": "packages_project.json", "gql:repos": "registry_repos_project.json",
	"gql:tags": "registry_tags.json", "gql:inputs": "inputs.json",
	"user": "user_rest.json", "jobrest": "job_rest.json", "job-retry": "job_rest.json", "job-cancel": "job_rest.json",
	"job-play": "job_rest.json", "pipe-retry": "pipeline_rest.json", "pipe-cancel": "pipeline_rest.json",
	"protenv": "protected_environments.json", "deployments": "deployments.json", "runnerjobs": "runner_jobs.json",
	"groups": "groups.json", "projects": "projects.json", "groupprojects": "projects.json", "userprojects": "projects.json",
}

// friendlyTrace is a job log with two sections, colours and a section marker.
const friendlyTrace = "section_start:1700000000:step_script\r\x1b[0K\x1b[36;1mRunning the script\x1b[0;m\n" +
	"hello from the fixture log\nsection_end:1700000001:step_script\r\x1b[0K\n"

// friendly answers a route like a healthy GitLab does.
func friendly(route string, w http.ResponseWriter, r *http.Request, _ []byte) {
	switch {
	case route == "scopes":
		jsonOK(w, []byte(`{"id":1,"name":"e2e","scopes":["api"],"active":true}`))
	case route == "gql:schema":
		jsonOK(w, []byte(`{"errors":[{"message":"Field '__type' doesn't exist on type 'Query'"}]}`))
	case route == "trace":
		serveTrace(w, r, friendlyTrace)
	case route == "artifact" || route == "pkgfile":
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("PK-fixture-bytes"))
	case route == "branches" || route == "tags" || route == "subgroups":
		jsonOK(w, []byte("[]"))
	case friendlyFiles[route] != "":
		jsonOK(w, fixture(friendlyFiles[route]))
	default:
		http.NotFound(w, r)
	}
}

func jsonOK(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// serveTrace answers a Range request for the job log like GitLab does.
func serveTrace(w http.ResponseWriter, r *http.Request, trace string) {
	w.Header().Set("Content-Type", "text/plain")
	off := 0
	if v, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok {
		off, _ = strconv.Atoi(strings.TrimSuffix(v, "-"))
	}
	switch {
	case off <= 0:
		_, _ = w.Write([]byte(trace))
	case off >= len(trace):
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	default:
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(trace)-1, len(trace)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte(trace[off:]))
	}
}
