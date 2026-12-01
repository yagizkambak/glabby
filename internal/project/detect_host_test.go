package project

import "testing"

// Unicode case folding must not make a look-alike host match: U+0130 and the
// Kelvin sign U+212A fold to ASCII letters under strings.ToLower/EqualFold.
func TestFromRemoteURLRefusesNonASCIIHost(t *testing.T) {
	tests := []struct{ name, remote, host string }{
		{"dotted capital I, https", "https://g\u0130tlab.com/a/b.git", "gitlab.com"},
		{"dotted capital I, scp", "git@g\u0130tlab.com:a/b.git", "gitlab.com"},
		{"dotted capital I, ssh", "ssh://git@g\u0130tlab.com/a/b.git", "gitlab.com"},
		{"dotted capital I, percent", "https://g%C4%B0tlab.com/a/b.git", "gitlab.com"},
		{"kelvin sign remote", "https://gitla\u212a.com/a/b.git", "gitlab.com"},
		{"kelvin sign remote scp", "git@gitlab.com\u212a:a/b.git", "gitlab.com"},
		{"kelvin sign configured", "https://gitlab.com/a/b.git", "gitlab.com\u212a"},
		{"kelvin sign both", "https://gitlab.\u212aom/a/b.git", "gitlab.\u212aom"},
		{"non-ascii in userinfo only is fine elsewhere", "https://u\u0130@evil.example/a/b.git", "gitlab.com"},
		{"kelvin sign for k", "https://\u212aubernetes.example/a/b.git", "kubernetes.example"},
		{"kelvin sign for k, scp", "git@\u212aubernetes.example:a/b.git", "kubernetes.example"},
		{"fullwidth dot", "https://gitlab\uff0ecom/a/b.git", "gitlab.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := FromRemoteURL(tc.remote, tc.host); ok {
				t.Fatalf("accepted %q for host %q -> %q", tc.remote, tc.host, got)
			}
		})
	}
}

func TestFromRemoteURLASCIICaseAndTrailingDot(t *testing.T) {
	for _, remote := range []string{
		"https://GITLAB.com/a/b", "git@GitLab.COM:a/b.git", "ssh://git@gItLaB.CoM/a/b",
		"git@evil.example@gitlab.com:a/b.git", // the last @ ends the user, as ssh reads it
		"https://u%C4%B0:p@gitlab.com/a/b",    // userinfo is not the host
	} {
		if got, ok := FromRemoteURL(remote, "gitlab.com"); !ok || got != "a/b" {
			t.Errorf("%q: got (%q, %v)", remote, got, ok)
		}
	}
	// A trailing dot is not matched today and stays that way.
	if _, ok := FromRemoteURL("https://gitlab.com./a/b", "gitlab.com"); ok {
		t.Error("trailing dot host accepted")
	}
}

func TestSameHost(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"gitlab.com", "GitLab.COM", true},
		{"gitlab.com", "gitlab.org", false},
		{"", "", false},
		{"gitlab.com", "gitlab.com.", false},
		{"gİtlab.com", "gİtlab.com", false}, // equal, but never ASCII
		{"Kubernetes.example", "kubernetes.example", false},
		{"kubernetes.example", "Kubernetes.example", false},
	}
	for _, tc := range tests {
		if got := sameHost(tc.a, tc.b); got != tc.want {
			t.Errorf("sameHost(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
