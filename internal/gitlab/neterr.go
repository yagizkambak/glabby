package gitlab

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
	"strconv"
	"syscall"

	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

// requestError is a failed request or a failed body read, shown with a fixed
// text: the texts of the transport's errors name the redirect target (which may
// be presigned), the proxy, an address, a certificate or quote the server's
// bytes. The cause stays reachable through Unwrap for errors.Is/As and the TLS
// timeout check. op is an operation or the configured host; it may be empty.
type requestError struct {
	op   string
	err  error
	read bool // the failure came while reading a body
}

func (e requestError) Error() string {
	what := "request failed: "
	if e.read {
		what = "read failed: "
	}
	if e.op != "" {
		what = e.op + ": " + what
	}
	return what + failureReason(e.err, e.read)
}

func (e requestError) Unwrap() error { return e.err }

// hopError tags a transport error with the configured host when the hop that
// failed was on the configured origin. The host comes from our configuration,
// never from the request URL, which may be a redirect target.
type hopError struct {
	host string
	err  error
}

func (e *hopError) Error() string { return e.err.Error() }
func (e *hopError) Unwrap() error { return e.err }

// anyInChain reports whether match holds for an error in err's chain.
func anyInChain(err error, match func(error) bool) bool {
	if err == nil {
		return false
	}
	if match(err) {
		return true
	}
	switch u := err.(type) { //nolint:errorlint // walking the chain by hand on purpose
	case interface{ Unwrap() error }:
		return anyInChain(u.Unwrap(), match)
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if anyInChain(e, match) {
				return true
			}
		}
	}
	return false
}

// proxyConnectText is what net/http returns when a proxy refuses CONNECT: a
// plain error made of the reason phrase of the proxy's status line. Only the
// standard phrase of 407 is recognised; anything else is not trusted as text.
var proxyConnectText = http.StatusText(http.StatusProxyAuthRequired)

// failureReason is a fixed text for a failure. Every text is chosen by the
// type (or exact value) of an error in the chain; nothing of an error's own
// text is shown. read tells a failed body read from a failed request.
func failureReason(err error, read bool) string {
	if r := contextReason(err); r != "" {
		return r
	}
	if r := certReason(err); r != "" {
		return r
	}
	if r := tlsReason(err); r != "" {
		return r
	}
	if anyInChain(err, func(e error) bool { oe, ok := e.(*net.OpError); return ok && oe.Op == "proxyconnect" }) { //nolint:errorlint // chain walk
		if r := networkReason(err); r != "" {
			return "proxy connection failed: " + r
		}
		return "proxy connection failed"
	}
	if anyInChain(err, func(e error) bool { return isPlain(e) && e.Error() == proxyConnectText }) {
		return "proxy login required"
	}
	if r := networkReason(err); r != "" {
		return r
	}
	var he *HTTPError
	var le *jsonLimitError
	switch {
	case errors.As(err, &le):
		return le.text
	case errors.As(err, &he):
		return "unexpected HTTP status " + strconv.Itoa(he.StatusCode)
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed"
	case errors.Is(err, ratelimit.ErrBodyTooLarge):
		return "response too large"
	}
	var pe textproto.ProtocolError
	if read || errors.As(err, &pe) {
		return "invalid response"
	}
	return "connection failed"
}

// isPlain reports whether e is a bare errors.New value, which is what net/http
// makes of a refused CONNECT; a typed error (a net.OpError, say) is not one.
func isPlain(e error) bool { return fmt.Sprintf("%T", e) == "*errors.errorString" }

func contextReason(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return ""
}

// certReason names a certificate failure by its type.
func certReason(err error) string {
	var inv x509.CertificateInvalidError
	var sys x509.SystemRootsError
	var cv *tls.CertificateVerificationError
	var unk x509.UnknownAuthorityError
	var hn x509.HostnameError
	switch {
	case errors.As(err, &unk):
		return "certificate signed by an unknown authority"
	case errors.As(err, &hn):
		return "certificate is not valid for this host"
	case errors.As(err, &inv):
		if inv.Reason == x509.Expired {
			return "certificate has expired or is not yet valid"
		}
		return "certificate is not valid"
	case errors.As(err, &sys):
		return "no system certificates"
	case errors.As(err, &cv):
		return "certificate is not trusted"
	}
	return ""
}

func tlsReason(err error) string {
	var alert tls.AlertError
	var rh tls.RecordHeaderError
	switch {
	case errors.As(err, &alert):
		return "TLS handshake failed"
	case errors.As(err, &rh), errors.Is(err, http.ErrSchemeMismatch):
		return "the server does not speak TLS"
	}
	return ""
}

// timesOut reports whether e itself says it is a timeout. errors.As(&net.Error)
// would stop at the first wrapper (a url.Error whose cause does not say so).
func timesOut(e error) bool {
	t, ok := e.(interface{ Timeout() bool })
	return ok && t.Timeout()
}

// networkReason is the reason of a network failure (DNS, refused, timeout). It
// is built from an allow-list: the texts of net errors name the host or the
// address, which may be presigned or untrusted.
func networkReason(err error) string {
	var de *net.DNSError
	var errno syscall.Errno
	switch {
	case errors.As(err, &de) && de.IsNotFound:
		return "no such host"
	case anyInChain(err, timesOut):
		return "timeout"
	case errors.As(err, &de):
		return "DNS lookup failed"
	case errors.As(err, &errno):
		return errno.Error()
	}
	return ""
}

// guardedBody turns the failure of reading a body into a requestError, so a
// malformed chunk or trailer (which quote the server's bytes) never reaches an
// error text. op names the caller's operation and wins over an earlier one.
type guardedBody struct {
	io.ReadCloser
	op     string
	ctxErr func() error
}

func (b *guardedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF { //nolint:errorlint // only the io.EOF value ends a body; a wrapped one is a failure
		err = readFailure(b.ctxErr, b.op, err)
	}
	return n, err
}

// cutError is a body that ended too early or ran past the size cap. Its text
// is fixed and names the operation; the cause is the sentinel itself, so
// errors.Is(err, io.ErrUnexpectedEOF) and errors.Is(err, ratelimit.ErrBodyTooLarge)
// hold and no foreign text rides along.
type cutError struct {
	op       string
	sentinel error // io.ErrUnexpectedEOF or ratelimit.ErrBodyTooLarge
}

func (e cutError) Error() string {
	what := "read failed: connection closed"
	if errors.Is(e.sentinel, ratelimit.ErrBodyTooLarge) {
		what = "read failed: response too large"
	}
	if e.op != "" {
		what = e.op + ": " + what
	}
	return what
}

func (e cutError) Unwrap() error { return e.sentinel }

// cut is the error of a cut body: the bare sentinel when no operation is
// known, else a cutError.
func cut(op string, sentinel error) error {
	if op == "" {
		return sentinel
	}
	return cutError{op: op, sentinel: sentinel}
}

// readFailure maps the error of reading a response body. The context's error
// is returned as it is. A body that ended too early (an error that only wraps
// io.EOF is that too: the real io.EOF ends a body and is never passed here) or
// ran past the cap is a cutError for op, or the bare sentinel when op is empty;
// either way no foreign text is kept. Anything else is a requestError with a
// fixed text; on an existing one the caller's op wins.
func readFailure(ctxErr func() error, op string, err error) error {
	var rq requestError
	switch {
	case ctxErr() != nil:
		return ctxErr()
	case err == io.EOF: //nolint:errorlint // the end marker itself
		return io.EOF
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return cut(op, io.ErrUnexpectedEOF)
	case errors.Is(err, ratelimit.ErrBodyTooLarge):
		return cut(op, ratelimit.ErrBodyTooLarge)
	case errors.As(err, &rq):
		if op == "" {
			op = rq.op
		}
		return requestError{op: op, err: rq.err, read: true}
	}
	return requestError{op: op, err: err, read: true}
}
