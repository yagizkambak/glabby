//go:build linux

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// artifactList answers the artifact list of a job with one archive.
func artifactList(name string, size int) string {
	return `{"data":{"project":{"job":{"name":"compile","artifacts":{"nodes":[{"name":` + jsonString(name) +
		`,"fileType":"ARCHIVE","size":"` + strconv.Itoa(size) + `","expireAt":"2099-01-01T00:00:00Z"}]}}}}}`
}

// packageDetail is the package fixture with one file of the given name, size
// and content hash.
func packageDetail(name string, size int, sum string) []byte {
	var doc map[string]any
	_ = json.Unmarshal(fixture("package_details.json"), &doc)
	pkg := doc["data"].(map[string]any)["package"].(map[string]any)
	pkg["packageFiles"] = map[string]any{
		"pageInfo": map[string]any{"hasNextPage": false},
		"nodes": []any{map[string]any{
			"id": "gid://gitlab/Packages::PackageFile/8000003", "fileName": name,
			"size": strconv.Itoa(size), "fileSha256": sum, "fileMetadata": nil,
		}},
	}
	b, _ := json.Marshal(doc)
	return b
}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// fileKind is what a download test drives: the keys that start it, the route
// that serves the bytes and the list it needs.
type fileKind struct {
	name  string
	route string   // the download route
	keys  []string // up to and including the key that starts the download
	list  func(name string, content []byte) responder
}

var (
	artifactKind = fileKind{"artifact", "artifact", []string{"?#1428", "\r", "?compile", "d", "?FILE", "\r"}, func(name string, c []byte) responder {
		return answerOn("gql:artifacts", func(w http.ResponseWriter, _ *http.Request) {
			jsonOK(w, []byte(artifactList(name, len(c))))
		})
	}}
	packageKind = fileKind{"package", "pkgfile", []string{":pkg", "?app-cli", "\r", "?FILE", "d", "?Download file", "\r"}, func(name string, c []byte) responder {
		return answerOn("gql:pkgdetail", func(w http.ResponseWriter, _ *http.Request) {
			jsonOK(w, packageDetail(name, len(c), sha(c)))
		})
	}}
)

// both serves two responders, the first that handles a route wins.
func both(rs ...responder) responder {
	return func(route string, w http.ResponseWriter, r *http.Request, b []byte) bool {
		for _, f := range rs {
			if f != nil && f(route, w, r, b) {
				return true
			}
		}
		return false
	}
}

// serveBytes answers the download route with content.
func serveBytes(route string, content []byte) responder {
	return answerOn(route, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		_, _ = w.Write(content)
	})
}

// outcome waits for the result toast of a download after mark.
func (s *session) outcome(mark int, d time.Duration) string {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		txt := plainText(s.rawFrom(mark))
		for _, k := range []string{"saved ", "download failed", "download canceled"} {
			if strings.Contains(txt, k) {
				return strings.TrimSpace(k)
			}
		}
		time.Sleep(pollEvery)
	}
	return ""
}

// start runs the keys of a download and returns the session and the position
// in the output before the last key.
func (k fileKind) begin(w *world) (*session, int) {
	s := w.start()
	s.mustSee("glabby", 8*time.Second)
	s.drive(k.keys[:len(k.keys)-1])
	mark := s.rawLen()
	s.send(k.keys[len(k.keys)-1])
	return s, mark
}

// dlFile is a regular file somewhere under the home directory that no test
// put there.
type dlFile struct {
	path string
	mode fs.FileMode
	data []byte
}

// strays lists every file under the home directory except the config and the
// state of the app and the download directory (see dlDirFiles).
func (w *world) strays() []dlFile {
	skip := func(p string) bool { return p == w.cfgDir || p == w.stateDir || p == w.dlDir }
	var out []dlFile
	for _, p := range listFiles(w.home, skip) {
		if fi, err := os.Lstat(p); err == nil {
			out = append(out, dlFile{path: p, mode: fi.Mode()})
		}
	}
	return out
}

// dlDirFiles lists the download directory recursively.
func (w *world) dlDirFiles() []dlFile {
	var out []dlFile
	for _, p := range listFiles(w.dlDir, nil) {
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		data, _ := os.ReadFile(p)
		out = append(out, dlFile{path: p, mode: fi.Mode(), data: data})
	}
	return out
}

func (f dlFile) base() string { return filepath.Base(f.path) }

// waitDirEmpty waits up to 3 s until the download directory holds no file.
func (w *world) waitDirEmpty() bool {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(w.dlDirFiles()) == 0 {
			return true
		}
		time.Sleep(pollEvery)
	}
	return len(w.dlDirFiles()) == 0
}

func mustBeSafeFile(t *testing.T, w *world, f dlFile) {
	t.Helper()
	if !f.mode.IsRegular() {
		t.Fatalf("%s is not a regular file: %v", f.path, f.mode)
	}
	if f.mode.Perm()&0o133 != 0 {
		t.Fatalf("%s has mode %v: executable or writable by others", f.base(), f.mode.Perm())
	}
	if filepath.Dir(f.path) != w.dlDir {
		t.Fatalf("%s is not directly in the download directory", f.path)
	}
}
