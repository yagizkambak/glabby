package cli

import (
	"strings"
	"testing"
)

// The next-send line and the payload heading depend on the endpoint: without
// one nothing is ever sent.
func TestTelemetryShowNextSend(t *testing.T) {
	const on, off = "telemetry: \"on\"\ntelemetry_chosen: \"2026-11-28\"\n", "telemetry: \"off\"\n"
	cases := []struct {
		name, cfg, endpoint, next, heading string
		yesterday                          bool
	}{
		{"on, no endpoint", on, "", "next send  never (no endpoint is configured)\n", "payload that would be sent:\n", false},
		{"on, no endpoint, a completed day", on, "", "next send  never (no endpoint is configured)\n", "payload that would be sent:\n", true},
		{"on, endpoint", on, "https://insights.example", "next send  2026-11-29 (once a day, the first time the app starts)\n", "payload that will be sent:\n", false},
		{"on, endpoint, a completed day", on, "https://insights.example", "next send  the next start (once a day, the first time the app starts)\n", "payload that will be sent:\n", true},
		{"off, no endpoint", off, "", "next send  never (telemetry is off)\n", "payload that would be sent:\n", false},
		{"off, endpoint", off, "https://insights.example", "next send  never (telemetry is off)\n", "payload that will be sent:\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, dir := testTelemetryEnv(t, "", tc.endpoint)
			writeID(t, dir)
			day := env.now()
			if tc.yesterday {
				day = day.AddDate(0, 0, -1)
			}
			seedCounts(t, dir, day)
			out, err := runTelemetry(t, telemetryCfg(t, tc.cfg), env, "telemetry", "show")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tc.next) || !strings.Contains(out, tc.heading) || strings.Count(out, "next send") != 1 {
				t.Fatalf("want %q and %q in\n%s", tc.next, tc.heading, out)
			}
		})
	}
}
