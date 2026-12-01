package schedules

import "testing"

func TestCronHuman(t *testing.T) {
	tests := []struct {
		cron, tz, want string
	}{
		{"0 3 * * *", "Europe/Istanbul", "daily 03:00 Istanbul"},
		{"*/30 * * * *", "UTC", "every 30 minutes"},
		{"0 6 * * 1", "Europe/Istanbul", "Mondays 06:00 Istanbul"},
		{"30 */6 * * *", "UTC", "every 6h at :30"},
		{"0 */2 * * *", "UTC", "every 2h"},
		{"* * * * *", "UTC", "every minute"},
		{"15 * * * *", "UTC", "hourly at :15"},
		{"0 9 * * 1-5", "UTC", "weekdays 09:00 UTC"},
		{"0 0 1 * *", "", "monthly on day 1 00:00"},
		{"5 4 * 2 3-5/2", "UTC", "5 4 * 2 3-5/2"},
		{"*/45 * * * *", "UTC", "*/45 * * * *"},
		{"0 */5 * * *", "UTC", "0 */5 * * *"},
		{"*/1 * * * *", "UTC", "every minute"},
		{"not a cron", "UTC", "not a cron"},
		{"x */2 * * *", "UTC", "x */2 * * *"},
		{"0 0 0 * *", "UTC", "0 0 0 * *"},
		{"0 0 * * 9", "UTC", "0 0 * * 9"},
		{"0 * * * *", "UTC", "hourly"},
		{"0 */1 * * *", "UTC", "hourly"},
		{"x * * * *", "UTC", "x * * * *"},
	}
	for _, tt := range tests {
		t.Run(tt.cron, func(t *testing.T) {
			if got := humanCron(tt.cron, tt.tz); got != tt.want {
				t.Fatalf("humanCron(%q, %q) = %q, want %q", tt.cron, tt.tz, got, tt.want)
			}
		})
	}
}
