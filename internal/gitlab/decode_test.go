package gitlab

import (
	"testing"
	"time"
)

func TestParseTime(t *testing.T) {
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name string
		in   string
		want time.Time
	}{
		{"valid", "2026-01-02T03:04:05Z", want},
		{"offset", "2026-01-02T04:04:05+01:00", want},
		{"empty", "", time.Time{}},
		{"malformed", "yesterday", time.Time{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseTime(tc.in); !got.Equal(tc.want) {
				t.Fatalf("parseTime(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseTimePtr(t *testing.T) {
	valid := "2026-01-02T03:04:05Z"
	empty := ""
	bad := "nope"
	tests := []struct {
		name string
		in   *string
		zero bool
	}{
		{"nil", nil, true},
		{"empty", &empty, true},
		{"malformed", &bad, true},
		{"valid", &valid, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseTimePtr(tc.in); got.IsZero() != tc.zero {
				t.Fatalf("parseTimePtr zero = %v, want %v", got.IsZero(), tc.zero)
			}
		})
	}
}

func TestToStatus(t *testing.T) {
	tests := []struct{ in, want string }{
		{"SUCCESS", "success"},
		{"running", "running"},
		{"Waiting_For_Resource", "waiting_for_resource"},
		{"", ""},
	}
	for _, tc := range tests {
		if got := toStatus(tc.in); string(got) != tc.want {
			t.Errorf("toStatus(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestShortSHA(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", ""},
		{"abc", "abc"},
		{"12345678", "12345678"},
		{"123456789abcdef", "12345678"},
	}
	for _, tc := range tests {
		if got := shortSHA(tc.in); got != tc.want {
			t.Errorf("shortSHA(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDeploymentApprovalsCountOnlyApproved(t *testing.T) {
	var rd restDeployment
	for _, st := range []string{"APPROVED", "approved", "REJECTED", "", "PENDING"} {
		rd.Approvals = append(rd.Approvals, struct {
			Status string `json:"status"`
		}{Status: st})
	}
	if got := toRESTDeployment(rd).ApprovalsGiven; got != 2 {
		t.Fatalf("ApprovalsGiven = %d, want 2", got)
	}
}

func TestCleanFailureMessage(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"trailing link", `There has been a runner system failure, please try again <a href="/help/ci/runners/index.md">How do I fix it?</a>`, "There has been a runner system failure, please try again"},
		{"trailing link with spaces", "Job failed  <a href='/help'>How do I fix it?</a>  ", "Job failed"},
		{"no link", "script failure: exit code 1", "script failure: exit code 1"},
		{"link in the middle", `see <a href="/x">docs</a> and retry`, `see <a href="/x">docs</a> and retry`},
		{"only one trailing link removed", `a <a href="/1">one</a> <a href="/2">two</a>`, `a <a href="/1">one</a>`},
		{"empty", "", ""},
		{"uppercase tag and trailing period", `Job failed <A HREF="/help">How do I fix it?</A>.`, "Job failed"},
		{"message that is only a link", `<a href="/help">How do I fix it?</a>`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanFailureMessage(tc.in); got != tc.want {
				t.Fatalf("cleanFailureMessage(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
	if failureMessagePtr(nil) != nil {
		t.Fatal("nil message must stay nil")
	}
}

func TestEnumTextAndShortSHA(t *testing.T) {
	tests := []struct{ name, got, want string }{
		{"enum upper", enumText("Ci_Must-Pass"), "ci_must-pass"},
		{"enum escape", enumText("ok\x1b]0;x\x07"), "ok0x"},
		{"enum csi", enumText("run\x1b[2Jning"), "run2jning"},
		{"sha upper", shortSHA("A1F3C9E3DEADBEEF"), "a1f3c9e3"},
		{"sha escape", shortSHA("\x1b]0;x\x07abc"), "0abc"},
		{"sha short", shortSHA("abc"), "abc"},
	}
	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
