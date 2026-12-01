package telemetry

import (
	"os"
	"path/filepath"
	"testing"
)

func linkedVictim(t *testing.T, name string) (path, victim string) {
	t.Helper()
	dir := t.TempDir()
	victim = filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, name)
	if err := os.Symlink(victim, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	return path, victim
}

func assertVictimUntouched(t *testing.T, path, victim string) {
	t.Helper()
	if b, _ := os.ReadFile(victim); string(b) != "precious" {
		t.Errorf("the symlink target was written: %q", b)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Errorf("the symlink was kept (%v, %v)", fi, err)
	}
}

// Only config.yaml follows its symlink; the telemetry store is replaced.
func TestStoreReplacesASymlink(t *testing.T) {
	path, victim := linkedVictim(t, "telemetry.json")
	if err := NewFileStore(path).Update(func(d *Data) { d.Gen++ }); err != nil {
		t.Fatal(err)
	}
	assertVictimUntouched(t, path, victim)
}

func TestInstallIDReplacesASymlink(t *testing.T) {
	path, victim := linkedVictim(t, idFile)
	if _, err := InstallID(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	assertVictimUntouched(t, path, victim)
}
