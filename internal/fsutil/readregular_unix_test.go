//go:build unix

package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestOpenRegularClearsNonblock(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openRegular(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	rc, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var flags int
	var ferr error
	if err := rc.Control(func(fd uintptr) { flags, ferr = unix.FcntlInt(fd, unix.F_GETFL, 0) }); err != nil || ferr != nil {
		t.Fatal(err, ferr)
	}
	if flags&unix.O_NONBLOCK != 0 {
		t.Fatal("O_NONBLOCK is still set after the open")
	}
	if flags&unix.O_ACCMODE != unix.O_RDONLY {
		t.Fatalf("flags %#x are not read-only", flags)
	}
}

func TestOpenRetryingWaitsOutEAGAIN(t *testing.T) {
	calls := 0
	open := func(p string) (*os.File, error) {
		calls++
		if calls < 4 {
			return nil, &os.PathError{Op: "open", Path: p, Err: unix.EAGAIN}
		}
		return os.Open(os.DevNull)
	}
	f, err := openRetrying("x", 2*time.Second, open)
	if err != nil || calls != 4 {
		t.Fatalf("calls %d, err %v", calls, err)
	}
	_ = f.Close()
}

func TestOpenRetryingGivesUp(t *testing.T) {
	calls := 0
	open := func(p string) (*os.File, error) {
		calls++
		return nil, &os.PathError{Op: "open", Path: p, Err: unix.EAGAIN}
	}
	start := time.Now()
	if _, err := openRetrying("x", 100*time.Millisecond, open); !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d < 100*time.Millisecond || d > 2*time.Second || calls < 2 {
		t.Fatalf("after %v, %d calls", d, calls)
	}
}

func TestOpenRetryingOtherErrorAtOnce(t *testing.T) {
	calls := 0
	open := func(p string) (*os.File, error) {
		calls++
		return nil, &os.PathError{Op: "open", Path: p, Err: unix.EACCES}
	}
	if _, err := openRetrying("x", time.Second, open); !errors.Is(err, os.ErrPermission) || calls != 1 {
		t.Fatalf("calls %d, err %v", calls, err)
	}
}
