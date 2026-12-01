package cli

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Start failures name the validated host, never the raw config value.
func TestConnectFailuresNameTheValidatedHost(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusFound} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://s3.example/x")
			w.WriteHeader(code)
		}))
		t.Cleanup(srv.Close)
		err := connectTo(t, srv, "GitLab.COM", slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err == nil || !strings.Contains(err.Error(), "gitlab.com") || strings.Contains(err.Error(), "GitLab.COM") {
			t.Errorf("%d: err = %v", code, err)
		}
	}
}
