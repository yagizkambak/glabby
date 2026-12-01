package ratelimit

import (
	"sync"
	"time"
)

const (
	historyMinutes = 60
	maxEvents      = 50
)

// Event is one throttle-related occurrence. Kind is "429", "5xx", "slow" or "normal".
type Event struct {
	At     time.Time
	Kind   string
	Detail string
}

// History keeps per-minute request counts for the last 60 minutes and the
// last 50 events, in memory only. It is safe for concurrent use.
type History struct {
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu     sync.Mutex
	counts [historyMinutes]int
	head   int64 // unix minute of the newest bucket; 0 until the first record
	events []Event
}

func (h *History) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// advance rolls the ring forward to minute m, clearing skipped buckets.
// The caller holds h.mu.
func (h *History) advance(m int64) {
	if h.head == 0 || m-h.head >= historyMinutes {
		h.counts = [historyMinutes]int{}
		h.head = m
		return
	}
	for ; h.head < m; h.head++ {
		h.counts[(h.head+1)%historyMinutes] = 0
	}
}

// RecordRequest counts one request in the current minute.
func (h *History) RecordRequest() {
	m := h.now().Unix() / 60
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case m > h.head:
		h.advance(m)
	case m < h.head:
		// The clock jumped back: the old buckets are in the future.
		h.counts = [historyMinutes]int{}
		h.head = m
	}
	h.counts[h.head%historyMinutes]++
}

// RecordEvent stores an event, dropping the oldest beyond the cap.
func (h *History) RecordEvent(kind, detail string) {
	e := Event{At: h.now(), Kind: kind, Detail: detail}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e)
	if len(h.events) > maxEvents {
		h.events = append([]Event(nil), h.events[len(h.events)-maxEvents:]...)
	}
}

// Minutes returns request counts, oldest first; the last entry is the current minute.
func (h *History) Minutes() [60]int {
	m := h.now().Unix() / 60
	h.mu.Lock()
	defer h.mu.Unlock()
	var out [historyMinutes]int
	if h.head == 0 {
		return out
	}
	for i := range out {
		age := int64(historyMinutes - 1 - i)
		bucket := m - age
		if bucket > h.head || h.head-bucket >= historyMinutes {
			continue
		}
		out[i] = h.counts[bucket%historyMinutes]
	}
	return out
}

// Events returns the stored events, newest first. Multiplier events ("slow",
// "normal") are only recorded when a response arrives, so read the current
// level from Multiplier(Snapshot()) rather than from the latest event.
func (h *History) Events() []Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Event, len(h.events))
	for i, e := range h.events {
		out[len(out)-1-i] = e
	}
	return out
}
