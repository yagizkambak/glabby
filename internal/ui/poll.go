package ui

import (
	"time"

	"gitlab.com/yagizkambak/glabby/internal/config"
)

// PollInterval is the context's poll interval, but never shorter than floor, the
// floor of a module whose data is expensive to fetch.
func PollInterval(ctx config.Context, floor time.Duration) time.Duration {
	return max(ctx.Poll(), floor)
}
