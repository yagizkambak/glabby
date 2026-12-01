//go:build linux

package e2e

import (
	"compress/gzip"
	"net/http"
	"strings"
	"time"
)

// alive says the client is still connected.
func alive(r *http.Request) bool { return r.Context().Err() == nil }

// pump writes chunk until the client goes away or total bytes were written.
func pump(w http.ResponseWriter, r *http.Request, chunk []byte, total int64) {
	fl, _ := w.(http.Flusher)
	for written := int64(0); written < total && alive(r); written += int64(len(chunk)) {
		if _, err := w.Write(chunk); err != nil {
			return
		}
		if fl != nil {
			fl.Flush()
		}
	}
}

const gib = 1 << 30

// streamHuge is a 500 whose body is one gibibyte of text.
func streamHuge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write([]byte(`{"message":"`))
	pump(w, r, []byte(strings.Repeat("A", 64<<10)), gib)
}

// streamEndless is a 200 JSON document that never closes.
func streamEndless(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"data":{"project":{"pipelines":{"nodes":[`))
	pump(w, r, []byte(strings.Repeat(`{"id":"gid://gitlab/Ci::Pipeline/1","iid":"1"},`, 1000)), gib)
}

// streamGzipBomb is a gzip answer that inflates to one gibibyte of zeros.
func streamGzipBomb(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Encoding", "gzip")
	zw, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	zeros := make([]byte, 1<<20)
	for n := 0; n < 1024 && alive(r); n++ {
		if _, err := zw.Write(zeros); err != nil {
			return
		}
	}
	_ = zw.Close()
}

// streamSlow announces a long body and sends one byte per second.
func streamSlow(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", "100000")
	fl, _ := w.(http.Flusher)
	for alive(r) {
		if _, err := w.Write([]byte(" ")); err != nil {
			return
		}
		fl.Flush()
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
		}
	}
}

// streamHeaderForever sends a status line and a header that never ends.
func streamHeaderForever(w http.ResponseWriter, r *http.Request) {
	conn, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nX-Endless: ")
	chunk := strings.Repeat("a", 8<<10)
	for n := 0; n < 1<<20 && alive(r); n++ {
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := buf.WriteString(chunk); err != nil || buf.Flush() != nil {
			return
		}
	}
}

// streamTruncated announces more than it sends and hangs up.
func streamTruncated(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", "5000")
	_, _ = w.Write([]byte(`{"data":{"project":{"pipelines":{"nodes":[{"id":"gid://gitlab/Ci::Pipeline/1","iid":"1","sta`))
}

// body answers with a fixed status, content type and text.
func body(status int, ctype, text string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		if ctype != "" {
			w.Header().Set("Content-Type", ctype)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(text))
	}
}

// retryAfter is a 429 with the given Retry-After value.
func retryAfter(v string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", v)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"slow down"}`))
	}
}
