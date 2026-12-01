package gitlab

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

const mib = 1 << 20

// serveRaw answers every request with the status, headers and body given.
func serveRaw(t *testing.T, status int, hdr map[string]string, body func(w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range hdr {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		body(w)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOddStatusesWithHugeMessagesAreBounded(t *testing.T) {
	msg := func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"message":"` + strings.Repeat("m", 12*mib) + `"}`))
	}
	for _, status := range []int{203, 206, 300, 305, 400, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c := newTestClient(t, serveRaw(t, status, nil, msg))
			_, err := c.CurrentUser(context.Background())
			if err == nil || len(err.Error()) > maxErrText+8 {
				t.Fatalf("err = %v", len(fmt.Sprint(err)))
			}
		})
	}
}

func TestRedirectStatusWithoutLocationAndHugeBodyIsBounded(t *testing.T) {
	c := newTestClient(t, serveRaw(t, 302, nil, func(w http.ResponseWriter) {
		_, _ = w.Write(bytes.Repeat([]byte("b"), 12*mib))
	}))
	if _, err := c.CurrentUser(context.Background()); err == nil || len(err.Error()) > maxErrText+8 {
		t.Fatalf("err = %v", len(fmt.Sprint(err)))
	}
}

func TestHugeUnparsableLocationIsBounded(t *testing.T) {
	c := newTestClient(t, serveRaw(t, 302, map[string]string{"Location": "http://%zz" + strings.Repeat("L", 512<<10)}, func(http.ResponseWriter) {}))
	_, err := c.CurrentUser(context.Background())
	if err == nil || len(err.Error()) > maxErrText+8 {
		t.Fatalf("err = %v", len(fmt.Sprint(err)))
	}
}

func TestDecodeErrorsOnOKAreBoundedAndKeepTheirCause(t *testing.T) {
	cases := map[string]string{
		"time":   `{"created_at":"` + strings.Repeat("9", 12*mib) + `"}`,
		"number": `{"id":` + strings.Repeat("9", 12*mib) + `}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, serveRaw(t, 200, nil, func(w http.ResponseWriter) { _, _ = w.Write([]byte(body)) }))
			_, err := c.CurrentUser(context.Background())
			if err == nil {
				t.Fatal("want a decode error")
			}
			var be *boundedError
			// The text is stored, not rebuilt: every call returns the same string.
			if !errors.As(err, &be) || err.Error() != be.text || len(err.Error()) > maxErrText+8 {
				t.Fatalf("text not stored: %d bytes", len(err.Error()))
			}
			if be.Unwrap() == nil {
				t.Fatalf("cause lost: %T", err)
			}
		})
	}
}

func TestBoundKeepsErrorsIsAndAs(t *testing.T) {
	var je *json.SyntaxError
	var be *boundedError
	cause := fmt.Errorf("%w: %s", &json.SyntaxError{Offset: 7}, strings.Repeat("x", 10*mib))
	err := bound(cause)
	if !errors.As(err, &be) || len(err.Error()) > maxErrText+8 || !errors.As(err, &je) || je.Offset != 7 || !errors.Is(err, errors.Unwrap(cause)) {
		t.Fatalf("bound lost the cause or the cap: %d bytes", len(err.Error()))
	}
	if bound(nil) != nil || !errors.Is(bound(ErrNotFound), ErrNotFound) {
		t.Fatal("nil and small errors must pass")
	}
	var again *boundedError
	if !errors.As(bound(err), &again) || again != be {
		t.Fatal("bound is not idempotent")
	}
}

func TestStatusCodeSurvivesBounding(t *testing.T) {
	c := newTestClient(t, serveRaw(t, 500, nil, func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"message":"` + strings.Repeat("m", 3*mib) + `"}`))
	}))
	_, err := c.CurrentUser(context.Background())
	if StatusCode(err) != 500 {
		t.Fatalf("StatusCode = %d", StatusCode(err))
	}
}

func TestSuccessfulPartialContentKeepsItsBody(t *testing.T) {
	srv := serveRaw(t, 206, map[string]string{"Content-Range": "bytes 0-0/1"}, func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(strings.Repeat("t", 200<<10)))
	})
	c := newTestClient(t, srv)
	data, _, err := c.JobTrace(context.Background(), "g/p", 1, 0)
	if err != nil || len(data) != 200<<10 {
		t.Fatalf("trace read %d bytes, err = %v", len(data), err)
	}
}

func TestLongCreatePipelineErrorKeepsItsReason(t *testing.T) {
	reason := "jobs:build config contains unknown keys: nope"
	filler := strings.Repeat("variable FOO is not allowed here; ", 140) // ~4.7 KiB
	c := newTestClient(t, serveRaw(t, 400, nil, func(w http.ResponseWriter) {
		_, _ = fmt.Fprintf(w, `{"message":{"base":[%q,%q]}}`, reason, filler)
	}))
	_, err := c.CreatePipeline(context.Background(), "g/p", model.CreatePipelineRequest{Ref: "main"})
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("reason lost: %v", err)
	}
}

func TestUnreadableErrorBodyHasItsOwnText(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(bytes.Repeat([]byte("z"), 4096))
	_ = zw.Close()
	cut := buf.Bytes()[:buf.Len()/2]
	c := newTestClient(t, serveRaw(t, 500, map[string]string{"Content-Encoding": "gzip"}, func(w http.ResponseWriter) { _, _ = w.Write(cut) }))
	_, err := c.CurrentUser(context.Background())
	if err == nil || !strings.Contains(err.Error(), "unreadable") || strings.Contains(err.Error(), "too large") {
		t.Fatalf("err = %v", err)
	}
}
