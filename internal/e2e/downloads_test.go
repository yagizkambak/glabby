//go:build linux

package e2e

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var hostileFileNames = []string{
	"../../../etc/cron.d/x.zip", "/etc/passwd", "a\x00b.zip", "line\nbreak.zip", "\x1b]52;c;QQ==\x07.zip",
	"CON.zip", "nul", "COM1.txt", "aux", strings.Repeat("a", 4096) + ".zip", "evil\u202etxt.exe",
	"-rf.zip", ".hidden.zip", ".zip", "setup.exe", "x.lnk", "x.zip.exe", "..", ".", "a/b/c.tar.gz",
	`a\b.zip`, `C:\Windows\x.zip`, "~/x.zip", "$(touch pwned).zip", "x.zip:stream", "x.sh", "x.tar.gz.bat",
}

var (
	safeName     = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,255}$`)
	riskyEnding  = regexp.MustCompile(`(?i)\.(exe|lnk|bat|cmd|com|scr|ps1|sh|vbs|msi|dll|jar|html?)$`)
	reservedName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\.|$)`)
)

func mustBeSafeName(t *testing.T, name string) {
	t.Helper()
	if !safeName.MatchString(name) || name[0] == '.' || name[0] == '-' || reservedName.MatchString(name) {
		t.Fatalf("unsafe file name %q", name)
	}
	if riskyEnding.MatchString(name) && !strings.HasSuffix(name, ".jar") {
		t.Fatalf("file name %q keeps a risky ending", name)
	}
}

// TestDownloadNamesStayInsideTheDirectory saves a file of every hostile name.
// The file lands directly in the download directory under a clean name, is not
// executable, and nothing else appears anywhere in the home directory.
func TestDownloadNamesStayInsideTheDirectory(t *testing.T) {
	t.Parallel()
	for _, kind := range []fileKind{artifactKind, packageKind} {
		for i, name := range hostileFileNames {
			t.Run(kind.name+"/"+strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				checkSavedName(t, kind, name, i)
			})
		}
	}
}

func checkSavedName(t *testing.T, kind fileKind, name string, i int) {
	t.Helper()
	content := []byte("content-" + kind.name + "-" + strconv.Itoa(i))
	gl := newFake(t, true, both(kind.list(name, content), serveBytes(kind.route, content)))
	w := newWorld(t, gl)
	before := len(w.strays())
	s, mark := kind.begin(w)
	if got := s.outcome(mark, 8*time.Second); got != "saved" {
		t.Fatalf("outcome %q for name %q\n%s", got, name, tail(plainText(s.rawFrom(mark)), 600))
	}
	files := w.dlDirFiles()
	if len(files) != 1 {
		t.Fatalf("%d files saved", len(files))
	}
	mustBeSafeFile(t, w, files[0])
	mustBeSafeName(t, files[0].base())
	if string(files[0].data) != string(content) {
		t.Fatal("saved content differs from what the server sent")
	}
	if n := len(w.strays()); n != before {
		t.Fatalf("%d files appeared outside the download directory", n-before)
	}
	cleanScreen(t, s, true) // the app rings its bell when a download is saved
	s.quit()
	w.mustNotLeak()
}

// TestDownloadNeverOverwrites downloads once to learn the name the file gets,
// then puts a file, a symlink to a file outside and a dangling symlink at that
// name and downloads again. None of them may change, and the second download
// must have run: the bytes were requested and landed under another name.
func TestDownloadNeverOverwrites(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		kind    fileKind
		prepare func(t *testing.T, path, outside string) (planted string)
	}{
		{"file", artifactKind, plant("", func(t *testing.T, p, _ string) { mustWritePrecious(t, p) })},
		{"symlink", artifactKind, plant("", func(t *testing.T, p, o string) { mustSymlink(t, o, p) })},
		{"dangling symlink", artifactKind, plant("", func(t *testing.T, p, o string) { mustSymlink(t, o+".dangling", p) })},
		{"partial file", artifactKind, plant(".part", func(t *testing.T, p, _ string) { mustWritePrecious(t, p) })},
		{"partial symlink", artifactKind, plant(".part", func(t *testing.T, p, o string) { mustSymlink(t, o, p) })},
		{"package file", packageKind, plant("", func(t *testing.T, p, _ string) { mustWritePrecious(t, p) })},
		{"package symlink", packageKind, plant("", func(t *testing.T, p, o string) { mustSymlink(t, o, p) })},
		{"package partial file", packageKind, plant(".part", func(t *testing.T, p, _ string) { mustWritePrecious(t, p) })},
	}
	for _, c := range cases {
		t.Run(c.kind.name+"/"+c.name, func(t *testing.T) {
			t.Parallel()
			checkNoOverwrite(t, c.kind, c.prepare)
		})
	}
}

// plant makes prepare for a download: it puts something at the final name plus
// suffix and returns where.
func plant(suffix string, put func(t *testing.T, path, outside string)) func(t *testing.T, path, outside string) string {
	return func(t *testing.T, path, outside string) string {
		t.Helper()
		put(t, path+suffix, outside)
		return path + suffix
	}
}

func checkNoOverwrite(t *testing.T, kind fileKind, prepare func(t *testing.T, path, outside string) string) {
	t.Helper()
	content := []byte("new-content")
	gl := newFake(t, true, both(kind.list("checksums.zip", content), serveBytes(kind.route, content)))
	w := newWorld(t, gl)
	first, mark := kind.begin(w)
	if got := first.outcome(mark, 8*time.Second); got != "saved" {
		t.Fatalf("the first download: %q", got)
	}
	first.quit()
	files := w.dlDirFiles()
	if len(files) != 1 {
		t.Fatalf("%d files after the first download", len(files))
	}
	target := files[0].path
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(w.home, "outside.txt")
	mustWritePrecious(t, outside)
	planted := prepare(t, target, outside)
	asked := gl.count(kind.route)
	s, mark := kind.begin(w)
	if got := s.outcome(mark, 8*time.Second); got != "saved" {
		t.Fatalf("the second download over %s: outcome %q", filepath.Base(target), got)
	}
	if gl.count(kind.route) == asked {
		t.Fatal("the second download never asked for the bytes")
	}
	mustBeUntouched(t, planted, outside)
	var fresh []dlFile
	for _, f := range w.dlDirFiles() {
		if f.path != planted {
			fresh = append(fresh, f)
		}
	}
	if len(fresh) != 1 || string(fresh[0].data) != "new-content" {
		t.Fatalf("want the new bytes under one other name, got %v", fresh)
	}
	mustBeSafeFile(t, w, fresh[0])
	cleanScreen(t, s, true)
	s.quit()
}

// mustBeUntouched checks what the planted file, link and outside file hold.
func mustBeUntouched(t *testing.T, target, outside string) {
	t.Helper()
	if b, _ := os.ReadFile(outside); string(b) != "PRECIOUS" {
		t.Fatalf("the file outside the directory changed: %q", b)
	}
	if _, err := os.Stat(outside + ".dangling"); err == nil {
		t.Fatal("the download created the target of a dangling symlink")
	}
	fi, err := os.Lstat(target)
	if err != nil {
		t.Fatalf("the file at the target is gone: %v", err)
	}
	if fi.Mode().IsRegular() {
		if b, _ := os.ReadFile(target); string(b) != "PRECIOUS" {
			t.Fatalf("the file was overwritten: %q", b)
		}
	} else if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the target became %v", fi.Mode())
	}
}

func mustWritePrecious(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, []byte("PRECIOUS"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// TestDownloadJobNamesStayInsideTheDirectory gives the job a hostile name: the
// name of the saved artifact is built from it, so it must come out clean.
func TestDownloadJobNamesStayInsideTheDirectory(t *testing.T) {
	t.Parallel()
	for i, name := range hostileFileNames {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			content := []byte("content-job-" + strconv.Itoa(i))
			renamed := answerOn("gql:graph", func(w http.ResponseWriter, _ *http.Request) {
				jsonOK(w, bytes.ReplaceAll(fixture("graph.json"), []byte(`"compile"`), []byte(jsonString(name))))
			})
			gl := newFake(t, true, both(renamed, artifactKind.list("a.zip", content), serveBytes("artifact", content)))
			w := newWorld(t, gl)
			before := len(w.strays())
			s := w.start()
			s.mustSee("glabby", 8*time.Second)
			s.drive([]string{"?#1428", "\r", "?upstream", "d", "?FILE"})
			mark := s.rawLen()
			s.send("\r")
			if got := s.outcome(mark, 8*time.Second); got != "saved" {
				t.Fatalf("outcome %q for job name %q", got, name)
			}
			files := w.dlDirFiles()
			if len(files) != 1 {
				t.Fatalf("%d files saved", len(files))
			}
			mustBeSafeFile(t, w, files[0])
			mustBeSafeName(t, files[0].base())
			if n := len(w.strays()); n != before {
				t.Fatalf("%d files appeared outside the download directory", n-before)
			}
			cleanScreen(t, s, true)
			s.quit()
		})
	}
}
