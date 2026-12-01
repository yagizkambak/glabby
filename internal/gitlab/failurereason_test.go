package gitlab_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

type stubRT func(*http.Request) (*http.Response, error)

func (f stubRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// timeoutErr is a net.Error that says what net/http's TLS handshake timeout says.
type timeoutErr struct{ text string }

func (e timeoutErr) Error() string { return e.text }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return false }

const hostileHost = "EVILHOST.internal:4443"

func addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(10, 9, 8, 7), Port: 4443} }

// reasonRows is every fixed text of failureReason, by the error that earns it.
// Each error also carries text that must never show.
func reasonRows() map[string]struct {
	err  error
	want string
} {
	bad := errors.New("EVILTEXT " + hostileHost + "\x1b]52;c;QQ\a")
	type row = struct {
		err  error
		want string
	}
	return map[string]row{
		"dns not found":   {&net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: hostileHost, Server: "10.9.8.7:53", IsNotFound: true}}, "no such host"},
		"dns failed":      {&net.DNSError{Err: "EVILTEXT", Name: hostileHost, Server: "10.9.8.7:53"}, "DNS lookup failed"},
		"refused":         {&net.OpError{Op: "dial", Net: "tcp", Addr: addr(), Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, "connection refused"},
		"reset":           {&net.OpError{Op: "read", Addr: addr(), Err: os.NewSyscallError("read", syscall.ECONNRESET)}, "connection reset by peer"},
		"timeout":         {&net.OpError{Op: "read", Addr: addr(), Err: os.ErrDeadlineExceeded}, "timeout"},
		"deadline":        {context.DeadlineExceeded, "timeout"},
		"canceled":        {context.Canceled, "canceled"},
		"unknown ca":      {&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}, "certificate signed by an unknown authority"},
		"bare unknown ca": {x509.UnknownAuthorityError{}, "certificate signed by an unknown authority"},
		"wrong host":      {&tls.CertificateVerificationError{Err: x509.HostnameError{Host: hostileHost, Certificate: &x509.Certificate{DNSNames: []string{"EVILCERT"}}}}, "certificate is not valid for this host"},
		"expired":         {&tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.Expired, Detail: "EVILTEXT"}}, "certificate has expired or is not yet valid"},
		"invalid cert":    {x509.CertificateInvalidError{Reason: x509.NotAuthorizedToSign, Detail: "EVILTEXT"}, "certificate is not valid"},
		"no roots":        {x509.SystemRootsError{Err: bad}, "no system certificates"},
		"untrusted":       {&tls.CertificateVerificationError{Err: bad}, "certificate is not trusted"},
		"alert":           {&net.OpError{Op: "remote error", Err: tls.AlertError(40)}, "TLS handshake failed"},
		"record header":   {tls.RecordHeaderError{Msg: "EVILTEXT", RecordHeader: [5]byte{'H', 'T', 'T', 'P', '/'}}, "the server does not speak TLS"},
		"scheme mismatch": {http.ErrSchemeMismatch, "the server does not speak TLS"},
		"proxy refused": {&net.OpError{
			Op: "proxyconnect", Net: "tcp", Addr: addr(),
			Err: &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
		}, "proxy connection failed: connection refused"},
		"proxy other": {&net.OpError{Op: "proxyconnect", Net: "tcp", Err: bad}, "proxy connection failed"},
		"proxy 407":   {errors.New("Proxy Authentication Required"), "proxy login required"},
		"proxy 502":   {errors.New("EVILTEXT Bad Gateway"), "connection failed"},
		"typed 407":   {&net.OpError{Op: "dial", Err: &net.AddrError{Err: "Proxy Authentication Required"}}, "connection failed"},
		"eof":         {io.EOF, "connection closed"},
		"too large":   {ratelimit.ErrBodyTooLarge, "response too large"},
		"status 304":  {&gitlab.HTTPError{StatusCode: 304, Op: "request", Message: "EVILTEXT"}, "unexpected HTTP status 304"},
		"join proxy": {errors.Join(errors.New("EVILTEXT"), &net.OpError{
			Op: "proxyconnect", Net: "tcp",
			Err: &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
		}), "proxy connection failed: connection refused"},
		"join timeout": {errors.Join(errors.New("EVILTEXT"), os.ErrDeadlineExceeded), "timeout"},
		"unexpected":   {io.ErrUnexpectedEOF, "connection closed"},
		"protocol":     {textproto.ProtocolError("malformed MIME header line: EVILTEXT\x1b"), "invalid response"},
		"plain":        {bad, "connection failed"},
		"addr":         {&net.OpError{Op: "dial", Err: &net.AddrError{Err: "missing port", Addr: hostileHost}}, "connection failed"},
	}
}

func stubFailing(t *testing.T, err error) gitlab.Client {
	t.Helper()
	rt := stubRT(func(*http.Request) (*http.Response, error) { return nil, err })
	c, e := gitlab.New("http://gitlab.example.test", "tok", gitlab.WithHTTPClient(&http.Client{Transport: rt}))
	if e != nil {
		t.Fatal(e)
	}
	return c
}

// Every reason, as a read, a write and a trace: Error and ErrText agree, name
// the operation, never carry the error's own text.
func TestEveryFailureReasonHasAFixedText(t *testing.T) {
	for name, row := range reasonRows() {
		t.Run(name, func(t *testing.T) {
			c := stubFailing(t, &url.Error{Op: "Get", URL: "https://" + hostileHost + "/s3?X-Amz-Signature=SIGSECRET", Err: row.err})
			ctx := context.Background()
			_, readErr := c.CurrentUser(ctx)
			_, writeErr := c.RetryJob(ctx, "g/p", 1)
			_, _, traceErr := c.JobTrace(ctx, "g/p", 1, 0)
			for label, tc := range map[string]struct {
				err  error
				want string
			}{
				"read":  {readErr, "gitlab.example.test: request failed: " + row.want},
				"write": {writeErr, "retry job: request failed: " + row.want},
				"trace": {traceErr, "job trace: request failed: " + row.want},
			} {
				if tc.err == nil || tc.err.Error() != tc.want || ui.ErrText(tc.err) != tc.want {
					t.Errorf("%s: Error %q, ErrText %q, want %q", label, fmt.Sprint(tc.err), ui.ErrText(tc.err), tc.want)
				}
				if errors.Is(row.err, context.Canceled) && !errors.Is(tc.err, context.Canceled) {
					t.Errorf("%s: cancellation lost", label)
				}
			}
		})
	}
}

// The handshake timeout keeps its hint on a read and a write, and the cause stays.
func TestHandshakeTimeoutKeepsItsHintForWrites(t *testing.T) {
	c := stubFailing(t, &url.Error{Op: "Post", URL: "https://x/y", Err: timeoutErr{"net/http: TLS handshake timeout"}})
	_, readErr := c.CurrentUser(context.Background())
	_, writeErr := c.RetryJob(context.Background(), "g/p", 1)
	for label, err := range map[string]error{"read": readErr, "write": writeErr} {
		if !gitlab.IsTLSHandshakeTimeout(err) || !strings.Contains(ui.ErrText(err), "TLS handshake timed out") {
			t.Errorf("%s: ErrText %q", label, ui.ErrText(err))
		}
	}
}

// answeringProxy is a proxy that answers every CONNECT with answer.
func answeringProxy(t *testing.T, answer string) *url.URL {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, _ = conn.Read(make([]byte, 4096))
				_, _ = conn.Write([]byte(answer))
				_ = conn.Close()
			}()
		}
	}()
	u, _ := url.Parse("http://" + ln.Addr().String())
	return u
}

// Via a real proxy: a refused CONNECT, whatever phrase it carries, shows a fixed text.
func TestProxyAnswersShowFixedTexts(t *testing.T) {
	for name, tc := range map[string]struct{ answer, want string }{
		"407 standard": {"HTTP/1.1 407 Proxy Authentication Required\r\n\r\n", "proxy login required"},
		"407 hostile":  {"HTTP/1.1 407 EVILREASON\x1b[2J\r\n\r\n", "connection failed"},
		"502 hostile":  {"HTTP/1.1 502 EVILREASON\r\n\r\n", "connection failed"},
		"malformed":    {"EVILPROTO\x1b[2J garbage\r\n\r\n", "connection failed"},
		"closed":       {"", "connection closed"},
	} {
		t.Run(name, func(t *testing.T) {
			tr := &http.Transport{Proxy: http.ProxyURL(answeringProxy(t, tc.answer))}
			t.Cleanup(tr.CloseIdleConnections)
			c, err := gitlab.New("https://gitlab.example.test", "tok", gitlab.WithHTTPClient(&http.Client{Transport: tr}))
			if err != nil {
				t.Fatal(err)
			}
			_, readErr := c.CurrentUser(context.Background())
			_, writeErr := c.RetryJob(context.Background(), "g/p", 1)
			for label, e := range map[string]error{"read": readErr, "write": writeErr} {
				assertProxyText(t, label, e, tc.want)
			}
		})
	}
}

func assertProxyText(t *testing.T, label string, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: no error", label)
	}
	text := ui.ErrText(err)
	if !strings.HasSuffix(text, ": request failed: "+want) || strings.Contains(text, "EVIL") || strings.Contains(text, "127.0.0.1") || err.Error() != text {
		t.Errorf("%s: Error %q, ErrText %q, want reason %q", label, err.Error(), text, want)
	}
}

// A refused proxy and an unknown host.
func TestProxyRefusedAndUnknownHost(t *testing.T) {
	ln, _ := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	closed := ln.Addr().String()
	_ = ln.Close()
	proxy, _ := url.Parse("http://" + closed)
	tr := &http.Transport{Proxy: http.ProxyURL(proxy)}
	t.Cleanup(tr.CloseIdleConnections)
	c, _ := gitlab.New("https://gitlab.example.test", "tok", gitlab.WithHTTPClient(&http.Client{Transport: tr}))
	_, err := c.CurrentUser(context.Background())
	if want := "gitlab.example.test: request failed: proxy connection failed: connection refused"; err == nil || err.Error() != want {
		t.Errorf("proxy refused: %v, want %q", err, want)
	}
	c2, _ := gitlab.New("http://nonexistent.invalid", "tok")
	_, err = c2.CurrentUser(context.Background())
	if err == nil || err.Error() != "nonexistent.invalid: request failed: no such host" {
		t.Errorf("unknown host: %v", err)
	}
}
