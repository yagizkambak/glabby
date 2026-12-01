package telemetry

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

// idFile lives in the state directory, not in config.yaml: configs are often
// synced between machines through dotfiles, which would link the installs.
const idFile = "install_id"

// InstallID returns the install id kept in dir, creating it on first use.
func InstallID(dir string) (string, error) { return installID(dir, false) }

// ResetInstallID replaces the install id with a fresh one.
func ResetInstallID(dir string) (string, error) { return installID(dir, true) }

func installID(dir string, renew bool) (string, error) {
	unlock, err := fsutil.Lock(filepath.Join(dir, idFile+".lock"))
	if err != nil {
		return "", fmt.Errorf("telemetry: install id: %w", err)
	}
	defer unlock()
	path := filepath.Join(dir, idFile)
	if !renew {
		if id, ok := readID(path); ok {
			return id, nil
		}
	}
	id, err := NewInstallID()
	if err != nil {
		return "", err
	}
	if err := fsutil.WriteFileAtomic(path, []byte(id+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("telemetry: install id: %w", err)
	}
	return id, nil
}

// readID accepts a regular file holding one UUIDv4.
func readID(path string) (string, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 64 {
		return "", false
	}
	raw, err := os.ReadFile(path)
	id := strings.TrimSpace(string(raw))
	return id, err == nil && uuidPattern.MatchString(id)
}

// NewInstallID returns a random UUIDv4. It is derived from nothing about the
// machine or the user.
func NewInstallID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("telemetry: no randomness for an install id")
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

// ReadInstallID returns the install id kept in dir without creating anything.
func ReadInstallID(dir string) (string, bool) { return readID(filepath.Join(dir, idFile)) }
