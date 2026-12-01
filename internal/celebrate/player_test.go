//go:build !windows

package celebrate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestPlayerAplayArgvEnvStdin(t *testing.T) {
	r := newRig(t, "aplay", "linux", "")
	m := Hallelujah()
	if err := r.p.Play(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	rec := r.record(t)
	if !slices.Equal(rec.Args, []string{"-q", "-"}) {
		t.Errorf("argv = %v", rec.Args)
	}
	if !bytes.Equal(rec.Stdin, m.WAV()) {
		t.Errorf("stdin is not the WAV (%d bytes)", len(rec.Stdin))
	}
	want := []string{"PATH=/usr/bin", "HOME=" + r.home, "DISPLAY=:0"}
	got := slices.Clone(rec.Env)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("env = %v, want %v", got, want)
	}
}

func TestPlayerChildHasNoToken(t *testing.T) {
	r := newRig(t, "aplay", "linux", "")
	if err := r.p.Play(t.Context(), Christmas()); err != nil {
		t.Fatal(err)
	}
	for _, e := range r.record(t).Env {
		if strings.Contains(e, "GITLAB_TOKEN") || strings.Contains(e, "glpat") {
			t.Fatalf("token leaked into the child environment: %s", e)
		}
	}
}

// tempDirOf returns the private directory of the temp file the helper saw.
func tempDirOf(t *testing.T, rec record) string {
	t.Helper()
	if len(rec.Args) != 1 {
		t.Fatalf("argv = %v, want one temp file", rec.Args)
	}
	return filepath.Dir(rec.Args[0])
}

func TestPlayerPaplayTempFileRemovedAfterSuccess(t *testing.T) {
	r := newRig(t, "paplay", "linux", "")
	m := Christmas()
	if err := r.p.Play(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	rec := r.record(t)
	if !bytes.Equal(rec.File, m.WAV()) || rec.Mode != 0o600 {
		t.Errorf("temp file: %d bytes, mode %v", len(rec.File), rec.Mode)
	}
	if len(rec.Stdin) != 0 {
		t.Errorf("stdin = %d bytes, want none", len(rec.Stdin))
	}
	if _, err := os.Stat(tempDirOf(t, rec)); !os.IsNotExist(err) {
		t.Errorf("temp dir still there: %v", err)
	}
}

func TestPlayerTempFileRemovedAfterFailure(t *testing.T) {
	r := newRig(t, "afplay", "darwin", "fail")
	if err := r.p.Play(t.Context(), Christmas()); err == nil {
		t.Fatal("want an error from a failing helper")
	}
	if _, err := os.Stat(tempDirOf(t, r.record(t))); !os.IsNotExist(err) {
		t.Errorf("temp dir still there: %v", err)
	}
}

func TestPlayerTempFileRemovedAfterCancel(t *testing.T) {
	r := newRig(t, "paplay", "linux", "hang")
	ctx, cancel := context.WithCancel(t.Context())
	errc := make(chan error, 1)
	go func() { errc <- r.p.Play(ctx, Christmas()) }()
	r.waitReady(t)
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Play = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(tempDirOf(t, r.record(t))); !os.IsNotExist(err) {
		t.Errorf("temp dir still there: %v", err)
	}
}

func TestPlayerBusy(t *testing.T) {
	r := newRig(t, "aplay", "linux", "hang")
	errc := make(chan error, 1)
	go func() { errc <- r.p.Play(t.Context(), Hallelujah()) }()
	r.waitReady(t)
	if err := r.p.Play(t.Context(), Christmas()); !errors.Is(err, ErrBusy) {
		t.Errorf("second Play = %v, want ErrBusy", err)
	}
	r.p.Close()
	if err := <-errc; !errors.Is(err, ErrClosed) {
		t.Errorf("stopped Play = %v, want ErrClosed", err)
	}
}

func TestPlayerFreeAfterMelody(t *testing.T) {
	r := newRig(t, "aplay", "linux", "")
	for range 2 {
		if err := r.p.Play(t.Context(), Christmas()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPlayerClosedRefusesPlay(t *testing.T) {
	r := newRig(t, "aplay", "linux", "")
	r.p.Close() // idle
	if err := r.p.Play(t.Context(), Christmas()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Play after Close = %v, want ErrClosed", err)
	}
	if _, err := os.Stat(filepath.Join(r.home, "record.json")); !os.IsNotExist(err) {
		t.Error("the helper ran after Close")
	}
	r.p.Close()
}

func TestPlayerHelperDir(t *testing.T) {
	r := newRig(t, "aplay", "linux", "")
	if err := r.p.Play(t.Context(), Christmas()); err != nil {
		t.Fatal(err)
	}
	if dir := r.record(t).Dir; dir != "/" {
		t.Errorf("helper dir = %q, want /", dir)
	}
}

func TestPlayerRelativeTempDir(t *testing.T) {
	r := newRig(t, "paplay", "linux", "")
	t.Chdir(t.TempDir())
	if err := os.Mkdir("-x", 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", "-x")
	m := Christmas()
	if err := r.p.Play(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if rec := r.record(t); !filepath.IsAbs(rec.Args[0]) || !bytes.Equal(rec.File, m.WAV()) {
		t.Errorf("argv = %v, %d bytes read", rec.Args, len(rec.File))
	}
	if left, _ := os.ReadDir("-x"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestPlayerKilledAfterGrace(t *testing.T) {
	r := newRig(t, "aplay", "linux", "hang")
	r.p.grace = 300 * time.Millisecond
	f, ferr := os.OpenFile(filepath.Join(r.home, "ready"), os.O_RDWR, 0) // a reader, so the helper reaches its hang
	if ferr != nil {
		t.Fatal(ferr)
	}
	defer func() { _ = f.Close() }()
	err := r.p.Play(t.Context(), Melody{bpm: 60, steps: []step{{"A4", .01}}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Play = %v, want DeadlineExceeded", err)
	}
}

func TestPlayerKillsForkedChild(t *testing.T) {
	r := newRig(t, "aplay", "linux", "fork")
	errc := make(chan error, 1)
	go func() { errc <- r.p.Play(t.Context(), Hallelujah()) }()
	r.waitReady(t)
	b, err := os.ReadFile(filepath.Join(r.home, "childpid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(b))
	if err != nil {
		t.Fatal(err)
	}
	r.p.Close()
	if perr := <-errc; !errors.Is(perr, ErrClosed) {
		t.Errorf("Play = %v, want ErrClosed", perr)
	}
	for range 200 { // an orphan is reaped by init, shortly after the kill
		if st, rerr := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); rerr == nil && strings.Contains(string(st), ") Z ") {
			return
		}
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Error("the forked child survived Close")
}

func TestPlayerCloseStopsMelody(t *testing.T) {
	r := newRig(t, "aplay", "linux", "hang")
	errc := make(chan error, 1)
	go func() { errc <- r.p.Play(t.Context(), Hallelujah()) }()
	r.waitReady(t)
	r.p.Close()
	if err := <-errc; !errors.Is(err, ErrClosed) {
		t.Fatalf("stopped Play = %v, want ErrClosed", err)
	}
}
