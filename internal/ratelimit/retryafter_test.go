package ratelimit

import (
	"net/http"
	"testing"
	"time"
)

// TestRetryAfterHostileValues feeds overflowing, negative, garbage and
// far-away dates: the wait stays within [0, 60 s] and the retries stay bounded.
func TestRetryAfterHostileValues(t *testing.T) {
	now := time.Unix(1764199990, 0)
	cases := []struct {
		name, value string
		want        time.Duration
	}{
		{"overflow", "9223372037", 60 * time.Second},
		{"max int64", "9223372036854775807", 60 * time.Second},
		{"beyond int64", "99999999999999999999", time.Second}, // unparsable: default wait
		{"negative", "-5", time.Second},
		{"garbage", "abc", time.Second},
		{"zero", "0", 0},
		{"within", "7", 7 * time.Second},
		{"date far future", now.Add(10000 * time.Hour).UTC().Format(http.TimeFormat), 60 * time.Second},
		{"date far past", now.Add(-10000 * time.Hour).UTC().Format(http.TimeFormat), 0},
		{"date near", now.Add(5 * time.Second).UTC().Format(http.TimeFormat), 5 * time.Second},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var slept []time.Duration
			base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"Retry-After": c.value})}}
			tr := newTransport(base, &slept)
			if status := do(t, tr, "GET", ""); status != http.StatusTooManyRequests {
				t.Fatalf("status %d", status)
			}
			if len(slept) != 2 { // MaxRetries defaults to 2
				t.Fatalf("slept %v, want 2 bounded retries", slept)
			}
			for _, d := range slept {
				if d != c.want || d < 0 || d > maxRetryDelay {
					t.Fatalf("slept %v, want %v each", slept, c.want)
				}
			}
		})
	}
}

func TestRateLimitResetHostileValue(t *testing.T) {
	var slept []time.Duration
	base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"RateLimit-Reset": "9223372036854775807"})}}
	tr := newTransport(base, &slept)
	do(t, tr, "GET", "")
	for _, d := range slept {
		if d < 0 || d > maxRetryDelay {
			t.Fatalf("slept %v", slept)
		}
	}
}

func TestDefaultBodyCapIs16MiB(t *testing.T) {
	var tr Transport
	tr.init()
	if tr.MaxBody != 16<<20 || MaxBodyBytes != 16<<20 {
		t.Fatalf("default cap %d", tr.MaxBody)
	}
}

// A RateLimit-Reset far in the future waits exactly the cap, not less and not more.
func TestRateLimitResetFarFutureWaitsTheCap(t *testing.T) {
	for _, v := range []string{"99999999999"} {
		var slept []time.Duration
		base := &fakeBase{responses: []fakeResp{resp(429, map[string]string{"RateLimit-Reset": v})}}
		tr := newTransport(base, &slept)
		do(t, tr, "GET", "")
		if len(slept) != 2 || slept[0] != 60*time.Second || slept[1] != 60*time.Second {
			t.Fatalf("RateLimit-Reset %s: slept %v, want 60s twice", v, slept)
		}
	}
}
