//go:build linux

package e2e

import (
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// listedSize is what the list says the file has.
const listedSize = 1000

// sizeCase is one lying or endless download.
type sizeCase struct {
	name  string
	serve func(w http.ResponseWriter, r *http.Request)
	only  string // "" for every kind, else the one kind that has this check
}

var sizeCases = []sizeCase{
	{"content length larger than the list", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(listedSize*2))
		_, _ = w.Write([]byte(strings.Repeat("x", listedSize*2)))
	}, ""},
	{"content length smaller than the list", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte(strings.Repeat("x", 10)))
	}, ""},
	{"content length promises more than comes", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(listedSize))
		_, _ = w.Write([]byte(strings.Repeat("x", 100)))
	}, ""},
	{"no length and endless", func(w http.ResponseWriter, r *http.Request) {
		pump(w, r, []byte(strings.Repeat("x", 64<<10)), gib)
	}, ""},
	// chunked: the end is announced by the server, not by a length
	{"no length and shorter than the list", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 100)))
		w.(http.Flusher).Flush()
	}, ""},
	{"no length and longer than the list", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", listedSize*5)))
		w.(http.Flusher).Flush()
	}, ""},
	// only package files carry a hash; an artifact list has none to compare
	{"exact length but different bytes than the hash", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(listedSize))
		_, _ = w.Write([]byte(strings.Repeat("y", listedSize)))
	}, "package"},
}

// TestDownloadWithLyingSizesLeavesNothing serves every size lie for an
// artifact and a package file. The download fails, and no file and no partial
// file stays in the directory.
func TestDownloadWithLyingSizesLeavesNothing(t *testing.T) {
	t.Parallel()
	for _, kind := range []fileKind{artifactKind, packageKind} {
		for _, c := range sizeCases {
			t.Run(kind.name+"/"+c.name, func(t *testing.T) {
				if c.only != "" && c.only != kind.name {
					t.Skip("check of the other kind")
				}
				if strings.HasPrefix(c.name, "no length") && testing.Short() {
					t.Skip("long stream")
				}
				t.Parallel()
				checkLyingSize(t, kind, c.serve)
			})
		}
	}
}

func checkLyingSize(t *testing.T, kind fileKind, serve func(http.ResponseWriter, *http.Request)) {
	t.Helper()
	listed := []byte(strings.Repeat("x", listedSize))
	gl := newFake(t, true, both(kind.list("data.zip", listed), answerOn(kind.route, serve)))
	w := newWorld(t, gl)
	s, mark := kind.begin(w)
	if got := s.outcome(mark, 10*time.Second); got != "download failed" {
		t.Fatalf("outcome %q; want a failure\n%s", got, tail(plainText(s.rawFrom(mark)), 500))
	}
	if gl.count(kind.route) == 0 {
		t.Fatal("the bytes were never requested")
	}
	if !w.waitDirEmpty() {
		t.Fatalf("files left behind: %v", w.dlDirFiles())
	}
	if peak := s.peakRSSKiB(); peak > peakRSSLimitKiB {
		t.Fatalf("peak RSS %d KiB", peak)
	}
	cleanScreen(t, s, true)
	s.quit()
}

// endless writes 64 KiB chunks until the client goes away, counting them.
func endless(sent *atomic.Int64) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		chunk := []byte(strings.Repeat("x", 64<<10))
		fl := w.(http.Flusher)
		for alive(r) {
			n, err := w.Write(chunk)
			sent.Add(int64(n))
			if err != nil {
				return
			}
			fl.Flush()
		}
	}
}

// TestDownloadStopsReadingAnEndlessBody serves a body without a length that
// never ends. The app stops reading shortly after the listed size, so the
// server's writes stall; they must not get anywhere near the gibibyte.
func TestDownloadStopsReadingAnEndlessBody(t *testing.T) {
	t.Parallel()
	for _, kind := range []fileKind{artifactKind, packageKind} {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			var sent atomic.Int64
			serve := endless(&sent)
			listed := []byte(strings.Repeat("x", listedSize))
			gl := newFake(t, true, both(kind.list("data.zip", listed), answerOn(kind.route, serve)))
			w := newWorld(t, gl)
			s, mark := kind.begin(w)
			if got := s.outcome(mark, 10*time.Second); got != "download failed" {
				t.Fatalf("outcome %q; want a failure", got)
			}
			if n := sent.Load(); n < 1 || n > 64<<20 {
				t.Fatalf("the server wrote %d bytes: the app did not stop reading (or never started)", n)
			}
			if !w.waitDirEmpty() {
				t.Fatalf("files left behind: %v", w.dlDirFiles())
			}
			s.quit()
		})
	}
}

// TestDownloadTooBigForTheLimit lists a file above download_max_size: the
// dialog refuses it and the bytes are never requested.
func TestDownloadTooBigForTheLimit(t *testing.T) {
	t.Parallel()
	gl := newFake(t, true, both(
		answerOn("gql:artifacts", func(w http.ResponseWriter, _ *http.Request) {
			jsonOK(w, []byte(artifactList("big.zip", 10<<20)))
		}),
		answerOn("artifact", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(10<<20))
			pump(w, r, []byte(strings.Repeat("x", 64<<10)), 10<<20)
		}),
	))
	w := newWorld(t, gl)
	w.writeConfig(w.config(testProject, "download_max_size: 64KiB\n"))
	s := w.start()
	s.mustSee("glabby", 8*time.Second)
	s.drive([]string{"?#1428", "\r", "?compile", "d", "?Download artifact"})
	mark := s.rawLen()
	s.send("\r")
	// the dialog says why, which shows it saw the size and the limit
	s.mustSee("larger than download_max_size", 4*time.Second)
	if got := s.outcome(mark, 0); got != "" {
		t.Fatalf("a file above the limit ended with %q", got)
	}
	if n := gl.count("artifact"); n != 0 {
		t.Fatalf("%d requests for a file above the limit", n)
	}
	if !w.waitDirEmpty() {
		t.Fatalf("files left behind: %v", w.dlDirFiles())
	}
	cleanScreen(t, s, true)
	s.quit()
}

// TestDownloadCancelRemovesThePartialFile starts a slow download, waits for
// the partial file, cancels, and expects the directory to be empty again.
func TestDownloadCancelRemovesThePartialFile(t *testing.T) {
	t.Parallel()
	for _, kind := range []fileKind{artifactKind, packageKind} {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			checkCancel(t, kind)
		})
	}
}

// slowBody sends a kibibyte every 50 ms for as long as the client listens.
func slowBody(total int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(total))
		fl := w.(http.Flusher)
		for alive(r) {
			if _, err := w.Write([]byte(strings.Repeat("x", 1024))); err != nil {
				return
			}
			fl.Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func checkCancel(t *testing.T, kind fileKind) {
	t.Helper()
	total := 1 << 20
	listed := []byte(strings.Repeat("x", total))
	gl := newFake(t, true, both(kind.list("data.zip", listed), answerOn(kind.route, slowBody(total))))
	w := newWorld(t, gl)
	s, _ := kind.begin(w)
	deadline := time.Now().Add(5 * time.Second)
	for len(w.dlDirFiles()) == 0 && time.Now().Before(deadline) {
		time.Sleep(pollEvery)
	}
	if len(w.dlDirFiles()) == 0 {
		t.Fatal("no partial file appeared while downloading")
	}
	mark := s.rawLen()
	s.send("d")
	time.Sleep(300 * time.Millisecond)
	s.send("y")
	if got := s.outcome(mark, 5*time.Second); got != "download canceled" {
		t.Fatalf("outcome %q\n%s", got, tail(plainText(s.rawFrom(mark)), 500))
	}
	if !w.waitDirEmpty() {
		t.Fatalf("files left behind: %v", w.dlDirFiles())
	}
	cleanScreen(t, s, true)
	s.quit()
}
