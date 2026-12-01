package gitlab

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/model"
)

var (
	dlPackage = model.Package{ID: pkgGID, ProjectID: 4100200}
	dlFile    = model.PackageFile{ID: 8000002, Name: "a.whl", Size: 5}
)

func TestDownloadPackageFile(t *testing.T) {
	var path, auth, enc string
	c := artifactClient(t, func(w http.ResponseWriter, r *http.Request) {
		path, auth, enc = r.URL.EscapedPath(), r.Header.Get("Authorization"), r.Header.Get("Accept-Encoding")
		_, _ = w.Write([]byte("12345"))
	})
	st, err := c.DownloadPackageFile(context.Background(), dlPackage, dlFile, 100)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(st.Body)
	_ = st.Body.Close()
	if string(b) != "12345" || st.Size != 5 || path != "/api/v4/projects/4100200/packages/7000003/package_files/8000002/download" ||
		auth == "" || enc != "identity" {
		t.Fatalf("body %q size %d path %q auth %q enc %q", b, st.Size, path, auth, enc)
	}
}

func TestDownloadPackageFileTokenOnlyToBaseHost(t *testing.T) {
	var mu sync.Mutex
	var otherAuth string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		otherAuth = r.Header.Get("Authorization") + r.Header.Get("Private-Token") + r.Header.Get("Referer")
		mu.Unlock()
		_, _ = w.Write([]byte("12345"))
	}))
	t.Cleanup(other.Close)
	c := artifactClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/blob?X-Amz-Signature=sekret", http.StatusFound)
	})
	st, err := c.DownloadPackageFile(context.Background(), dlPackage, dlFile, 100)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(st.Body)
	_ = st.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if string(b) != "12345" || otherAuth != "" {
		t.Fatalf("body %q, headers sent to the other host %q", b, otherAuth)
	}
}

func TestDownloadPackageFileRefusesDowngrade(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("12345")) }))
	t.Cleanup(plain.Close)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/blob?sig=sekret", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok", WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.DownloadPackageFile(context.Background(), dlPackage, dlFile, 100)
	if err == nil || err.Error() != "download package file: refusing redirect from https to http" {
		t.Fatalf("err %v", err)
	}
}

func TestDownloadPackageFileSizeRules(t *testing.T) {
	for _, tc := range []struct {
		name         string
		listed, sent int
		limit        int64
		wantErr      bool
	}{
		{"match", 5, 5, 100, false},
		{"server sent more", 5, 9, 100, true},
		{"server sent less", 5, 3, 100, true},
		{"over the limit", 50, 50, 10, true},
		{"listed 0, sent bytes", 0, 5, 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", strconv.Itoa(tc.sent))
				_, _ = w.Write(bytes.Repeat([]byte{'x'}, tc.sent))
			})
			f := model.PackageFile{ID: 1, Size: int64(tc.listed)}
			st, err := c.DownloadPackageFile(context.Background(), dlPackage, f, tc.limit)
			if err == nil {
				_ = st.Body.Close()
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("err %v, want error %v", err, tc.wantErr)
			}
		})
	}
}

func TestDownloadPackageFileKeepsGzipBytes(t *testing.T) {
	var zbuf bytes.Buffer
	zw := gzip.NewWriter(&zbuf)
	_, _ = zw.Write([]byte("package bytes"))
	_ = zw.Close()
	raw := zbuf.Bytes()
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		_, _ = w.Write(raw)
	})
	st, err := c.DownloadPackageFile(context.Background(), dlPackage, model.PackageFile{ID: 1, Size: int64(len(raw))}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(st.Body)
	_ = st.Body.Close()
	if err != nil || !bytes.Equal(b, raw) {
		t.Fatalf("%d bytes (want %d) err %v", len(b), len(raw), err)
	}
}

func TestDownloadPackageFileHidesStorageURL(t *testing.T) {
	c := refusedStorageClient(t)
	_, err := c.DownloadPackageFile(context.Background(), dlPackage, dlFile, 100)
	if err == nil || err.Error() != "download package file: request failed: connection refused" {
		t.Fatalf("err %v", err)
	}
	assertNoURL(t, err)
}

func TestDownloadPackageFileRejectsBadIDs(t *testing.T) {
	called := false
	c := artifactClient(t, func(http.ResponseWriter, *http.Request) { called = true })
	for _, tc := range []struct {
		p model.Package
		f model.PackageFile
		l int64
	}{
		{model.Package{ID: "gid://gitlab/Packages::Generic::Package/7/../8", ProjectID: 1}, dlFile, 10},
		{model.Package{ID: "7000003", ProjectID: 1}, dlFile, 10},
		{model.Package{ID: "gid://gitlab/Packages::Generic::Package/7x", ProjectID: 1}, dlFile, 10},
		{model.Package{ID: pkgGID}, dlFile, 10},
		{dlPackage, model.PackageFile{ID: 0}, 10},
		{dlPackage, dlFile, 0},
	} {
		if _, err := c.DownloadPackageFile(context.Background(), tc.p, tc.f, tc.l); err == nil {
			t.Errorf("accepted %+v %+v limit %d", tc.p, tc.f, tc.l)
		}
	}
	if called {
		t.Fatal("a request was sent")
	}
}

// unknownLengthClient serves body with no Content-Length.
func unknownLengthClient(t *testing.T, body string) Client {
	t.Helper()
	hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	c, err := New("https://gitlab.example.com", "tok", WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDownloadPackageFileUnknownLengthIsUnknown(t *testing.T) {
	c := unknownLengthClient(t, "")
	st, err := c.DownloadPackageFile(context.Background(), dlPackage, model.PackageFile{ID: 1}, 100)
	if err != nil || st.Size != -1 {
		t.Fatalf("size %d err %v, want -1 (unknown)", st.Size, err)
	}
	_ = st.Body.Close()
	// A listed size is still reported, so the receiver can enforce it.
	st, err = c.DownloadPackageFile(context.Background(), dlPackage, model.PackageFile{ID: 1, Size: 7}, 100)
	if err != nil || st.Size != 7 {
		t.Fatalf("size %d err %v, want 7", st.Size, err)
	}
	_ = st.Body.Close()
}

func TestDownloadPackageFileChunkedThroughManager(t *testing.T) {
	const data = "some bytes of a wheel"
	c := artifactClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Transfer-Encoding", "chunked")
		_, _ = w.Write([]byte(data))
		w.(http.Flusher).Flush()
	})
	f := model.PackageFile{ID: 8000002, Name: "a-1.0-py3-none-any.whl"}
	m := download.New(t.TempDir(), true, 1000)
	path, err := m.Run(download.Request{
		File: download.PackageFile("gitlab.example.com", dlPackage, f),
		Open: func(ctx context.Context, limit int64) (io.ReadCloser, int64, error) {
			st, err := c.DownloadPackageFile(ctx, dlPackage, f, limit)
			return st.Body, st.Size, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != data {
		t.Fatalf("saved %q", b)
	}
}
