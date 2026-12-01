//go:build linux

package e2e

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// sink is the telemetry endpoint the binary under test is built with. Only
// a finished day is ever sent, and only with telemetry on.
type sink struct {
	srv  *httptest.Server
	url  string
	mu   sync.Mutex
	reqs []string
}

func startSink() (*sink, error) {
	cert, err := theCA.leaf()
	if err != nil {
		return nil, err
	}
	k := &sink{}
	k.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		k.mu.Lock()
		k.reqs = append(k.reqs, r.Method+" "+r.URL.Path+" "+string(body))
		k.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	k.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	k.srv.StartTLS()
	k.url = k.srv.URL
	return k, nil
}

func (k *sink) requests() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.reqs...)
}

func (k *sink) close() { k.srv.Close() }

// holding lists the requests whose text holds want.
func (k *sink) holding(want string) []string {
	var out []string
	for _, q := range k.requests() {
		if strings.Contains(q, want) {
			out = append(out, q)
		}
	}
	return out
}
