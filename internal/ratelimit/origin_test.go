package ratelimit

import (
	"context"
	"net/http"
	"net/url"
	"testing"
)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// A host with one non-ASCII rune is never the GitLab origin, whatever
// strings.ToLower would make of it (U+0130 becomes i, U+212A becomes k).
func TestNonASCIIHostIsNeverTheOrigin(t *testing.T) {
	gitlab := mustURL(t, "https://gitlab.example.com")
	for r := rune(0x80); r <= 0x10FFFF; r++ {
		host := "git" + string(r) + "lab.example.com"
		if HostKey("https", host) != "" || SameOrigin(gitlab, &url.URL{Scheme: "https", Host: host}) {
			t.Fatalf("U+%04X: host %q has a key", r, host)
		}
	}
	for _, host := range []string{"gİtlab.example.com", "gitlab.example.comK", "Kitlab.example.com", "g%C4%B0tlab.example.com"} {
		if SameOrigin(gitlab, mustURL(t, "https://"+host+"/x")) {
			t.Errorf("%q equals the GitLab origin", host)
		}
	}
	if SameOrigin(&url.URL{Scheme: "https", Host: "é"}, &url.URL{Scheme: "https", Host: "é"}) {
		t.Fatal("two non-ASCII hosts compared equal")
	}
}

func TestASCIIOriginRules(t *testing.T) {
	same := [][2]string{
		{"https://gitlab.example.com", "https://GitLab.Example.COM:443/x"},
		{"http://h:80", "http://h"},
		{"https://h:", "https://h"},
	}
	for _, c := range same {
		if !SameOrigin(mustURL(t, c[0]), mustURL(t, c[1])) {
			t.Errorf("%s vs %s: want same", c[0], c[1])
		}
	}
	diff := [][2]string{
		{"https://h", "http://h"}, {"https://h", "https://h:8443"}, {"https://h", "https://h2"}, {"http://h", "https://h:80"},
	}
	for _, c := range diff {
		if SameOrigin(mustURL(t, c[0]), mustURL(t, c[1])) {
			t.Errorf("%s vs %s: want different", c[0], c[1])
		}
	}
}

func TestTransportForeignUsesTheOriginRule(t *testing.T) {
	tr := &Transport{Host: "gitlab.example.com"}
	cases := map[string]bool{
		"https://gitlab.example.com/x":     false,
		"https://GITLAB.example.com:443/x": false,
		"https://gitlab.example.com:8443/": true,
		"https://gİtlab.example.com/x":     true,
		"https://other.example.com/x":      true,
	}
	for u, want := range cases {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, u, http.NoBody)
		if got := tr.foreign(req); got != want {
			t.Errorf("%s: foreign = %v, want %v", u, got, want)
		}
	}
}

// A host that only folds to the GitLab host under strings.EqualFold (U+212A is
// k, U+017F is s) is another host.
func TestFoldingLookalikesAreNotTheOrigin(t *testing.T) {
	home := mustURL(t, "https://gitlab.kiosk.test")
	tr := &Transport{Host: "gitlab.kiosk.test"}
	for _, loc := range []string{
		"https://gitlab.Kiosk.test/x", "https://gitlab.kioſk.test/x",
		"https://gitlab.%E2%84%AAiosk.test/x", "https://gitlab.kio%C5%BFk.test/x",
		"https://gitlab.kiosk.teſt:443/x",
	} {
		u := mustURL(t, loc)
		if SameOrigin(home, u) || SameOrigin(u, home) || OriginKey(u) != "" {
			t.Errorf("%s counts as the GitLab origin", loc)
		}
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, loc, http.NoBody)
		if !tr.foreign(req) {
			t.Errorf("%s is not foreign to the transport", loc)
		}
	}
	if !SameOrigin(home, mustURL(t, "https://GITLAB.Kiosk.TEST:443/x")) {
		t.Error("ASCII case and the default port must still match")
	}
}
