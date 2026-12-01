//go:build linux

package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// netEvery is how often the sockets of the process are looked at. Reading the
// connection tables of the whole machine is the costliest thing a session does.
const netEvery = 150 * time.Millisecond

// socketInodes are the inodes of the sockets a process holds.
func socketInodes(pid int) map[string]bool {
	out := map[string]bool{}
	dir := "/proc/" + strconv.Itoa(pid) + "/fd"
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		l, err := os.Readlink(filepath.Join(dir, e.Name()))
		if inode, ok := strings.CutPrefix(l, "socket:["); ok && err == nil {
			out[strings.TrimSuffix(inode, "]")] = true
		}
	}
	return out
}

// loopback reports whether a /proc/net/tcp remote address is on this machine.
// IPv4 addresses are little-endian hex words, IPv6 ones four of them.
func loopback(addr string) bool {
	host, _, _ := strings.Cut(addr, ":")
	switch len(host) {
	case 8:
		return strings.HasSuffix(host, "7F") || host == "00000000"
	case 32:
		return host == "00000000000000000000000001000000" || strings.HasSuffix(host, "0100007F") && strings.Contains(host, "FFFF") ||
			strings.Trim(host, "0") == ""
	}
	return false
}

// foreignPeers lists the remote addresses of the process's TCP sockets that
// are not on this machine.
func foreignPeers(pid int) []string {
	inodes := socketInodes(pid)
	var out []string
	for _, f := range []string{"tcp", "tcp6"} {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/net/" + f)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n")[1:] {
			c := strings.Fields(l)
			if len(c) > 9 && inodes[c[9]] && !loopback(c[2]) {
				out = append(out, f+" "+c[2])
			}
		}
	}
	return out
}

// watchNet records every non-local peer the process connects to, until it ends.
func (s *session) watchNet() {
	for {
		var peers []string
		if !s.isReaped() { // after that the pid may be another process's
			peers = foreignPeers(s.cmd.Process.Pid)
		}
		for _, p := range peers {
			s.mu.Lock()
			if !containsStr(s.foreign, p) {
				s.foreign = append(s.foreign, p)
			}
			s.mu.Unlock()
		}
		select {
		case <-s.done:
			return
		case <-time.After(netEvery):
		}
	}
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// foreignConns are the non-local peers seen so far.
func (s *session) foreignConns() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.foreign...)
}
