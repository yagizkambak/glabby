package pipeline

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func job(name string, needs ...string) model.Job { return model.Job{Name: name, Needs: needs} }

func names(layers [][]model.Job) [][]string {
	out := make([][]string, len(layers))
	for i, l := range layers {
		for _, j := range l {
			out[i] = append(out[i], j.Name)
		}
	}
	return out
}

func TestNeedsLayers(t *testing.T) {
	tests := []struct {
		name   string
		stages []model.Stage
		want   [][]string
	}{
		{"no needs", []model.Stage{
			{Name: "build", Jobs: []model.Job{job("a"), job("b")}},
			{Name: "test", Jobs: []model.Job{job("c")}},
			{Name: "deploy", Jobs: []model.Job{job("d")}},
		}, [][]string{{"a", "b"}, {"c"}, {"d"}}},
		{"chained needs", []model.Stage{
			{Name: "s1", Jobs: []model.Job{job("a")}},
			{Name: "s2", Jobs: []model.Job{job("b", "a")}},
			{Name: "s3", Jobs: []model.Job{job("c", "b")}},
		}, [][]string{{"a"}, {"b"}, {"c"}}},
		{"needs across stages", []model.Stage{
			{Name: "build", Jobs: []model.Job{job("a"), job("slow")}},
			{Name: "test", Jobs: []model.Job{job("t", "a")}},
			{Name: "deploy", Jobs: []model.Job{job("d", "t", "a")}},
		}, [][]string{{"a", "slow"}, {"t"}, {"d"}}},
		{"job without needs after a needs-only chain", []model.Stage{
			{Name: "s1", Jobs: []model.Job{job("a")}},
			{Name: "s2", Jobs: []model.Job{job("b", "a")}},
			{Name: "s3", Jobs: []model.Job{job("c", "b"), job("lint")}},
		}, [][]string{{"a"}, {"b"}, {"c", "lint"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := names(NeedsLayers(tc.stages)); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTimelineScaleAndAxisWidths(t *testing.T) {
	spans := []time.Duration{
		30 * time.Second,
		95 * time.Second,
		3 * time.Minute,
		10 * time.Minute,
		45 * time.Minute,
		2 * time.Hour,
	}
	for _, span := range spans {
		for _, barW := range []int{40, 60, 120} {
			t.Run(fmt.Sprintf("%v/%d", span, barW), func(t *testing.T) { checkAxis(t, span, barW) })
		}
	}
}

func checkAxis(t *testing.T, span time.Duration, barW int) {
	t.Helper()
	scale, step := timelineScaleAndStep(span, barW)
	minScale := max(time.Duration(float64(span)*scaleHeadroom), minTimelineScale)
	if scale < minScale {
		t.Fatalf("scale %v < minScale %v", scale, minScale)
	}
	if scale%step != 0 {
		t.Fatalf("scale %v not a multiple of step %v", scale, step)
	}
	if !axisLabelsFit(scale, step, barW) {
		t.Fatalf("labels collide for scale=%v step=%v", scale, step)
	}
	lblRow, axisRow := renderTimelineAxis(scale, step, barW, false, -1)
	if got := ansi.StringWidth(lblRow); got != barW {
		t.Fatalf("labelRow width %d != %d", got, barW)
	}
	if got := ansi.StringWidth(axisRow); got != barW {
		t.Fatalf("axisRow width %d != %d", got, barW)
	}
	if !strings.HasPrefix(uitest.Strip(lblRow), "0s") {
		t.Fatalf("labelRow must start with 0s: %q", uitest.Strip(lblRow))
	}
}
