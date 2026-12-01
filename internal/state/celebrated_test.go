package state

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var dec15 = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

func TestCelebratedAcrossRestarts(t *testing.T) {
	p := filepath.Join(t.TempDir(), "app", "celebrated.json")
	c := NewCelebrated(p)
	if !c.FirstToday(dec15) {
		t.Fatal("first call of the day must be true")
	}
	if c.FirstToday(dec15.Add(time.Hour)) {
		t.Fatal("second call the same day must be false")
	}
	again := NewCelebrated(p) // a restart
	if again.FirstToday(dec15.Add(2 * time.Hour)) {
		t.Fatal("restart repeated the day")
	}
	if !again.FirstToday(dec15.Add(24 * time.Hour)) {
		t.Fatal("next day must be true")
	}
}

func TestCelebratedUnreadableIsSilent(t *testing.T) {
	dir := t.TempDir()
	asDir := filepath.Join(dir, "isdir")
	if err := os.Mkdir(asDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if NewCelebrated(asDir).FirstToday(dec15) {
		t.Fatal("an unreadable path celebrated")
	}
}

func TestCelebratedMalformedClaimsTodayAndHeals(t *testing.T) {
	for name, body := range map[string]string{"garbage": "{not json", "empty": "", "no day": "{}"} {
		p := filepath.Join(t.TempDir(), "celebrated.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c := NewCelebrated(p)
		if c.FirstToday(dec15) {
			t.Fatalf("%s: celebrated on the day the file was found broken", name)
		}
		if !NewCelebrated(p).FirstToday(dec15.Add(24 * time.Hour)) {
			t.Fatalf("%s: the file was not rewritten, December stays silent", name)
		}
	}
}

func TestCelebratedRefusesNonRegularFiles(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink("/dev/zero", link); err != nil {
		t.Skip("no symlinks")
	}
	fifo := filepath.Join(dir, "fifo.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no fifo")
	}
	done := make(chan bool)
	go func() {
		done <- NewCelebrated(link).FirstToday(dec15) || NewCelebrated(fifo).FirstToday(dec15)
	}()
	select {
	case got := <-done:
		if got {
			t.Fatal("a non-regular state file celebrated")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a symlink or FIFO state file hangs")
	}
}

func TestCelebratedReadIsBounded(t *testing.T) {
	p := filepath.Join(t.TempDir(), "celebrated.json")
	big := `{"day":"2026-12-15","pad":"` + strings.Repeat("x", 1<<20) + `"}`
	if err := os.WriteFile(p, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if NewCelebrated(p).FirstToday(dec15) {
		t.Fatal("an oversized file must be treated as broken, not celebrate")
	}
	if b, _ := os.ReadFile(p); len(b) > 100 {
		t.Fatalf("file not rewritten small: %d bytes", len(b))
	}
}

func TestCelebratedFileMode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "app", "celebrated.json")
	if !NewCelebrated(p).FirstToday(dec15) {
		t.Fatal("not first")
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
}

func TestDefaultCelebratedBesideRecent(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	c, err := DefaultCelebrated()
	if err != nil {
		t.Fatal(err)
	}
	r, _ := DefaultRecent()
	if filepath.Dir(c.path) != filepath.Dir(r.Path) {
		t.Fatalf("%s not beside %s", c.path, r.Path)
	}
}

func TestCelebratedNilIsSilent(t *testing.T) {
	var c *Celebrated
	if c.FirstToday(dec15) {
		t.Fatal("nil celebrated")
	}
}

func TestCelebratedPermissionDeniedIsSilent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "celebrated.json")
	if err := os.WriteFile(p, []byte(`{"day":"2026-12-01"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0); err != nil {
		t.Skip("cannot chmod")
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	if f, err := os.Open(p); err == nil {
		_ = f.Close()
		t.Skip("running as a user that ignores modes")
	}
	if NewCelebrated(p).FirstToday(dec15) {
		t.Fatal("an unreadable file celebrated")
	}
}
