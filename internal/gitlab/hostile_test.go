package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHugeRESTErrorMessageIsBounded(t *testing.T) {
	// 10 MiB fits under the body cap (client-go would copy it whole); 32 MiB
	// does not.
	for _, size := range []int{10 << 20, 32 << 20} {
		t.Run(fmt.Sprintf("%dMiB", size>>20), func(t *testing.T) { assertRESTErrorBounded(t, size) })
	}
}

func assertRESTErrorBounded(t *testing.T, size int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"` + strings.Repeat("m", size) + `"}`))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"read":  func() error { _, e := c.CurrentUser(context.Background()); return e },
		"write": func() error { return c.ApproveMergeRequest(context.Background(), "g/p", 1) },
	} {
		if e := call(); e == nil || len(e.Error()) > 2<<10 {
			t.Fatalf("%s: err = %v (%d bytes)", name, e, len(fmt.Sprint(e)))
		}
	}
}

func TestHugeGraphQLErrorsAreBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errors":[`))
		chunk := `{"message":"` + strings.Repeat("g", 4<<10) + `"},`
		for n := 0; n < 15<<20; n += len(chunk) {
			_, _ = w.Write([]byte(chunk))
		}
		_, _ = w.Write([]byte(`{"message":"end"}]}`))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	err = gql(c)
	var ge *GraphQLError
	if !errors.As(err, &ge) {
		t.Fatalf("err = %v", err)
	}
	if len(err.Error()) > 4<<10 || len(ge.Messages) > maxErrMessages+1 {
		t.Fatalf("error is %d bytes, %d messages", len(err.Error()), len(ge.Messages))
	}
}

func TestHugeGraphQLErrorWithNon200IsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"errors":[{"message":"` + strings.Repeat("g", 8<<20) + `"}]}`))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	err = gql(c)
	if err == nil || StatusCode(err) != http.StatusBadGateway || len(err.Error()) > 2<<10 {
		t.Fatalf("err = %v", err)
	}
}

func TestBoundTextKeepsRunesWhole(t *testing.T) {
	got := boundText(strings.Repeat("é", 600), 513)
	if !strings.HasSuffix(got, "…") || strings.ContainsRune(got, '�') || len(got) > 513+len("…") {
		t.Fatalf("got %d bytes", len(got))
	}
}

func TestPresignedDownloadRedirectStillWorks(t *testing.T) {
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "token leaked", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte("0123456789"))
	}))
	t.Cleanup(storage.Close)
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, storage.URL+"/obj?sig=abc", http.StatusFound)
	}))
	t.Cleanup(home.Close)
	c, err := New(home.URL, "tok", WithHTTPClient(home.Client()))
	if err != nil {
		t.Fatal(err)
	}
	s, err := raw(c).streamFile(context.Background(), "download", home.URL+"/dl", 10, 10, 1<<20)
	if err != nil {
		t.Fatalf("presigned redirect refused: %v", err)
	}
	_ = s.Body.Close()
}

func TestJobTraceKeepsItsLargerCap(t *testing.T) {
	const size = 20 << 20 // above the 16 MiB default, below the trace cap
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("t", size)))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	data, _, err := c.JobTrace(context.Background(), "g/p", 1, 0)
	if err != nil || len(data) != size {
		t.Fatalf("read %d bytes, err = %v", len(data), err)
	}
}
