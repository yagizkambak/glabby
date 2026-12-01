package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/app"
)

// Endpoint is the insights base URL. It is empty until one is chosen, which
// makes sending a no-op; a release build may set it with
// -ldflags "-X .../internal/telemetry.Endpoint=https://…".
var Endpoint = ""

// sendTimeout bounds one POST; there is no retry within the day.
const sendTimeout = 5 * time.Second

// Sender delivers one day's payload.
type Sender interface {
	Send(ctx context.Context, p Payload) error
}

type httpSender struct {
	endpoint string
	client   *http.Client
	timeout  time.Duration
}

// HTTPSender posts payloads to {endpoint}/v1/counts. An empty endpoint sends
// nothing and reports success. A nil client gets a plain one: it never goes
// through the GitLab rate-limit transport and follows no redirects.
func HTTPSender(endpoint string, client *http.Client) Sender {
	return newHTTPSender(endpoint, client, sendTimeout)
}

func newHTTPSender(endpoint string, client *http.Client, timeout time.Duration) Sender {
	if client == nil {
		client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &httpSender{endpoint: strings.TrimRight(endpoint, "/"), client: client, timeout: timeout}
}

// idle reports a sender with no endpoint, which sends nothing.
func (h *httpSender) idle() bool { return h.endpoint == "" }

// Send posts p. Failures carry no body and no URL; the debug log records the
// status code only.
func (h *httpSender) Send(ctx context.Context, p Payload) error {
	if h.endpoint == "" {
		return nil
	}
	if !safeEndpoint(h.endpoint) {
		return errors.New("telemetry: endpoint must be https")
	}
	body, err := p.Encode()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.endpoint+"/v1/counts", bytes.NewReader(body))
	if err != nil {
		return errors.New("telemetry: bad endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", app.Name+"/"+app.Version)
	resp, err := h.client.Do(req)
	if err != nil {
		return errors.New("telemetry: send failed")
	}
	defer func() { _ = resp.Body.Close() }()
	slog.Debug("telemetry send", "status", resp.StatusCode)
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("telemetry: server answered %d", resp.StatusCode)
	}
	return nil
}

// safeEndpoint accepts https, and http only for a loopback host (tests).
func safeEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return u.Scheme == "http" && (host == "localhost" || (ip != nil && ip.IsLoopback()))
}

// Encode renders the body and enforces the 8 KiB limit.
func (p Payload) Encode() ([]byte, error) {
	body, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("telemetry: encode: %w", err)
	}
	if len(body) > maxBodySize {
		return nil, errors.New("telemetry: payload too large")
	}
	return body, nil
}
