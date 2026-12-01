package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWriteFileAtomicModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	path := filepath.Join(t.TempDir(), "sub", "f.txt")
	if err := WriteFileAtomic(path, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("leftover temp files: %v", entries)
	}
}

func TestWriteFileAtomicKeepsExistingDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // loose on purpose
		t.Fatal(err)
	}
	if err := WriteFileAtomic(filepath.Join(dir, "f"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	di, _ := os.Stat(dir)
	if di.Mode().Perm() != 0o755 {
		t.Fatalf("existing dir mode changed to %v", di.Mode().Perm())
	}
}

func TestLockExcludesSecondHolder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	unlock, err := Lock(p)
	if err != nil {
		t.Fatal(err)
	}
	old := lockTimeout
	lockTimeout = 100 * time.Millisecond
	defer func() { lockTimeout = old }()
	start := time.Now()
	if _, err := Lock(p); err == nil {
		t.Fatal("second Lock succeeded while held")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("timeout took %v", d)
	}
	unlock()
	u2, err := Lock(p)
	if err != nil {
		t.Fatalf("Lock after unlock: %v", err)
	}
	u2()
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("lock file must persist: %v", err)
	}
}

func TestLockSerialisesGoroutines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	var inside, maxInside atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := Lock(p)
			if err != nil {
				t.Error(err)
				return
			}
			n := inside.Add(1)
			if n > maxInside.Load() {
				maxInside.Store(n)
			}
			time.Sleep(5 * time.Millisecond)
			inside.Add(-1)
			unlock()
		}()
	}
	wg.Wait()
	if maxInside.Load() != 1 {
		t.Fatalf("lock not exclusive: %d holders", maxInside.Load())
	}
}

func TestLockUnwritableDirFailsFast(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}
	dir := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := Lock(filepath.Join(dir, "x.lock"))
	if err == nil || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("want permission error, got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("did not fail fast")
	}
}

func TestTightenDirAppOwned(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // loose on purpose
		t.Fatal(err)
	}
	if err := TightenDir(dir); err != nil {
		t.Fatal(err)
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v", di.Mode().Perm())
	}
	if err := TightenDir(filepath.Join(dir, "missing")); err != nil {
		t.Fatalf("missing dir: %v", err)
	}
}

func TestTildeShowsHome(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	t.Setenv("USERPROFILE", "/home/u")
	if got := Tilde("/home/u/Downloads/a.zip"); got != filepath.Join("~", "Downloads", "a.zip") {
		t.Fatal(got)
	}
	if got := Tilde("/elsewhere/a.zip"); got != "/elsewhere/a.zip" {
		t.Fatal(got)
	}
	if got := Tilde("/home/u"); got != "~" {
		t.Fatal(got)
	}
	if got := Tilde("/home/user/x"); got != "/home/user/x" {
		t.Fatal("prefix match must respect the separator: " + got)
	}
}

func TestTildeCleansHome(t *testing.T) {
	t.Setenv("HOME", "/home/u/")
	t.Setenv("USERPROFILE", "/home/u/")
	if got := Tilde(filepath.Join("/home/u", "Downloads", "a.zip")); got != filepath.Join("~", "Downloads", "a.zip") {
		t.Fatalf("%q", got)
	}
}
