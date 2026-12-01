package gitlab

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

func artifactClient(t *testing.T, h http.HandlerFunc) Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "glpat-secret", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func serveFile(t *testing.T, name string) http.HandlerFunc {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(b) }
}

func TestListJobArtifactsOrdersAndHides(t *testing.T) {
	var body string
	h := serveFile(t, "job_artifacts.json")
	c := artifactClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		h(w, r)
	})
	got, err := c.ListJobArtifacts(context.Background(), testProject, 10556143741)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "gid://gitlab/Ci::Build/10556143741") {
		t.Fatalf("request %s", body)
	}
	want := []model.Artifact{
		{Name: "artifacts.zip", Type: "archive", Size: 57549, ExpireAt: time.Date(2026, 12, 1, 20, 29, 25, 0, time.UTC)},
		{Name: "junit.xml.gz", Type: "junit", Size: 17304, ExpireAt: time.Date(2026, 12, 1, 20, 29, 26, 0, time.UTC)},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Type != want[i].Type || got[i].Size != want[i].Size || !got[i].ExpireAt.Equal(want[i].ExpireAt) {
			t.Fatalf("[%d] got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestListJobArtifactsArchiveFirst(t *testing.T) {
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"project":{"job":{"artifacts":{"nodes":[
			{"name":"j.xml","fileType":"JUNIT","size":"1","expireAt":null},
			{"name":"a.zip","fileType":"ARCHIVE","size":"2","expireAt":null}]}}}}}`))
	})
	got, err := c.ListJobArtifacts(context.Background(), testProject, 1)
	if err != nil || len(got) != 2 || got[0].Type != "archive" || !got[0].ExpireAt.IsZero() {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestListJobArtifactsMissing(t *testing.T) {
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"project":{"job":null}}}`))
	})
	if _, err := c.ListJobArtifacts(context.Background(), testProject, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err %v", err)
	}
}

func TestListJobArtifactsSanitises(t *testing.T) {
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"project":{"job":{"artifacts":{"nodes":[
			{"name":"a\u001b[2Jb.zip","fileType":"AR\u001b[31mCHIVE","size":"x","expireAt":"bad"}]}}}}}`))
	})
	got, err := c.ListJobArtifacts(context.Background(), testProject, 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if strings.ContainsRune(got[0].Name, 0x1b) || got[0].Type != "ar31mchive" || got[0].Size != 0 || !got[0].ExpireAt.IsZero() {
		t.Fatalf("got %+v", got[0])
	}
}

func TestDownloadArtifactArchiveAndReport(t *testing.T) {
	var mu sync.Mutex
	var paths, queries, auths, encs []string
	c := artifactClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.EscapedPath())
		queries = append(queries, r.URL.RawQuery)
		auths = append(auths, r.Header.Get("Authorization"))
		encs = append(encs, r.Header.Get("Accept-Encoding"))
		mu.Unlock()
		_, _ = w.Write([]byte("12345"))
	})
	for _, a := range []model.Artifact{
		{Name: "artifacts.zip", Type: "archive", Size: 5},
		{Name: "junit.xml.gz", Type: "junit", Size: 5},
	} {
		st, err := c.DownloadArtifact(context.Background(), testProject, 7, a, 100)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(st.Body)
		_ = st.Body.Close()
		if err != nil || string(b) != "12345" || st.Size != 5 {
			t.Fatalf("%q size %d err %v", b, st.Size, err)
		}
	}
	wantPath := "/api/v4/projects/acme%2Fshop%2Fshop-api/jobs/7/artifacts"
	if paths[0] != wantPath || paths[1] != wantPath || queries[0] != "" || queries[1] != "file_type=junit" {
		t.Fatalf("paths %v queries %v", paths, queries)
	}
	if auths[0] != "Bearer glpat-secret" || encs[0] != "identity" {
		t.Fatalf("auth %q enc %q", auths[0], encs[0])
	}
}

func TestDownloadArtifactHTTPError(t *testing.T) {
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	_, err := c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive", Size: 1}, 100)
	var he *HTTPError
	if !errors.As(err, &he) || he.Op != "download artifact" || he.StatusCode != http.StatusNotFound {
		t.Fatalf("err %v", err)
	}
}

// trackedBody records whether it was read or closed.
type trackedBody struct {
	read, closed bool
}

func (b *trackedBody) Read([]byte) (int, error) { b.read = true; return 0, io.EOF }
func (b *trackedBody) Close() error             { b.closed = true; return nil }

func TestDownloadArtifactRefusesSizeMismatch(t *testing.T) {
	body := &trackedBody{}
	hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, ContentLength: 99, Header: http.Header{}, Body: body}, nil
	})}
	c, err := New("https://gitlab.example.com", "tok", WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "junit", Size: 10}, 1000)
	if err == nil || !body.closed || body.read {
		t.Fatalf("err %v closed %v read %v", err, body.closed, body.read)
	}
}

func TestDownloadArtifactRefusesOverLimit(t *testing.T) {
	body := &trackedBody{}
	hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, ContentLength: 50, Header: http.Header{}, Body: body}, nil
	})}
	c, err := New("https://gitlab.example.com", "tok", WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive", Size: 50}, 10)
	if err == nil || !body.closed || body.read {
		t.Fatalf("err %v closed %v read %v", err, body.closed, body.read)
	}
}

func TestDownloadArtifactPastDefaultCap(t *testing.T) {
	// The default cap is 64 MiB; a smaller per-request cap proves the override
	// path both ways without moving that much data.
	n := 4096
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Transfer-Encoding", "chunked") // unknown length
		_, _ = w.Write(bytes.Repeat([]byte{'x'}, n))
	})
	a := model.Artifact{Type: "archive", Size: int64(n)}
	st, err := c.DownloadArtifact(context.Background(), testProject, 7, a, int64(n))
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(st.Body)
	_ = st.Body.Close()
	if err != nil || len(b) != n || st.Size != int64(n) {
		t.Fatalf("%d bytes size %d err %v", len(b), st.Size, err)
	}
	st, err = c.DownloadArtifact(context.Background(), testProject, 7, a, int64(n-1))
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(st.Body)
	_ = st.Body.Close()
	if !errors.Is(err, ratelimit.ErrBodyTooLarge) {
		t.Fatalf("err %v", err)
	}
}

func TestDownloadArtifactKeepsGzipBytes(t *testing.T) {
	var zbuf bytes.Buffer
	zw := gzip.NewWriter(&zbuf)
	_, _ = zw.Write([]byte("<testsuites/>"))
	_ = zw.Close()
	raw := zbuf.Bytes()
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		_, _ = w.Write(raw)
	})
	st, err := c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "junit", Size: int64(len(raw))}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(st.Body)
	_ = st.Body.Close()
	if err != nil || !bytes.Equal(b, raw) || st.Size != int64(len(raw)) {
		t.Fatalf("%d bytes (want %d) size %d err %v", len(b), len(raw), st.Size, err)
	}
}

func TestDownloadArtifactNoTokenOnRedirect(t *testing.T) {
	var mu sync.Mutex
	var otherAuth string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		otherAuth = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = w.Write([]byte("12345"))
	}))
	t.Cleanup(other.Close)
	c := artifactClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/blob", http.StatusFound)
	})
	st, err := c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive", Size: 5}, 100)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(st.Body)
	_ = st.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if string(b) != "12345" || otherAuth != "" {
		t.Fatalf("body %q, auth %q", b, otherAuth)
	}
}

func TestDownloadArtifactRefusesDowngrade(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("12345"))
	}))
	t.Cleanup(plain.Close)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/blob", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive", Size: 5}, 100)
	if err == nil || !strings.Contains(err.Error(), "https to http") {
		t.Fatalf("err %v", err)
	}
}

func TestDownloadArtifactStopsRedirectLoop(t *testing.T) {
	var hops int
	var mu sync.Mutex
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hops++
		mu.Unlock()
		w.Header().Set("Location", "/loop")
		w.WriteHeader(http.StatusFound)
	})
	_, err := c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive", Size: 5}, 100)
	if err == nil || hops > 11 {
		t.Fatalf("err %v hops %d", err, hops)
	}
}

func TestForeignHostDoesNotTouchStats(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("RateLimit-Limit", "100")
		w.Header().Set("RateLimit-Remaining", "0")
		w.Header().Set("RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(other.Close)
	var mu sync.Mutex
	var gitlabCalls int
	c := artifactClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gitlabCalls++
		mu.Unlock()
		http.Redirect(w, r, other.URL+"/blob", http.StatusFound)
	})
	_, err := c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive", Size: 5}, 100)
	if StatusCode(err) != 0 || !strings.Contains(err.Error(), "storage answered 429") {
		t.Fatalf("err %v", err)
	}
	s := c.RateLimit()
	if s.Observed || s.Throttled != 0 || s.LastStatus != http.StatusFound || ratelimit.Multiplier(s) != 1 {
		t.Fatalf("stats %+v", s)
	}
}

type tlsTimeoutErr struct{}

func (tlsTimeoutErr) Error() string   { return "net/http: TLS handshake timeout" }
func (tlsTimeoutErr) Timeout() bool   { return true }
func (tlsTimeoutErr) Temporary() bool { return false }

var _ net.Error = tlsTimeoutErr{}

func downloadErr(t *testing.T, c Client) error {
	t.Helper()
	_, err := c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive", Size: 5}, 100)
	if err == nil {
		t.Fatal("want an error")
	}
	return err
}

func assertNoURL(t *testing.T, err error) {
	t.Helper()
	for _, bad := range []string{"X-Amz", "127.0.0.1", "http://", "https://", "Location", "[::1"} {
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error text %q contains %q", err.Error(), bad)
		}
	}
}

// refusedStorageClient is a client whose server redirects to a storage host that
// refuses the connection (a stub transport: a freed port may be taken again).
func refusedStorageClient(t *testing.T) Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://storage.invalid:9/blob?X-Amz-Signature=sekret")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	base := srv.Client().Transport
	rt := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Host, "storage.invalid") {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
		}
		return base.RoundTrip(r)
	})
	c, err := New(srv.URL, "glpat-secret", WithHTTPClient(&http.Client{Transport: rt}))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDownloadArtifactFailedHopHidesURL(t *testing.T) {
	c := refusedStorageClient(t)
	err := downloadErr(t, c)
	assertNoURL(t, err)
	if err.Error() != "download artifact: request failed: connection refused" {
		t.Fatalf("text %q", err.Error())
	}
}

func TestDownloadArtifactBadLocationHidesURL(t *testing.T) {
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://[::1/x?sig=sekret")
		w.WriteHeader(http.StatusFound)
	})
	err := downloadErr(t, c)
	assertNoURL(t, err)
	if strings.Contains(err.Error(), "sekret") {
		t.Fatalf("text %q", err.Error())
	}
}

func TestDownloadArtifactTLSTimeoutStillDetected(t *testing.T) {
	hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, tlsTimeoutErr{} })}
	c, err := New("https://gitlab.example.com", "tok", WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	err = downloadErr(t, c)
	if !IsTLSHandshakeTimeout(err) {
		t.Fatalf("not detected: %v", err)
	}
	assertNoURL(t, err)
}

func TestDownloadArtifactRedirectRefusalTexts(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(plain.Close)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", plain.URL+"/blob")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	if got := downloadErr(t, c).Error(); got != "download artifact: refusing redirect from https to http" {
		t.Fatalf("text %q", got)
	}
	loop := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/loop")
		w.WriteHeader(http.StatusFound)
	})
	if got := downloadErr(t, loop).Error(); got != "download artifact: too many redirects" {
		t.Fatalf("text %q", got)
	}
}

func TestDownloadArtifactUnknownLengthReportsListedSize(t *testing.T) {
	hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("abc"))}, nil
	})}
	c, err := New("https://gitlab.example.com", "tok", WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive", Size: 5}, 100)
	if err != nil || st.Size != 5 {
		t.Fatalf("size %d err %v", st.Size, err)
	}
	_ = st.Body.Close()
}

func TestDownloadArtifactRejectsNonPositiveLimit(t *testing.T) {
	called := false
	c := artifactClient(t, func(http.ResponseWriter, *http.Request) { called = true })
	for _, l := range []int64{0, -1} {
		if _, err := c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive"}, l); err == nil {
			t.Fatalf("limit %d accepted", l)
		}
	}
	if called {
		t.Fatal("request sent")
	}
}

func TestListJobArtifactsOddSizesAndTypes(t *testing.T) {
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"project":{"job":{"artifacts":{"nodes":[
			{"name":"big","fileType":"ARCHIVE","size":"99999999999999999999","expireAt":null},
			{"name":"neg","fileType":"JUNIT","size":"-5","expireAt":null},
			{"name":"blank","fileType":"\u001b[]","size":"1","expireAt":null}]}}}}}`))
	})
	got, err := c.ListJobArtifacts(context.Background(), testProject, 1)
	if err != nil || len(got) != 2 || got[0].Size != 0 || got[1].Size != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDownloadArtifactForeignStatusIsNotAnHTTPError(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		t.Cleanup(other.Close)
		c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", other.URL+"/blob")
			w.WriteHeader(http.StatusFound)
		})
		err := downloadErr(t, c)
		if StatusCode(err) != 0 || err.Error() != "download artifact: storage answered "+strconv.Itoa(code) {
			t.Fatalf("code %d: %v (status %d)", code, err, StatusCode(err))
		}
	}
}

func TestDownloadArtifactDropsReferer(t *testing.T) {
	var mu sync.Mutex
	var ref string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ref = r.Header.Get("Referer")
		mu.Unlock()
		_, _ = w.Write([]byte("12345"))
	}))
	t.Cleanup(other.Close)
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", other.URL+"/blob")
		w.WriteHeader(http.StatusFound)
	})
	st, err := c.DownloadArtifact(context.Background(), testProject, 7, model.Artifact{Type: "archive", Size: 5}, 100)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if ref != "" {
		t.Fatalf("Referer %q", ref)
	}
}

func TestNewNormalisesEmptyPort(t *testing.T) {
	c, err := New("https://gitlab.example.com:", "tok")
	if err != nil {
		t.Fatal(err)
	}
	cl := raw(c)
	if cl.baseURL != "https://gitlab.example.com" || cl.transport.Host != "gitlab.example.com" || cl.auth.origin != "https://gitlab.example.com" {
		t.Fatalf("%q %q %q", cl.baseURL, cl.transport.Host, cl.auth.origin)
	}
}

func TestListJobArtifactsCapped(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"data":{"project":{"job":{"artifacts":{"nodes":[`)
	for i := range 299 {
		fmt.Fprintf(&sb, `{"name":"r%d.xml","fileType":"JUNIT","size":"1","expireAt":null},`, i)
	}
	sb.WriteString(`{"name":"a.zip","fileType":"ARCHIVE","size":"2","expireAt":null}]}}}}}`)
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(sb.String())) })
	got, err := c.ListJobArtifacts(context.Background(), testProject, 1)
	if err != nil || len(got) != 100 {
		t.Fatalf("len %d, %v", len(got), err)
	}
	if got[0].Type != "archive" {
		t.Fatalf("first %+v", got[0])
	}
}
