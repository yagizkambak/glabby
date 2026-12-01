package gitlab

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
)

// The reason never names a host or address: a redirect target is untrusted and
// may be presigned. net wraps a DNS failure in an OpError.
func TestNetworkReasonNeverNamesAHost(t *testing.T) {
	const host = "secret-bucket.internal"
	dns := &net.DNSError{Err: "no such host", Name: host, Server: "10.9.8.7:53", IsNotFound: true}
	addr := &net.TCPAddr{IP: net.IPv4(10, 9, 8, 7), Port: 443}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"dns in dial":  {&net.OpError{Op: "dial", Net: "tcp", Err: dns}, "no such host"},
		"dns alone":    {dns, "no such host"},
		"refused":      {&net.OpError{Op: "dial", Net: "tcp", Addr: addr, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, "connection refused"},
		"nested dial":  {&net.OpError{Op: "proxyconnect", Err: &net.OpError{Op: "dial", Addr: addr, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}}, "connection refused"},
		"dns timeout":  {&net.OpError{Op: "dial", Err: &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}}, "timeout"},
		"dns server":   {&net.DNSError{Err: "server misbehaving", Name: host, Server: "10.9.8.7:53"}, "DNS lookup failed"},
		"addr error":   {&net.OpError{Op: "dial", Err: &net.AddrError{Err: "missing port in address", Addr: host}}, ""},
		"parse error":  {&net.OpError{Op: "dial", Err: &net.ParseError{Type: "IP address", Text: host}}, ""},
		"plain error":  {errors.New("boom " + host), ""},
		"timeout wrap": {&net.OpError{Op: "read", Addr: addr, Err: os.ErrDeadlineExceeded}, "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			got := networkReason(&url.Error{Op: "Get", URL: "https://" + host + "/x?sig=SECRET", Err: tc.err})
			if strings.Contains(got, host) || strings.Contains(got, "10.9.8.7") || strings.Contains(got, "SECRET") {
				t.Fatalf("reason %q names the target", got)
			}
			if tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("reason %q, want %q", got, tc.want)
			}
		})
	}
}
