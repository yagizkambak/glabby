package telemetry

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func samplePayload(t *testing.T) Payload {
	t.Helper()
	c := counter(&memStore{}, "2026-11-28")
	for _, s := range []string{"pipelines", "pipeline", "joblog"} {
		c.Screen(s)
	}
	c.Action(ActionRetryJob)
	c.Action(ActionPromptCopy)
	return c.Pending()[0]
}

func TestPayloadMatchesContract(t *testing.T) {
	p := samplePayload(t)
	p.Screens = map[string]int{"pipelines": 14, "pipeline": 9, "joblog": 6}
	p.Actions = map[string]int{"retry_job": 2, "prompt_copy": 1}
	got, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/payload.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != strings.TrimSpace(string(want)) {
		t.Fatalf("payload drifted from the contract:\n got  %s\n want %s", got, want)
	}
}

func TestPayloadTooLargeRefused(t *testing.T) {
	p := samplePayload(t)
	p.Version = strings.Repeat("v", maxBodySize)
	if _, err := p.Encode(); err == nil {
		t.Fatal("a body over 8 KiB must be refused")
	}
}

func TestHTTPSenderEmptyEndpointNoRequest(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		hits.Add(1)
		return nil, io.EOF
	})}
	if err := HTTPSender("", client).Send(t.Context(), samplePayload(t)); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatal("an empty endpoint made a request")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPSenderRefusesPlainHTTPOffLoopback(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("a request went out")
		return nil, io.EOF
	})}
	for _, ep := range []string{"http://insights.example.com", "ftp://x", "https://user:pw@x.example", "//nohost"} {
		if err := HTTPSender(ep, client).Send(t.Context(), samplePayload(t)); err == nil {
			t.Errorf("endpoint %q accepted", ep)
		}
	}
}

func TestHTTPSenderPostsContract(t *testing.T) {
	var gotPath, gotType, gotMethod string
	var body Payload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotType, gotMethod = r.URL.Path, r.Header.Get("Content-Type"), r.Method
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := HTTPSender(srv.URL+"/", nil).Send(t.Context(), samplePayload(t)); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/v1/counts" || gotType != "application/json" || body.InstallID != testID {
		t.Fatalf("%s %s %s %+v", gotMethod, gotPath, gotType, body)
	}
}

func TestHTTPSenderErrorsCarryNoBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "secret-body-text", http.StatusTeapot)
	}))
	defer srv.Close()
	err := HTTPSender(srv.URL, nil).Send(t.Context(), samplePayload(t))
	if err == nil || strings.Contains(err.Error(), "secret-body-text") || !strings.Contains(err.Error(), "418") {
		t.Fatalf("err = %v", err)
	}
}

func TestHTTPSenderTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	start := time.Now()
	err := newHTTPSender(srv.URL, nil, 50*time.Millisecond).Send(t.Context(), samplePayload(t))
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("err=%v after %v, want a quick timeout", err, time.Since(start))
	}
	if sendTimeout != 5*time.Second {
		t.Fatalf("sendTimeout = %v, want 5s", sendTimeout)
	}
}
