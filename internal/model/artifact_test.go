package model

import (
	"testing"
	"time"
)

func TestArtifactExpired(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		at   time.Time
		want bool
	}{
		"never":  {time.Time{}, false},
		"future": {now.Add(time.Hour), false},
		"now":    {now, true},
		"past":   {now.Add(-time.Hour), true},
	} {
		if got := (Artifact{ExpireAt: tc.at}).Expired(now); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
