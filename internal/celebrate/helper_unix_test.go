//go:build !windows

package celebrate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// record is what the fake helper saw.
type record struct {
	Args  []string
	Env   []string
	Stdin []byte
	File  []byte // content of the last argument, if it is a file
	Mode  os.FileMode
	Dir   string
}

// TestMain turns the test binary into a fake player when it is started under
// the name aplay, paplay or afplay. Its HOME names a directory with an
// optional "mode" file (fail, hang) and receives "record.json".
func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "aplay", "paplay", "afplay":
		// syscall.Exit skips the race runtime's one-second exit delay.
		syscall.Exit(fakeHelper())
	}
	os.Exit(m.Run())
}

func fakeHelper() int {
	if len(os.Args) == 2 && os.Args[1] == "child" {
		time.Sleep(time.Hour) // not select{}: the runtime would report a deadlock and exit
	}
	home := os.Getenv("HOME")
	rec := record{Args: os.Args[1:], Env: os.Environ()}
	rec.Dir, _ = os.Getwd()
	if n := len(os.Args); n > 1 && filepath.IsAbs(os.Args[n-1]) {
		rec.File, _ = os.ReadFile(os.Args[n-1])           //nolint:gosec // the fake helper reads the path it was given
		if st, err := os.Stat(os.Args[n-1]); err == nil { //nolint:gosec // same
			rec.Mode = st.Mode().Perm()
		}
	}
	rec.Stdin, _ = io.ReadAll(os.Stdin)
	b, _ := json.Marshal(rec)
	_ = os.WriteFile(filepath.Join(home, "record.json"), b, 0o600) //nolint:gosec // same
	mode, _ := os.ReadFile(filepath.Join(home, "mode"))            //nolint:gosec // same
	switch string(mode) {
	case "fork":
		c := exec.CommandContext(context.Background(), os.Args[0], "child") //nolint:gosec // same
		c.Env, c.Stdout, c.Dir = []string{"HOME=" + home + "/child"}, nil, home
		if c.Start() != nil {
			return 4
		}
		_ = os.WriteFile(filepath.Join(home, "childpid"), []byte(strconv.Itoa(c.Process.Pid)), 0o600) //nolint:gosec // same
		if f, err := os.OpenFile(filepath.Join(home, "ready"), os.O_WRONLY, 0); err == nil {          //nolint:gosec // same
			_, _ = f.WriteString("x")
		}
		time.Sleep(time.Hour) // not select{}: the runtime would report a deadlock and exit
	case "fail":
		return 3
	case "hang":
		f, err := os.OpenFile(filepath.Join(home, "ready"), os.O_WRONLY, 0) //nolint:gosec // same
		if err == nil {
			_, _ = f.WriteString("x")
		}
		time.Sleep(time.Hour) // not select{}: the runtime would report a deadlock and exit
	}
	return 0
}

type rig struct {
	home string
	p    *Player
}

// newRig builds a player whose helper is this test binary under name.
// The fake environment also holds GITLAB_TOKEN, which must never reach it.
func newRig(t *testing.T, name, goos, mode string) *rig {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(t.TempDir(), name)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, bin); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "mode"), []byte(mode), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(home, "ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"PATH": "/usr/bin", "HOME": home, "DISPLAY": ":0", "GITLAB_TOKEN": "glpat-secret", "LANG": "C"}
	p := NewPlayer(func(k string) string { return env[k] }, goos, func(n string) (string, error) {
		if n == name {
			return bin, nil
		}
		return "", errors.New("not found")
	}, false)
	if p == nil {
		t.Fatal("no player")
	}
	return &rig{home: home, p: p}
}

func (r *rig) record(t *testing.T) record {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.home, "record.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec record
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// waitReady blocks until the hanging helper is running (no sleeps).
func (r *rig) waitReady(t *testing.T) {
	t.Helper()
	f, err := os.Open(filepath.Join(r.home, "ready"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	_, _ = io.ReadFull(f, make([]byte, 1))
}
