package clipboard

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestClipboardOSC52(t *testing.T) {
	var out bytes.Buffer
	ran := false
	w := New(&out, func(string) string { return "" }, func(string, string) error { ran = true; return nil })
	if err := w.Copy("hello"); err != nil {
		t.Fatal(err)
	}
	want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("hello")) + "\a"
	if out.String() != want {
		t.Fatalf("got %q want %q", out.String(), want)
	}
	if ran {
		t.Fatal("clip.exe must not run outside WSL")
	}
}

func TestClipboardWSLAlsoRunsClipExe(t *testing.T) {
	var out bytes.Buffer
	var name, stdin string
	w := New(&out, func(k string) string {
		if k == "WSL_DISTRO_NAME" {
			return "Ubuntu"
		}
		return ""
	}, func(n, s string) error { name, stdin = n, s; return nil })
	if err := w.Copy("a\nb"); err != nil {
		t.Fatal(err)
	}
	if name != "clip.exe" || stdin != "a\x00\n\x00b\x00" {
		t.Fatalf("run(%q, %q)", name, stdin)
	}
	if out.Len() == 0 {
		t.Fatal("OSC 52 must still be written")
	}
}

func TestClipboardClipExeUTF16(t *testing.T) {
	var stdin string
	w := New(&bytes.Buffer{}, func(string) string { return "Ubuntu" }, func(_, s string) error { stdin = s; return nil })
	if err := w.Copy("şğı✓"); err != nil {
		t.Fatal(err)
	}
	want := "\x5f\x01" + "\x1f\x01" + "\x31\x01" + "\x13\x27"
	if stdin != want {
		t.Fatalf("got %q want %q", stdin, want)
	}
}

func TestClipboardCommandTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	script := filepath.Join(t.TempDir(), "hang.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil { //nolint:gosec // the script must be executable
		t.Fatal(err)
	}
	start := time.Now()
	err := runCommand(script, "text", 100*time.Millisecond)
	if err == nil {
		t.Fatal("want an error from the killed command")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("command not stopped by timeout: %v", d)
	}
}

// The shares were checked against a real clip.exe (Windows 11, 2026-11-29).
func TestClipboardClipExeOnlyForTextItReads(t *testing.T) {
	for text, want := range map[string]bool{
		"docker pull registry.example:5050/shop/api:1.2": true,
		"a": true, "ş": true, "Başarılı olmadı": true, "✓ build passed": true, "✓ ok": true,
		"✓": false, "✓a": false, "✓ab": false, "中文": false, "😀": false, "": false,
	} {
		ran := false
		w := New(&bytes.Buffer{}, func(string) string { return "Ubuntu" }, func(_, stdin string) error {
			ran = true
			if strings.HasPrefix(stdin, "\xff\xfe") {
				t.Errorf("%q: BOM sent", text)
			}
			return nil
		})
		if err := w.Copy(text); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if ran != want {
			t.Errorf("%q: clip.exe ran = %v, want %v", text, ran, want)
		}
	}
}

func TestClipboardChildEnvHasNoGitLabCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "env.txt")
	script := filepath.Join(dir, "clip.sh")
	body := "#!/bin/sh\n/usr/bin/env > '" + out + "'\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil { //nolint:gosec // the script must be executable
		t.Fatal(err)
	}
	t.Setenv("GITLAB_TOKEN", "fake-token-value")
	t.Setenv("GITLAB_HOST", "evil.example")
	t.Setenv("HOME", "/home/childtest")
	if err := runCommand(script, "text", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := "\n" + string(b) // names at a line start: a CI variable may mention them in its text
	for _, bad := range []string{"\nGITLAB_TOKEN=", "\nGITLAB_HOST=", "fake-token-value", "evil.example"} {
		if strings.Contains(got, bad) {
			t.Errorf("child environment contains %q", bad)
		}
	}
	for _, want := range []string{"PATH=", "HOME=/home/childtest"} {
		if !strings.Contains(got, want) {
			t.Errorf("child environment lacks %q", want)
		}
	}
}
