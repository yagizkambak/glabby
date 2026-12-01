package textfmt

import (
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestSanitizeRowWrapper(t *testing.T) {
	if got := SanitizeRow("a\x1b]52;c;aGk=\x07\x1b[31mb", 80); got != "a\x1b[31mb" {
		t.Errorf("SanitizeRow = %q", got)
	}
}

func TestFit(t *testing.T) {
	tests := []struct {
		name string
		s    string
		w    int
		want string
	}{
		{name: "pads short text", s: "hi", w: 5, want: "hi   "},
		{name: "exact width", s: "hello", w: 5, want: "hello"},
		{name: "truncates long text", s: "hello world", w: 5, want: "hello"},
		{name: "ansi padded", s: "\x1b[31mhi\x1b[0m", w: 5, want: "\x1b[31mhi\x1b[0m   "},
		{name: "wide rune truncated and padded", s: "世界", w: 3, want: "世 "},
		{name: "zero width", s: "hello", w: 0, want: ""},
		{name: "negative width", s: "hello", w: -4, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Fit(tc.s, tc.w)
			if got != tc.want {
				t.Errorf("Fit(%q, %d) = %q, want %q", tc.s, tc.w, got, tc.want)
			}
			wantW := max(tc.w, 0)
			if gw := ansi.StringWidth(got); gw != wantW {
				t.Errorf("ansi.StringWidth(Fit(%q, %d)) = %d, want %d", tc.s, tc.w, gw, wantW)
			}
		})
	}
}

func TestJoinLR(t *testing.T) {
	tests := []struct {
		name  string
		left  string
		right string
		w     int
		want  string
	}{
		{name: "normal gap", left: "left", right: "right", w: 12, want: "left   right"},
		{name: "min one space gap", left: "left", right: "right", w: 10, want: "left right"},
		{name: "tight drops right", left: "left", right: "right", w: 9, want: "left"},
		{name: "tight truncates left", left: "longleft", right: "right", w: 5, want: "longl"},
		{name: "empty right pads", left: "left", right: "", w: 8, want: "left    "},
		{name: "styled ansi", left: "\x1b[31mL\x1b[0m", right: "\x1b[32mR\x1b[0m", w: 5, want: "\x1b[31mL\x1b[0m   \x1b[32mR\x1b[0m"},
		{name: "zero width", left: "left", right: "right", w: 0, want: ""},
		{name: "negative width", left: "left", right: "right", w: -2, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := JoinLR(tc.left, tc.right, tc.w); got != tc.want {
				t.Errorf("JoinLR(%q, %q, %d) = %q, want %q", tc.left, tc.right, tc.w, got, tc.want)
			}
		})
	}
}

func TestAgo(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		t      time.Time
		zero   string
		suffix bool
		want   string
	}{
		{name: "zero dash plain", t: time.Time{}, zero: "-", suffix: false, want: "-"},
		{name: "zero dash suffix", t: time.Time{}, zero: "-", suffix: true, want: "-"},
		{name: "zero empty plain", t: time.Time{}, zero: "", suffix: false, want: ""},
		{name: "zero empty suffix", t: time.Time{}, zero: "", suffix: true, want: ""},
		{name: "zero never plain", t: time.Time{}, zero: "never", suffix: false, want: "never"},
		{name: "zero never suffix", t: time.Time{}, zero: "never", suffix: true, want: "never"},
		{name: "future is now", t: now.Add(5 * time.Second), zero: "-", suffix: true, want: "now"},
		{name: "0s plain", t: now, zero: "-", suffix: false, want: "now"},
		{name: "0s suffix", t: now, zero: "-", suffix: true, want: "now"},
		{name: "59s suffix", t: now.Add(-59 * time.Second), zero: "-", suffix: true, want: "now"},
		{name: "1m boundary suffix", t: now.Add(-time.Minute), zero: "-", suffix: true, want: "1m ago"},
		{name: "59m59s plain", t: now.Add(-59*time.Minute - 59*time.Second), zero: "-", suffix: false, want: "59m"},
		{name: "60m is 1h suffix", t: now.Add(-time.Hour), zero: "-", suffix: true, want: "1h ago"},
		{name: "23h59m plain", t: now.Add(-23*time.Hour - 59*time.Minute), zero: "-", suffix: false, want: "23h"},
		{name: "24h is 1d suffix", t: now.Add(-24 * time.Hour), zero: "-", suffix: true, want: "1d ago"},
		{name: "4m plain", t: now.Add(-4 * time.Minute), zero: "-", suffix: false, want: "4m"},
		{name: "4m suffix", t: now.Add(-4 * time.Minute), zero: "-", suffix: true, want: "4m ago"},
		{name: "2h plain", t: now.Add(-2 * time.Hour), zero: "", suffix: false, want: "2h"},
		{name: "2h suffix", t: now.Add(-2 * time.Hour), zero: "never", suffix: true, want: "2h ago"},
		{name: "26h is 1d plain", t: now.Add(-26 * time.Hour), zero: "-", suffix: false, want: "1d"},
		{name: "49h is 2d suffix", t: now.Add(-49 * time.Hour), zero: "never", suffix: true, want: "2d ago"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Ago(now, tc.t, tc.zero, tc.suffix); got != tc.want {
				t.Errorf("Ago(now, %v, %q, %v) = %q, want %q", tc.t, tc.zero, tc.suffix, got, tc.want)
			}
		})
	}
}

func TestAgoSeconds(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		t    time.Time
		want string
	}{
		{"zero", time.Time{}, "never"},
		{"future clamps", now.Add(5 * time.Second), "0s ago"},
		{"0s", now, "0s ago"},
		{"45s", now.Add(-45 * time.Second), "45s ago"},
		{"4m", now.Add(-4 * time.Minute), "4m ago"},
		{"2h", now.Add(-2 * time.Hour), "2h ago"},
		{"49h", now.Add(-49 * time.Hour), "2d ago"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := AgoSeconds(now, tc.t, "never"); got != tc.want {
				t.Errorf("AgoSeconds = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClock(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{-5 * time.Second, "-"},
		{0, "-"},
		{500 * time.Millisecond, "0:00"},
		{5 * time.Second, "0:05"},
		{32 * time.Second, "0:32"},
		{83 * time.Second, "1:23"},
		{59*time.Minute + 59*time.Second, "59:59"},
		{time.Hour, "1:00:00"},
		{time.Hour + 5*time.Minute + 9*time.Second, "1:05:09"},
	}
	for _, tc := range tests {
		if got := Clock(tc.d); got != tc.want {
			t.Errorf("Clock(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestShort(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{-5 * time.Second, "0:00"},
		{0, "0:00"},
		{5 * time.Second, "0:05"},
		{83 * time.Second, "1:23"},
		{10*time.Minute + 12*time.Second, "10:12"},
		{65*time.Minute + 9*time.Second, "65:09"},
	}
	for _, tc := range tests {
		if got := Short(tc.d); got != tc.want {
			t.Errorf("Short(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestMRRef(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"refs/merge-requests/12/head", "!12"},
		{"refs/merge-requests/7/merge", "!7"},
		{"refs/merge-requests/9/train", "!9"},
		{"refs/merge-requests//head", "refs/merge-requests//head"},
		{"refs/merge-requests/", "refs/merge-requests/"},
		{"main", "main"},
		{"feat/x", "feat/x"},
		{"", ""},
	}
	for _, tc := range tests {
		if got := MRRef(tc.in); got != tc.want {
			t.Errorf("MRRef(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
