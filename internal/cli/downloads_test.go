package cli

import (
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/download"
)

func writeCfg(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunTUIRejectsBadMaxSize(t *testing.T) {
	p := writeCfg(t, "current-context: work\ncontexts:\n- name: work\n  host: gitlab.com\ndownload_max_size: lots\n")
	o := &options{}
	o.configPath = p
	err := runTUI(o, "", "", "", nil, false, true, true)
	if err == nil || !strings.Contains(err.Error(), "download_max_size") {
		t.Fatalf("err = %v, want one naming download_max_size", err)
	}
}

func TestNewDownloadsUsesConfig(t *testing.T) {
	dir := t.TempDir()
	p := writeCfg(t, "download_dir: "+dir+"\ndownload_max_size: 10MiB\n")
	m, err := newDownloads(p)
	if err != nil || m == nil || m.Limit() != 10<<20 {
		t.Fatalf("m = %v, err = %v", m, err)
	}
}

func TestRunClosesDownloadsOnExit(t *testing.T) {
	m := download.New(t.TempDir(), true, 1<<20)
	wantErr := errors.New("boom")
	err := runClosing(func() (tea.Model, error) { return nil, wantErr }, m)
	if !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want %v", err, wantErr)
	}
	if _, err := m.Run(download.Request{}); !errors.Is(err, download.ErrCanceled) {
		t.Fatalf("manager still accepts downloads after exit: %v", err)
	}
}

func TestHangupQuits(t *testing.T) {
	if signal.Ignored(syscall.SIGHUP) {
		t.Skip("SIGHUP is ignored by the parent")
	}
	quit := make(chan struct{})
	stop := onHangup(func() { close(quit) })
	defer stop()
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(syscall.SIGHUP); err != nil {
		t.Skipf("cannot send SIGHUP here: %v", err)
	}
	select {
	case <-quit:
	case <-time.After(5 * time.Second):
		t.Fatal("SIGHUP did not quit")
	}
}
