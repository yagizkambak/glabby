package app

import (
	"os"
	"runtime/debug"
	"strings"
	"testing"
)

func TestLinksAndNotice(t *testing.T) {
	links := Links()
	want := []string{"source", "issues", "changelog"}
	if len(links) != len(want) {
		t.Fatalf("links %+v", links)
	}
	for i, l := range links {
		if l.Label != want[i] || !strings.HasPrefix(l.URL, "https://") || strings.ContainsAny(l.URL, " \x1b\n") {
			t.Errorf("link %d: %+v", i, l)
		}
	}
	for _, l := range links[1:] { // the source link is the repository itself
		if !strings.HasPrefix(l.URL, links[0].URL+"/-/") {
			t.Errorf("%s is not a page of %s", l.URL, links[0].URL)
		}
	}
	notice, err := os.ReadFile("../../NOTICE")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(notice), "Copyright "+Copyright) {
		t.Errorf("NOTICE does not hold %q", Copyright)
	}
	lic, err := os.ReadFile("../../LICENSE")
	if err != nil || !strings.Contains(string(lic), "Apache License") ||
		!strings.Contains(string(notice), "Apache License, Version 2.0") || License != "Apache-2.0" {
		t.Errorf("license %q: %v", License, err)
	}
}

func TestCommit(t *testing.T) {
	rev := func(v string) *debug.BuildInfo {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: v}}}
	}
	tests := []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"full sha", rev("0123456789abcdef0123456789abcdef01234567"), "0123456"},
		{"upper case", rev("ABCDEF0123"), "abcdef0"},
		{"short", rev("abc"), ""},
		{"not hex", rev("zzzzzzzzzz"), ""},
		{"escape", rev("\x1b]52;c;QQ==\x07aaaa"), ""},
		{"none", &debug.BuildInfo{}, ""},
	}
	for _, tc := range tests {
		if got := commitOf(tc.info); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if c := Commit(); c != "" && len(c) != commitLen {
		t.Errorf("Commit %q", c)
	}
}
