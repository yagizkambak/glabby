//go:build linux

package e2e

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
)

var (
	binPath string // the glabby binary, built once
	caFile  string // the test CA in PEM form
	theCA   *testCA

	// telemetrySink is the endpoint the binary under test is built with; only
	// the positive control of the telemetry tests may make the binary use it.
	telemetrySink *sink
	// sinkExpected counts the requests the positive control is meant to make.
	sinkExpected atomic.Int64
)

func TestMain(m *testing.M) { os.Exit(run(m)) }

// unavailable says what the package needs and this machine lacks. A developer's
// machine skips the package with a loud line; CI (the CI variable is set) fails,
// because a missing pty must never turn the whole package green.
func unavailable(reason string) int {
	if os.Getenv("CI") != "" {
		fmt.Fprintf(os.Stderr, "e2e: FAIL: %s, and CI is set: the end-to-end tests must run here\n", reason)
		return 1
	}
	fmt.Fprintf(os.Stderr, "e2e: SKIPPED ALL TESTS: %s (this fails when CI is set)\n", reason)
	return 0
}

// needs lists what the tests read from the system, with a reason when missing.
func needs() string {
	if err := havePty(); err != nil {
		return "no pseudo terminal (/dev/ptmx): " + err.Error()
	}
	// A child inherits an ignored SIGINT or SIGHUP, and ctrl+c or a hangup then end
	// nothing: a job started with "&" from a non-interactive shell does that.
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGHUP} {
		if signal.Ignored(sig) {
			return sig.String() + " is ignored in this process (started with nohup or as a background job?), so the app would ignore it too"
		}
	}
	for _, p := range []string{"/proc/self/status", "/proc/self/net/tcp", "/usr/bin/git"} {
		if _, err := os.Stat(p); err != nil {
			return "no " + p
		}
	}
	return ""
}

// minParallel is how many tests may run at once unless -parallel says
// otherwise. A test here is an app and a server that mostly wait for each
// other, so the default of one per core leaves a small machine idle half the time.
const minParallel = 4

func raiseParallel() {
	set := false
	flag.Visit(func(f *flag.Flag) { set = set || f.Name == "test.parallel" })
	if f := flag.Lookup("test.parallel"); f != nil && !set && runtime.GOMAXPROCS(0) < minParallel {
		_ = f.Value.Set(strconv.Itoa(minParallel))
	}
}

func run(m *testing.M) int {
	if why := needs(); why != "" {
		return unavailable(why)
	}
	raiseParallel()
	dir, err := os.MkdirTemp("", "glabby-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if theCA, err = newTestCA(); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: ca:", err)
		return 1
	}
	caFile = filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, theCA.pem, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		return 1
	}
	binPath = filepath.Join(dir, "glabby")
	sink, err := startSink()
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: sink:", err)
		return 1
	}
	defer sink.close()
	telemetrySink = sink
	// The release build has an endpoint; so has this one, and it is the sink.
	ldflags := "-X gitlab.com/yagizkambak/glabby/internal/telemetry.Endpoint=" + sink.url
	goTool, err := exec.LookPath("go")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: FAIL: no go tool to build the binary under test:", err)
		return 1
	}
	build := &exec.Cmd{Path: goTool, Args: []string{"go", "build", "-buildvcs=false", "-ldflags", ldflags, "-o", binPath, "../../cmd/glabby"}}
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: build:", err)
		return 1
	}
	code := m.Run()
	if n := len(sink.requests()) - int(sinkExpected.Load()); n != 0 && code == 0 {
		fmt.Fprintf(os.Stderr, "e2e: the telemetry endpoint received %d unexpected requests: %v\n", n, sink.requests())
		return 1
	}
	return code
}
