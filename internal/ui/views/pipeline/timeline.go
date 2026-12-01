package pipeline

import (
	"fmt"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

const (
	tlGutterW        = 1
	tlStageW         = 7
	tlNameW          = 15
	tlDepW           = 1
	tlDurW           = 8
	tlMinNameW       = 8
	tlMinBarW        = 8
	tlWaitWidth      = 3
	minTimelineScale = 2 * time.Minute
	scaleHeadroom    = 1.15
)

var axisSteps = []time.Duration{
	30 * time.Second,
	time.Minute,
	5 * time.Minute,
	10 * time.Minute,
	30 * time.Minute,
	time.Hour,
	2 * time.Hour,
	6 * time.Hour,
}

type timelineItem struct {
	job       model.Job
	stage     string
	qStart    time.Duration
	runStart  time.Duration
	runEnd    time.Duration
	elapsed   time.Duration
	waiting   bool
	waitStart time.Duration
}

type timelineRow struct {
	isSep      bool
	stageLabel string
	item       timelineItem
	jobIdx     int
}

type barCellKind uint8

const (
	barEmpty barCellKind = iota
	barQueued
	barRun
	barWait
	barNow
)

func pipelineIsRunning(s model.Status) bool {
	return !s.Terminal() && s != model.StatusManual
}

func isWaitingJob(j model.Job) bool {
	if !j.StartedAt.IsZero() || j.Duration > 0 || j.QueuedDuration > 0 {
		return false
	}
	switch j.Status {
	case model.StatusManual, model.StatusCreated, model.StatusPending,
		model.StatusWaitingForResource, model.StatusPreparing, model.StatusScheduled:
		return true
	}
	return false
}

// liveDuration is j's duration, extended to now while the job is running.
// running says whether the pipeline is still live, so a stale snapshot of a
// finished pipeline keeps the recorded duration.
func liveDuration(j model.Job, running bool, now time.Time) time.Duration {
	d := max(j.Duration, 0)
	if running && j.Status == model.StatusRunning && !j.StartedAt.IsZero() && now.After(j.StartedAt) {
		d = max(d, now.Sub(j.StartedAt))
	}
	return d
}

// buildTimeline computes relative [qStart, runStart, runEnd] intervals for all
// jobs in stage order, plus waiting-placeholder offsets for manual and
// not-yet-started jobs. When at least one job has a real StartedAt timestamp,
// offsets are anchored at the earliest queue/start time; otherwise stages fall
// back to sequential offsets so synthetic fixtures still render cleanly.
func buildTimeline(stages []model.Stage, running bool, now time.Time) (items []timelineItem, span, nowOffset time.Duration) {
	if b := timeBounds(stages, running, now); b.ok {
		items, span = placeAbsolute(stages, b, running, now)
	} else {
		items, span = placeSequential(stages)
	}
	if running {
		nowOffset = span
		for i := range items {
			items[i].stretchTo(nowOffset)
		}
	}
	return items, span, nowOffset
}

// stretchTo extends a started, running job's bar to the now line.
func (it *timelineItem) stretchTo(nowOffset time.Duration) {
	j := it.job
	if j.Status != model.StatusRunning || (j.StartedAt.IsZero() && j.Duration <= 0) {
		return
	}
	it.runEnd = max(it.runEnd, nowOffset)
	if it.elapsed == 0 && it.runEnd > it.runStart {
		it.elapsed = it.runEnd - it.runStart
	}
}

// timeSpan is the earliest queue time and the latest end of the started jobs.
type timeSpan struct {
	min, max time.Time
	ok       bool
}

func (s *timeSpan) add(from, to time.Time) {
	if !s.ok {
		s.min, s.max, s.ok = from, to, true
		return
	}
	if from.Before(s.min) {
		s.min = from
	}
	if to.After(s.max) {
		s.max = to
	}
}

// timeBounds spans every job that has a StartedAt timestamp.
func timeBounds(stages []model.Stage, running bool, now time.Time) timeSpan {
	var b timeSpan
	for _, st := range stages {
		for _, j := range st.Jobs {
			if j.StartedAt.IsZero() {
				continue
			}
			b.add(j.StartedAt.Add(-max(j.QueuedDuration, 0)), j.StartedAt.Add(liveDuration(j, running, now)))
		}
	}
	return b
}

// placement carries what positions one job on the absolute time axis.
type placement struct {
	origin  time.Time
	running bool
	now     time.Time
	endOf   map[string]time.Duration // end offset of each placed job, for waiting jobs' needs
}

func waitingItem(j model.Job, stage string, endOf map[string]time.Duration, base time.Duration) timelineItem {
	return timelineItem{job: j, stage: stage, waiting: true, waitStart: waitingStart(j, endOf, base)}
}

// end is where the job's bar stops, or where its placeholder starts.
func (it timelineItem) end() time.Duration {
	if it.waiting {
		return it.waitStart
	}
	return it.runEnd
}

// item positions j relative to the origin; jobs not started yet sit at prevStageEnd.
func (p placement) item(j model.Job, stage string, prevStageEnd time.Duration) timelineItem {
	switch {
	case isWaitingJob(j):
		return waitingItem(j, stage, p.endOf, prevStageEnd)
	case j.StartedAt.IsZero():
		return timelineItem{job: j, stage: stage, qStart: prevStageEnd, runStart: prevStageEnd, runEnd: prevStageEnd}
	}
	qs := max(j.StartedAt.Add(-max(j.QueuedDuration, 0)).Sub(p.origin), 0)
	rs := max(j.StartedAt.Sub(p.origin), qs)
	dur := liveDuration(j, p.running, p.now)
	return timelineItem{job: j, stage: stage, qStart: qs, runStart: rs, runEnd: max(rs+dur, rs), elapsed: dur}
}

// placeAbsolute anchors every job at its real timestamps.
func placeAbsolute(stages []model.Stage, b timeSpan, running bool, now time.Time) (items []timelineItem, span time.Duration) {
	p := placement{origin: b.min, running: running, now: now, endOf: map[string]time.Duration{}}
	var prevStageEnd time.Duration
	for _, st := range stages {
		stageEnd := prevStageEnd
		for _, j := range st.Jobs {
			it := p.item(j, st.Name, prevStageEnd)
			p.endOf[j.Name] = it.end()
			if !it.waiting {
				stageEnd = max(stageEnd, it.runEnd)
			}
			items = append(items, it)
		}
		prevStageEnd = stageEnd
	}
	span = max(b.max.Sub(b.min), prevStageEnd)
	if running && now.After(b.min) {
		span = max(span, now.Sub(b.min))
	}
	if span <= 0 {
		span = time.Second
	}
	return items, span
}

// placeSequential lays stages one after another, each as long as its slowest job.
func placeSequential(stages []model.Stage) (items []timelineItem, span time.Duration) {
	endOf := map[string]time.Duration{}
	var cursor time.Duration
	for _, st := range stages {
		var stageMax time.Duration
		for _, j := range st.Jobs {
			it := sequentialItem(j, st.Name, endOf, cursor)
			endOf[j.Name] = it.end()
			if !it.waiting {
				stageMax = max(stageMax, it.runEnd-it.qStart)
			}
			items = append(items, it)
		}
		cursor += stageMax
	}
	return items, max(cursor, time.Second)
}

func sequentialItem(j model.Job, stage string, endOf map[string]time.Duration, cursor time.Duration) timelineItem {
	if isWaitingJob(j) {
		return waitingItem(j, stage, endOf, cursor)
	}
	rs := cursor + max(j.QueuedDuration, 0)
	dur := max(j.Duration, 0)
	return timelineItem{job: j, stage: stage, qStart: cursor, runStart: rs, runEnd: rs + dur, elapsed: dur}
}

func waitingStart(j model.Job, endOf map[string]time.Duration, prevStageEnd time.Duration) time.Duration {
	if len(j.Needs) == 0 {
		return prevStageEnd
	}
	var best time.Duration
	found := false
	for _, n := range j.Needs {
		if t, ok := endOf[n]; ok {
			if !found || t > best {
				best = t
				found = true
			}
		}
	}
	if !found {
		return prevStageEnd
	}
	return best
}

func ceilDuration(d, step time.Duration) time.Duration {
	if step <= 0 {
		return d
	}
	rem := d % step
	if rem == 0 {
		return d
	}
	return d + step - rem
}

func fmtAxisLabel(d time.Duration) string {
	s := int(d.Seconds())
	if s <= 0 {
		return "0s"
	}
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}
	if s < 3600 {
		m, rem := s/60, s%60
		if rem == 0 {
			return fmt.Sprintf("%dm", m)
		}
		return fmt.Sprintf("%dm%02d", m, rem)
	}
	h, m := s/3600, (s%3600)/60
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh%02d", h, m)
}

func tickCol(d, scale time.Duration, barW int) int {
	if barW <= 1 || scale <= 0 {
		return 0
	}
	c := int(float64(d) / float64(scale) * float64(barW-1))
	return min(max(c, 0), barW-1)
}

func axisLabelsFit(scale, step time.Duration, barW int) bool {
	if barW < 2 || step <= 0 || scale <= 0 {
		return true
	}
	n := int(scale / step)
	prevEnd := -1
	for k := 0; k <= n; k++ {
		lbl := fmtAxisLabel(time.Duration(k) * step)
		col := tickCol(time.Duration(k)*step, scale, barW)
		start := min(col, max(barW-len(lbl), 0))
		if k > 0 && start < prevEnd+1 {
			return false
		}
		if start+len(lbl) > barW {
			return false
		}
		prevEnd = start + len(lbl)
	}
	return true
}

// timelineScaleAndStep computes scale = max(span*1.15, 2m) rounded up to the
// finest step (30s, 1m, 5m, 10m, ...) whose axis labels do not collide in barW.
func timelineScaleAndStep(span time.Duration, barW int) (scale, step time.Duration) {
	raw := max(time.Duration(float64(span)*scaleHeadroom), minTimelineScale)
	for _, st := range axisSteps {
		sc := ceilDuration(raw, st)
		if axisLabelsFit(sc, st, barW) {
			return sc, st
		}
	}
	last := axisSteps[len(axisSteps)-1]
	return ceilDuration(raw, last), last
}
