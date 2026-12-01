package gitlab

import (
	"context"
	"os"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

func graphClient(t *testing.T, file string) Client {
	t.Helper()
	b, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	return serve(t, func() []byte { return b }, nil)
}

func TestGetPipelineGraphParses(t *testing.T) {
	c := graphClient(t, "graph.json")
	g, err := c.GetPipelineGraph(context.Background(), testProject, 212)
	if err != nil {
		t.Fatal(err)
	}
	if g.Pipeline.IID != 212 || g.Pipeline.Status != "running" || len(g.Stages) != 3 {
		t.Fatalf("graph %+v", g)
	}
	if g.Upstream == nil || g.Upstream.Project != "acme/shop/shop-parent" || g.Upstream.IID != 40 || g.Upstream.Status != "success" {
		t.Fatalf("upstream %+v", g.Upstream)
	}
	unit := g.Stages[1].Jobs[0]
	if len(unit.Needs) != 2 || unit.Needs[1] != "lint" || !unit.AllowFailure || unit.Stage != "test" || unit.Status != "running" {
		t.Fatalf("unit %+v", unit)
	}
	if g.Stages[0].Jobs[0].Duration != 30*time.Second || g.Stages[0].Status != "success" {
		t.Fatalf("build %+v", g.Stages[0])
	}
	br := g.Stages[2].Jobs[0]
	if !br.Bridge || br.Downstream == nil || br.Downstream.Project != "acme/shop/shop-child" || br.Downstream.IID != 7 || br.Downstream.ID != 2001 {
		t.Fatalf("bridge %+v", br)
	}
	if g.Stages[2].Jobs[1].ManualConfirm != "Deploy to prod?" || g.Stages[2].Jobs[1].Bridge {
		t.Fatalf("prod %+v", g.Stages[2].Jobs[1])
	}
	if len(g.Downstream) != 2 || g.Downstream[0].SourceJob != "trigger-child" {
		t.Fatalf("downstream %+v", g.Downstream)
	}
}

func TestGraphDownstreamInaccessible(t *testing.T) {
	c := graphClient(t, "graph.json")
	g, err := c.GetPipelineGraph(context.Background(), testProject, 212)
	if err != nil {
		t.Fatal(err)
	}
	d := g.Downstream[1]
	if !d.Unavailable || d.IID != 8 || d.SourceJob != "trigger-secret" || d.Project != "" || d.Status != "pending" {
		t.Fatalf("downstream %+v", d)
	}
	if g.Downstream[0].Unavailable {
		t.Fatal("accessible marked unavailable")
	}
}

func TestGraphJobIDsAreInts(t *testing.T) {
	c := graphClient(t, "graph.json")
	g, err := c.GetPipelineGraph(context.Background(), testProject, 212)
	if err != nil {
		t.Fatal(err)
	}
	if g.Stages[0].Jobs[0].ID != 101 || g.Stages[2].Jobs[0].ID != 103 || g.Pipeline.ID != 1428 {
		t.Fatalf("ids %+v", g)
	}
}

func TestGraphUnknownPipeline(t *testing.T) {
	c := graphClient(t, "graph_unknown.json")
	_, err := c.GetPipelineGraph(context.Background(), testProject, 999)
	if err == nil || err.Error() != "pipeline !999 not found" {
		t.Fatalf("err %v", err)
	}
}

func extendedGraphJobs(t *testing.T) (compile, unit, prod model.Job) {
	t.Helper()
	c := graphClient(t, "graph.json")
	g, err := c.GetPipelineGraph(context.Background(), testProject, 212)
	if err != nil {
		t.Fatal(err)
	}
	return g.Stages[0].Jobs[0], g.Stages[1].Jobs[0], g.Stages[2].Jobs[1]
}

func TestGetPipelineGraphExtendedFieldsCompile(t *testing.T) {
	compile, _, _ := extendedGraphJobs(t)
	wantStart := time.Date(2026, 11, 27, 9, 15, 2, 0, time.UTC)
	if !compile.Retryable || compile.Cancelable || compile.Playable {
		t.Fatalf("compile flags: retry=%v cancel=%v play=%v", compile.Retryable, compile.Cancelable, compile.Playable)
	}
	if !compile.StartedAt.Equal(wantStart) {
		t.Fatalf("compile startedAt %v, want %v", compile.StartedAt, wantStart)
	}
	if compile.QueuedDuration != 1825*time.Millisecond {
		t.Fatalf("compile queuedDuration %v, want 1.825s", compile.QueuedDuration)
	}
	if !compile.HasCoverage || compile.Coverage != 87.4 {
		t.Fatalf("compile coverage %v (has=%v)", compile.Coverage, compile.HasCoverage)
	}
	if compile.Runner != "docker-runner-1" || compile.FailureMessage != "" {
		t.Fatalf("compile runner=%q failure=%q", compile.Runner, compile.FailureMessage)
	}
	if len(compile.Artifacts) != 2 || compile.Artifacts[0] != "bin.zip" || compile.Artifacts[1] != "junit.xml" {
		t.Fatalf("compile artifacts %v", compile.Artifacts)
	}
}

func TestGetPipelineGraphExtendedFieldsUnit(t *testing.T) {
	_, unit, _ := extendedGraphJobs(t)
	if unit.Retryable || !unit.Cancelable || unit.Playable {
		t.Fatalf("unit flags: retry=%v cancel=%v play=%v", unit.Retryable, unit.Cancelable, unit.Playable)
	}
	if unit.QueuedDuration != 500*time.Millisecond {
		t.Fatalf("unit queuedDuration %v, want 500ms", unit.QueuedDuration)
	}
	if !unit.HasCoverage || unit.Coverage != 0 {
		t.Fatalf("unit zero coverage should set HasCoverage=true: %v %v", unit.HasCoverage, unit.Coverage)
	}
	if unit.Runner != "" || unit.FailureMessage != "script failure: exit code 1" {
		t.Fatalf("unit runner=%q failure=%q", unit.Runner, unit.FailureMessage)
	}
}

func TestGetPipelineGraphExtendedFieldsProd(t *testing.T) {
	_, _, prod := extendedGraphJobs(t)
	if prod.Retryable || prod.Cancelable || !prod.Playable {
		t.Fatalf("prod flags: retry=%v cancel=%v play=%v", prod.Retryable, prod.Cancelable, prod.Playable)
	}
	if !prod.StartedAt.IsZero() || prod.QueuedDuration != 0 || prod.HasCoverage || prod.Coverage != 0 || prod.Runner != "" || len(prod.Artifacts) != 0 {
		t.Fatalf("prod nullable fields not zero: %+v", prod)
	}
}

func TestGraphFailureMessageDropsHelpLink(t *testing.T) {
	c := graphClient(t, "graph_failure_link.json")
	g, err := c.GetPipelineGraph(context.Background(), testProject, 212)
	if err != nil {
		t.Fatal(err)
	}
	if got := g.Stages[1].Jobs[0].FailureMessage; got != "There has been a runner system failure, please try again" {
		t.Fatalf("FailureMessage = %q", got)
	}
}
