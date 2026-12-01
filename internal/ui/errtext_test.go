package ui

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
)

func TestErrTextApprovalErrorsEndToEnd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.URL.Path) >= 8 && r.URL.Path[len(r.URL.Path)-8:] == "/approve" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	c, err := gitlab.New(srv.URL, "glpat-secret", gitlab.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	err = c.ApproveMergeRequest(context.Background(), "g/p", 1)
	if got := ErrText(err); got != "already approved or not eligible" {
		t.Fatalf("approve 401 text = %q", got)
	}
	err = c.UnapproveMergeRequest(context.Background(), "g/p", 1)
	if got := ErrText(err); got != "not approved" {
		t.Fatalf("unapprove 404 text = %q", got)
	}
}

func TestErrTextStripsTerminalEscapes(t *testing.T) {
	for _, in := range []string{"bad \x1b]52;c;ZXZpbA==\x07news", "bad \x1b[2Jnews\x07", "\x1b[31mbad\x1b[0m news"} {
		got := ErrText(errors.New(in))
		if strings.ContainsAny(got, "\x1b\x07") || !strings.HasSuffix(got, "news") || strings.Contains(got, "52;") || strings.Contains(got, "2J") {
			t.Errorf("ErrText(%q) = %q", in, got)
		}
	}
}

func TestErrTextTLSHandshakeTimeout(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	tr := &http.Transport{TLSHandshakeTimeout: 50 * time.Millisecond}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://"+ln.Addr().String(), nil)
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	want := "TLS handshake timed out — see README.md#network-trouble"
	if got := ErrText(err); got != want {
		t.Fatalf("ErrText = %q (err %v), want %q", got, err, want)
	}
}

func TestErrTextHostileServerIsBoundedAndFast(t *testing.T) {
	const size = 10 << 20 // under the body cap: client-go copies it whole
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/graphql") {
			_, _ = w.Write([]byte(`{"errors":[`))
			chunk := `{"message":"` + strings.Repeat("x \x1b[31m", 1<<10) + `"},`
			for n := 0; n < 15<<20; n += len(chunk) {
				_, _ = w.Write([]byte(chunk))
			}
			_, _ = w.Write([]byte(`{"message":"end"}]}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"`))
		_, _ = w.Write([]byte(strings.Repeat("y \x1b]52;c;AAAA\x07", size/12)))
		_, _ = w.Write([]byte(`"}`))
	}))
	t.Cleanup(srv.Close)
	c, err := gitlab.New(srv.URL, "tok", gitlab.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	_, restErr := c.CurrentUser(context.Background())
	_, gqlErr := c.ListPipelines(context.Background(), "g/p", gitlab.ListPipelinesOptions{})
	assertBoundedErrText(t, "rest", restErr)
	assertBoundedErrText(t, "graphql", gqlErr)
}

func assertBoundedErrText(t *testing.T, name string, e error) {
	t.Helper()
	if e == nil {
		t.Fatalf("%s: want error", name)
	}
	if len(e.Error()) > 4<<10 {
		t.Fatalf("%s: error is %d bytes", name, len(e.Error()))
	}
	got := ErrText(e)
	if len(got) > 400 || strings.ContainsRune(got, 0x1b) || strings.ContainsRune(got, 0x07) {
		t.Fatalf("%s: escape in %q", name, got)
	}
}

func TestCleanBoundsInputBeforeFlattening(t *testing.T) {
	s := strings.Repeat("é \x1b[31m", 4<<20) // ~32 MiB
	got := clean(s)
	if strings.ContainsRune(got, 0x1b) || len(got) > 400 {
		t.Fatalf("got %d bytes %q", len(got), got)
	}
}
