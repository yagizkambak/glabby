package gitlab

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

func gzipChunk(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// newGzipBombServer serves 1 GiB of inflated JSON (~1 MiB on the wire) using
// concatenated RFC 1952 gzip members so Go's gzip.Reader streams them without
// paying compression cost during each test request.
func newGzipBombServer(t *testing.T) *httptest.Server {
	t.Helper()
	prefix := gzipChunk(t, []byte(`{"username":"`))
	block := gzipChunk(t, bytes.Repeat([]byte{'a'}, 1<<20))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write(prefix); err != nil {
			return
		}
		for range 1024 { // 1 GiB inflated, far past the default cap
			if r.Context().Err() != nil {
				return
			}
			if _, err := w.Write(block); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func measureAlloc(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func assertDefaultGzipCap(t *testing.T, srv *httptest.Server) {
	t.Helper()
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	var n int64
	var copyErr error
	alloc := measureAlloc(func() {
		resp, doErr := raw(c).http.Do(req)
		if doErr != nil {
			copyErr = doErr
			return
		}
		defer func() { _ = resp.Body.Close() }()
		n, copyErr = io.Copy(io.Discard, resp.Body)
	})
	if !errors.Is(copyErr, ratelimit.ErrBodyTooLarge) || n != ratelimit.MaxBodyBytes {
		t.Fatalf("read %d bytes, err = %v; want %d bytes and ErrBodyTooLarge", n, copyErr, ratelimit.MaxBodyBytes)
	}
	t.Logf("capped at %d bytes, allocated %d MiB", n, alloc>>20)
	if alloc > 64<<20 {
		t.Fatalf("allocated %d MiB", alloc>>20)
	}
}

func assertRESTGzipCap(t *testing.T, srv *httptest.Server) {
	t.Helper()
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	// At 64 MiB, Go 1.27's jsontext decoder self-copies its growing buffer on every
	// 32 KiB gzip read (~50s under -race) and doubles to 128 MiB at 48 MiB (~256.1 MiB).
	raw(c).transport.MaxBody = 4 << 20
	var callErr error
	alloc := measureAlloc(func() {
		_, callErr = c.CurrentUser(context.Background())
	})
	if !errors.Is(callErr, ratelimit.ErrBodyTooLarge) {
		t.Fatalf("err = %v, want the body cap error", callErr)
	}
	if len(callErr.Error()) > 300 {
		t.Fatalf("error too long: %d bytes", len(callErr.Error()))
	}
	if alloc > 256<<20 {
		t.Fatalf("allocated %d MiB", alloc>>20)
	}
}

func TestGzipBombIsCapped(t *testing.T) {
	srv := newGzipBombServer(t)
	t.Run("default_16MiB_cap", func(t *testing.T) { assertDefaultGzipCap(t, srv) })
	t.Run("rest_decode", func(t *testing.T) { assertRESTGzipCap(t, srv) })
}

func TestHugeErrorBodyIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		chunk := []byte(strings.Repeat("SECRETBODY", 1<<17))
		for range 100 { // ~130 MB
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CurrentUser(context.Background())
	if err == nil {
		t.Fatal("want error")
	}
	if len(err.Error()) > 500 || strings.Contains(err.Error(), "SECRETBODY") {
		t.Fatalf("error not bounded (%d bytes): %.200s", len(err.Error()), err)
	}
}

// serveHostileStatus answers every request with a raw status line that carries
// terminal escapes; httptest would normalise it.
func serveHostileStatus(t *testing.T) string {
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
			go hostileConn(conn)
		}
	}()
	return "http://" + ln.Addr().String()
}

func hostileConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(conn)
	for {
		l, err := br.ReadString('\n')
		if err != nil || l == "\r\n" {
			break
		}
	}
	_, _ = conn.Write([]byte("HTTP/1.1 503 x\x1b]52;c;cHduZWQ=\x07\x1b[2J\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"))
}

func TestHostileStatusLineNotStored(t *testing.T) {
	h := &ratelimit.History{}
	c, err := New(serveHostileStatus(t), "tok", WithHistory(h))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CurrentUser(context.Background()); err == nil {
		t.Fatal("want error")
	}
	var found bool
	for _, e := range h.Events() {
		if strings.ContainsRune(e.Detail, 0x1b) {
			t.Fatalf("escape stored in event %+v", e)
		}
		found = found || (e.Kind == "5xx" && e.Detail == "503 Service Unavailable")
	}
	if !found {
		t.Fatalf("events %+v", h.Events())
	}
}

// graphqlOfSize answers a query with a valid document of exactly size bytes,
// gzip-encoded on the wire when gz.
func graphqlOfSize(t *testing.T, size int, gz bool) Client {
	t.Helper()
	doc := []byte(`{"data":{}}`)
	body := append(append([]byte{}, doc...), bytes.Repeat([]byte(" "), size-len(doc))...)
	wire := body
	if gz {
		wire = gzipChunk(t, body)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if gz {
			w.Header().Set("Content-Encoding", "gzip")
		}
		_, _ = w.Write(wire)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A GraphQL answer of exactly 16 MiB is read; one byte more is an error, not a
// silently cut document. The cap counts decoded bytes, so gzip does not change it.
func TestGraphQLBodyCapIsExact(t *testing.T) {
	const limit = 16 << 20
	for _, gz := range []bool{false, true} {
		for size, tooLarge := range map[int]bool{limit: false, limit + 1: true} {
			c := graphqlOfSize(t, size, gz)
			err := raw(c).graphql(context.Background(), "query{x}", nil, &struct{}{})
			if errors.Is(err, ratelimit.ErrBodyTooLarge) != tooLarge || (!tooLarge && err != nil) {
				t.Errorf("gzip=%v size=%d: err = %v", gz, size, err)
			}
		}
	}
}
