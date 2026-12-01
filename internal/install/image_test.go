package install

import (
	"errors"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestImageCommands(t *testing.T) {
	tests := []struct {
		address, tag, digest, wantTag, wantDigest string
	}{
		{
			"registry.gitlab.com/acme/app", "v1", digest,
			"docker pull registry.gitlab.com/acme/app:v1", "docker pull registry.gitlab.com/acme/app@" + digest,
		},
		{
			"registry.corp:5050/acme/team/app", "1.0_rc-2", "",
			"docker pull registry.corp:5050/acme/team/app:1.0_rc-2", "",
		},
		{
			"mirror.corp:5000/gitlab/acme/app", "latest", digest,
			"docker pull mirror.corp:5000/gitlab/acme/app:latest", "docker pull mirror.corp:5000/gitlab/acme/app@" + digest,
		},
		{"localhost/acme/app", "A", "", "docker pull localhost/acme/app:A", ""},
		{"localhost:5000/acme/app__x/a--b", "_", "", "docker pull localhost:5000/acme/app__x/a--b:_", ""},
	}
	for _, tc := range tests {
		gotTag, gotDigest, err := Image(tc.address, model.ImageTag{Name: tc.tag, Digest: tc.digest})
		if err != nil || gotTag != tc.wantTag || gotDigest != tc.wantDigest {
			t.Errorf("%s: %q %q %v", tc.address, gotTag, gotDigest, err)
		}
	}
}

func TestImageRefusesUnsafe(t *testing.T) {
	long := strings.Repeat("a", 129)
	addrs := []string{
		"", "app", "acme/app", "/acme/app", "[::1]:5000/acme/app", "[::1]/acme/app", "//app", "registry.corp/", "registry.corp//app", "Registry.Corp/acme/app",
		"registry.corp/Acme/app", "registry.corp/acme/app ", "registry.corp/acme/$(id)", "registry.corp/acme/app;x",
		"registry.corp/-acme/app", "registry.corp/acme/app/", "registry.corp/../app", "registry.corp/a/./b",
		"https://registry.corp/acme/app", "registry.corp:99999/acme/app", "registry.corp:0/acme/app",
		"registry.corp/acme/a:b", "registry.corp/acme/a@b", "registry.corp/acme/é", "registry.corp/acme/a\nb",
		"registry.corp/acme/a_", "registry.corp/acme/a___b", "-registry.corp/acme/app", "a..b/acme/app",
		"registry.corp/" + strings.Repeat("a/", 200),
	}
	for _, a := range addrs {
		if _, _, err := Image(a, model.ImageTag{Name: "v1"}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("address %q: %v", a, err)
		}
	}
	tags := []string{"", "-v1", ".v1", "v1;x", "v 1", "$(id)", "v1:x", "v1@x", "a/b", long, "é", "v1\n"}
	for _, tag := range tags {
		if _, _, err := Image("registry.corp/acme/app", model.ImageTag{Name: tag}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("tag %q: %v", tag, err)
		}
	}
	digests := []string{"sha256:abc", "sha512:" + digest[7:], "SHA256:" + digest[7:], digest + "0", digest + ";x", " " + digest, "sha256:" + strings.ToUpper(digest[7:])}
	for _, d := range digests {
		if a, b, err := Image("registry.corp/acme/app", model.ImageTag{Name: "v1", Digest: d}); !errors.Is(err, ErrUnsafe) || a != "" || b != "" {
			t.Errorf("digest %q: %q %q %v", d, a, b, err)
		}
	}
}
