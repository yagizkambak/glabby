package gitlab

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	gl "gitlab.com/gitlab-org/api/client-go"
)

// A cut body names the configured host on the configured origin, and no host
// at all anywhere else (a redirect target).
func TestCutBodyNamesOnlyTheConfiguredOrigin(t *testing.T) {
	tr := errBodyTransport{
		base: roundTripperFunc(func(*http.Request) (*http.Response, error) {
			body := io.NopCloser(io.MultiReader(strings.NewReader("x"), errReader{io.ErrUnexpectedEOF}))
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body}, nil
		}),
		host: "gitlab.example.test", origin: "https://gitlab.example.test",
	}
	named := "gitlab.example.test: read failed: connection closed"
	for target, want := range map[string]string{
		"https://gitlab.example.test/x":      named,
		"https://GITLAB.example.test:443/x":  named,
		"https://gitlab.example.test:8443/x": io.ErrUnexpectedEOF.Error(),
		"http://gitlab.example.test/x":       io.ErrUnexpectedEOF.Error(),
		"https://evil.test/x":                io.ErrUnexpectedEOF.Error(),
		"https://u:p@evil.test/x":            io.ErrUnexpectedEOF.Error(),
	} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err == nil || err.Error() != want || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: %v, want %q", target, err, want)
		}
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// A status error of a request that was not redirected does not stop the walk:
// a url.Error joined after it must not show its URL.
func TestScrubLooksPastAPlainStatusError(t *testing.T) {
	ue := &url.Error{Op: "Get", URL: "https://host/SECRETPATH?X-Amz-Signature=SIGSECRET", Err: io.EOF}
	plain := &gl.ErrorResponse{Response: &http.Response{StatusCode: http.StatusNotFound, Request: &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/x"}}}, Message: "gone"}
	for name, err := range map[string]error{
		"status first": errors.Join(plain, ue),
		"url first":    errors.Join(ue, plain),
	} {
		if got := bound(err).Error(); strings.Contains(got, "SECRETPATH") || strings.Contains(got, "SIGSECRET") {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := bound(plain).Error(); got != plain.Error() {
		t.Errorf("a plain status error was replaced: %q", got)
	}
}
