package state

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRecentAddDedupesAndCaps(t *testing.T) {
	r := Recent{Path: filepath.Join(t.TempDir(), "sub", "recent.json"), Max: 3}
	for _, p := range []string{"a/one", "a/two", "a/one", "a/three", "a/four"} {
		if err := r.Add("work", p); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Add("other", "z/proj"); err != nil {
		t.Fatal(err)
	}
	got, err := r.List("work")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a/four", "a/three", "a/one"}
	if !slices.Equal(got, want) {
		t.Fatalf("List = %v, want %v", got, want)
	}
	other, _ := r.List("other")
	if !slices.Equal(other, []string{"z/proj"}) {
		t.Fatalf("other context = %v", other)
	}
	fi, err := os.Stat(r.Path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, want 0600", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(r.Path))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v, want 0700", di.Mode().Perm())
	}
}

func TestRecentDefaultCap(t *testing.T) {
	r := Recent{Path: filepath.Join(t.TempDir(), "recent.json")}
	for i := range 15 {
		if err := r.Add("work", fmt.Sprintf("g/p%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := r.List("work")
	if len(got) != 10 || got[0] != "g/p14" {
		t.Fatalf("List = %v", got)
	}
}

func TestRecentMissingFile(t *testing.T) {
	r := Recent{Path: filepath.Join(t.TempDir(), "nope.json"), Max: 10}
	got, err := r.List("work")
	if err != nil || len(got) != 0 {
		t.Fatalf("List = %v, %v", got, err)
	}
}

func TestDefaultRecentHonoursXDG(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/xdg/state")
	r, err := DefaultRecent()
	if err != nil {
		t.Fatal(err)
	}
	if r.Path != "/xdg/state/glabby/recent.json" || r.Max != 10 {
		t.Fatalf("recent = %+v", r)
	}
}
