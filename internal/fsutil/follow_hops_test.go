package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// chain makes a chain of n links ending at a regular file; it returns the
// first link and the file.
func chain(t *testing.T, n int) (first, file string) {
	t.Helper()
	dir := t.TempDir()
	file = filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	next := "file"
	for i := n; i >= 1; i-- {
		name := fmt.Sprintf("l%02d", i)
		link(t, next, filepath.Join(dir, name))
		next = name
	}
	return filepath.Join(dir, next), file
}

func TestFollowingLinksChainLimit(t *testing.T) {
	first, file := chain(t, maxLinkHops)
	if err := writeFollowing(first, []byte("new")); err != nil {
		t.Fatalf("%d links must work: %v", maxLinkHops, err)
	}
	if read(t, file) != "new" {
		t.Error("target not written")
	}
	first, file = chain(t, maxLinkHops+1)
	if err := writeFollowing(first, []byte("new")); !errors.Is(err, ErrLinkLoop) {
		t.Fatalf("%d links: err = %v, want ErrLinkLoop", maxLinkHops+1, err)
	}
	if read(t, file) != "old" {
		t.Error("target changed")
	}
}

// config -> via/../hop -> rel.yaml: the second link is relative to the real
// directory behind "via/..", not to a cleaned path.
func TestFollowingLinksDotDotAtTheMiddleHop(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "real", "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil { //nolint:gosec // test dirs
		t.Fatal(err)
	}
	link(t, deep, filepath.Join(root, "via"))
	link(t, "rel.yaml", filepath.Join(root, "real", "hop"))
	l := filepath.Join(root, "config.yaml")
	link(t, "via/../hop", l)
	if err := writeFollowing(l, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(root, "real", "rel.yaml")) != "new" {
		t.Error("the file behind the middle hop was not written")
	}
}

// A link given as a bare name resolves against the working directory.
func TestFollowingLinksBareName(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	link(t, "target.yaml", "config.yaml")
	if err := writeFollowing("config.yaml", []byte("new")); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dir, "target.yaml")) != "new" || !isLink(t, "config.yaml") {
		t.Error("bare link not followed")
	}
}

func TestDirOf(t *testing.T) {
	tests := []struct{ in, want string }{
		{"a/b", "a"}, {"b", "."}, {"/b", "/"}, {"a/../b", "a/.."}, {"/a/b/c", "/a/b"}, {"", "."},
	}
	for _, tc := range tests {
		if got := dirOf(filepath.FromSlash(tc.in)); got != filepath.FromSlash(tc.want) {
			t.Errorf("dirOf(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestJoinLink(t *testing.T) {
	sep := string(os.PathSeparator)
	tests := []struct {
		name, dir, next, vol string
		abs                  bool
		want                 string
	}{
		{"relative", "a", "b", "", false, "a" + sep + "b"},
		{"relative with dotdot", "a/via", "../b", "", false, "a/via" + sep + "../b"},
		{"rooted without volume", "C:" + sep + "x", sep + "dir" + sep + "f", "C:", false, "C:" + sep + "dir" + sep + "f"},
		{"absolute", "x", sep + "dir", "", true, sep + "dir"},
		{"UNC path is absolute", "C:" + sep + "x", sep + sep + "srv" + sep + "share" + sep + "f", "C:", true, sep + sep + "srv" + sep + "share" + sep + "f"},
	}
	for _, tc := range tests {
		if got := joinLink(tc.dir, tc.next, tc.vol, tc.abs); got != tc.want {
			t.Errorf("%s: joinLink = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestResolveLink(t *testing.T) {
	first, file := chain(t, 2)
	if got, err := ResolveLink(first); err != nil || got.Path() != file {
		t.Fatalf("ResolveLink = %q, %v; want %q", got.Path(), err, file)
	}
	plain := filepath.Join(t.TempDir(), "x.yaml")
	if got, err := ResolveLink(plain); err != nil || got.Path() != plain {
		t.Fatalf("plain path = %q, %v", got.Path(), err)
	}
}
