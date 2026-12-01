package ratelimit

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func TestHistoryMinutesRoll(t *testing.T) {
	c := &clock{t: time.Unix(6000, 0)}
	h := &History{Now: c.now}
	h.RecordRequest()
	h.RecordRequest()
	c.t = c.t.Add(time.Minute)
	h.RecordRequest()
	m := h.Minutes()
	if m[59] != 1 || m[58] != 2 {
		t.Fatalf("minutes tail = %v", m[55:])
	}
	// An idle gap shifts the chart without recording.
	c.t = c.t.Add(3 * time.Minute)
	m = h.Minutes()
	if m[59] != 0 || m[56] != 1 || m[55] != 2 {
		t.Fatalf("after gap = %v", m[50:])
	}
	// A backward clock jump resets the chart.
	c.t = c.t.Add(-10 * time.Minute)
	h.RecordRequest()
	if m = h.Minutes(); m[59] != 1 || m[58] != 0 {
		t.Fatalf("after backward jump = %v", m[55:])
	}
	c.t = c.t.Add(10 * time.Minute)
	// Past 60 minutes everything is gone.
	c.t = c.t.Add(2 * time.Hour)
	h.RecordRequest()
	m = h.Minutes()
	sum := 0
	for _, n := range m {
		sum += n
	}
	if sum != 1 || m[59] != 1 {
		t.Fatalf("after long gap = %v", m)
	}
}

func TestHistoryEventsCapped(t *testing.T) {
	c := &clock{t: time.Unix(6000, 0)}
	h := &History{Now: c.now}
	for i := range 60 {
		h.RecordEvent("429", fmt.Sprint(i))
	}
	ev := h.Events()
	if len(ev) != 50 {
		t.Fatalf("len = %d", len(ev))
	}
	if ev[0].Detail != "59" || ev[49].Detail != "10" {
		t.Fatalf("order = %s ... %s", ev[0].Detail, ev[49].Detail)
	}
}

func TestTransportRecords429And5xx(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{
		resp(500, nil),
		resp(429, map[string]string{"Retry-After": "1"}),
		resp(200, map[string]string{"RateLimit-Limit": "100", "RateLimit-Remaining": "30", "RateLimit-Reset": "1764200000"}),
		resp(200, map[string]string{"RateLimit-Limit": "100", "RateLimit-Remaining": "90", "RateLimit-Reset": "1764200000"}),
	}}
	tr := newTransport(base, &slept)
	h := &History{Now: tr.Now}
	tr.History = h
	for range 3 {
		do(t, tr, http.MethodGet, "")
	}
	sum := 0
	for _, n := range h.Minutes() {
		sum += n
	}
	if sum != 4 {
		t.Fatalf("requests = %d", sum)
	}
	var kinds []string
	for _, e := range h.Events() {
		kinds = append(kinds, e.Kind)
	}
	want := []string{"normal", "slow", "429", "5xx"}
	if fmt.Sprint(kinds) != fmt.Sprint(want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
}

func TestTransportRecordsConcurrently(t *testing.T) {
	var slept []time.Duration
	tr := newTransport(okBase{}, &slept)
	tr.History = &History{Now: tr.Now}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://x/", nil)
				if r, err := tr.RoundTrip(req); err == nil {
					_ = r.Body.Close()
				}
			}
		}()
	}
	wg.Wait()
	sum := 0
	for _, n := range tr.History.Minutes() {
		sum += n
	}
	if sum != 160 {
		t.Fatalf("sum = %d", sum)
	}
}
