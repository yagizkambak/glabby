package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const readDeadline = 5 * time.Second

type readResult struct {
	data []byte
	err  error
}

// readWithin runs fn and fails the test when it does not return in time. A
// goroutine stuck on a FIFO is released in cleanup (by opening the other end),
// so it cannot leak into the next test.
func readWithin(t *testing.T, fifo string, fn func() ([]byte, error)) ([]byte, error) {
	t.Helper()
	done := make(chan readResult, 1)
	go func() {
		d, err := fn()
		done <- readResult{d, err}
	}()
	select {
	case r := <-done:
		return r.data, r.err
	case <-time.After(readDeadline):
		if fifo != "" {
			if f, err := os.OpenFile(fifo, os.O_RDWR, 0); err == nil {
				defer func() { _ = f.Close() }()
			}
		}
		t.Fatal("read did not return (blocked)")
		return nil, nil
	}
}

func readRegular(t *testing.T, fifo, path string) ([]byte, error) {
	t.Helper()
	return readWithin(t, fifo, func() ([]byte, error) { return ReadRegular(path) })
}

func newFifo(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "fifo")
	if err := mkfifo(p); err != nil {
		t.Skipf("no fifo: %v", err)
	}
	return p
}

func symlinkTo(t *testing.T, target, name string) string {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("no symlink: %v", err)
	}
	return name
}

func TestReadRegularRefusesNonRegular(t *testing.T) {
	dir := t.TempDir()
	fifo := newFifo(t, dir)
	l1 := symlinkTo(t, fifo, filepath.Join(dir, "l1"))
	l2 := symlinkTo(t, l1, filepath.Join(dir, "l2"))
	l3 := symlinkTo(t, l2, filepath.Join(dir, "l3"))
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"fifo":       fifo,
		"link":       l1,
		"link chain": l3,
		"directory":  sub,
	}
	for _, dev := range []string{"/dev/zero", "/dev/null"} {
		if _, err := os.Stat(dev); err == nil {
			cases[dev] = dev
		}
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			data, err := readRegular(t, fifo, path)
			if !errors.Is(err, ErrNotRegular) {
				t.Fatalf("err = %v, want ErrNotRegular", err)
			}
			if len(data) != 0 {
				t.Fatalf("read %d bytes", len(data))
			}
		})
	}
}

func TestReadRegularRefusesSocket(t *testing.T) {
	sock := listenUnix(t)
	if sock == "" {
		return
	}
	if _, err := readRegular(t, "", sock); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("err = %v, want ErrNotRegular", err)
	}
}

func TestReadRegularMissing(t *testing.T) {
	dir := t.TempDir()
	loopA, loopB := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	symlinkTo(t, loopB, loopA)
	symlinkTo(t, loopA, loopB)
	for name, path := range map[string]string{
		"missing":  filepath.Join(dir, "none"),
		"dangling": symlinkTo(t, filepath.Join(dir, "none"), filepath.Join(dir, "d")),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := readRegular(t, "", path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("err = %v, want ErrNotExist", err)
			}
		})
	}
	t.Run("loop", func(t *testing.T) {
		_, err := readRegular(t, "", loopA)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("err = %v, want a non-ErrNotExist error", err)
		}
	})
}

func TestReadRegularReads(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l := symlinkTo(t, file, filepath.Join(dir, "l"))
	for path, want := range map[string]string{file: "hello", l: "hello", empty: ""} {
		got, err := readRegular(t, "", path)
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %q, %v; want %q", filepath.Base(path), got, err, want)
		}
	}
}

func TestReadRegularUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads mode 000")
	}
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegular(t, "", p); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("err = %v, want ErrPermission", err)
	}
}

func TestReadRegularErrorHasNoContent(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := ReadRegular(sub)
	if err == nil || err.Error() != "read sub: "+ErrNotRegular.Error() {
		t.Fatalf("err = %v", err)
	}
}

// TestOpenRegularChecksOpenDescriptor is the open half alone: a path that was a
// regular file at the stat and a FIFO at the open (a swap) must not block and
// must be refused, because the type is read from the descriptor.
func TestOpenRegularChecksOpenDescriptor(t *testing.T) {
	dir := t.TempDir()
	fifo := newFifo(t, dir)
	_, err := readWithin(t, fifo, func() ([]byte, error) {
		f, err := openRegular(fifo)
		if f != nil {
			_ = f.Close()
		}
		return nil, err
	})
	if !errors.Is(err, ErrNotRegular) {
		t.Fatalf("err = %v, want ErrNotRegular", err)
	}
}

func TestOpenRegularReturnsRegular(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openRegular(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
}

func TestReadRegularBound(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, n int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got, err := ReadRegular(write("max", MaxReadSize)); err != nil || len(got) != MaxReadSize {
		t.Fatalf("exactly the limit: len %d, %v", len(got), err)
	}
	got, err := ReadRegular(write("over", MaxReadSize+1))
	if !errors.Is(err, ErrTooLarge) || len(got) != 0 {
		t.Fatalf("limit+1: len %d, %v; want ErrTooLarge and no data", len(got), err)
	}
	if err.Error() != "read over: file is too large" {
		t.Fatalf("text = %q", err)
	}
}

func TestReadRegularSparseHugeFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "huge")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// 64 MiB, not more: without the bound the test must fail, not fill the memory.
	if err := os.Truncate(p, 64<<20); err != nil {
		t.Skipf("no sparse file: %v", err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := readRegular(t, "", p)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 16<<20 {
		t.Fatalf("allocated %d bytes", got)
	}
}

func TestReason(t *testing.T) {
	_, err := ReadRegular(t.TempDir())
	if r := Reason(err); !errors.Is(r, ErrNotRegular) {
		t.Fatalf("Reason = %v", r)
	}
	if r := Reason(ErrTooLarge); !errors.Is(r, ErrTooLarge) {
		t.Fatalf("Reason of a bare error = %v", r)
	}
}
