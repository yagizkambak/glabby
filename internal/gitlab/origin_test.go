package gitlab

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// homeHost holds a k and an s on purpose: U+212A (Kelvin sign) folds to k and
// U+017F (long s) to s under strings.EqualFold, so a lookalike of it exists.
const homeHost = "gitlab.kiosk.test"

// hostileOrigin is a TLS server that answers as GitLab for homeHost (a
// redirect to Location) and records what any other Host receives.
type hostileOrigin struct {
	srv        *httptest.Server
	mu         sync.Mutex
	foreign    int
	foreignTok []string
}

func newHostileOrigin(t *testing.T, location string) *hostileOrigin {
	t.Helper()
	h := &hostileOrigin{}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == homeHost {
			http.Redirect(w, r, location, http.StatusFound)
			return
		}
		h.mu.Lock()
		h.foreign++
		h.foreignTok = append(h.foreignTok, r.Header.Get("Authorization"))
		h.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

// client dials every host to the test server, whatever the name.
func (h *hostileOrigin) client(t *testing.T, refreshes *atomic.Int32) Client {
	t.Helper()
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test server with a self-signed certificate
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, h.srv.Listener.Addr().String())
		},
	}
	t.Cleanup(tr.CloseIdleConnections)
	c, err := New("https://"+homeHost, "tokA", WithHTTPClient(&http.Client{Transport: tr}),
		WithTokenRefresher(func() (string, error) { refreshes.Add(1); return "tokB", nil }))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// assertNoToken checks that the lookalike host was reached and got no token.
func (h *hostileOrigin) assertNoToken(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.foreign == 0 {
		t.Fatal("the downloads never reached the lookalike host: the test proves nothing")
	}
	for _, tok := range h.foreignTok {
		if tok != "" {
			t.Fatalf("lookalike host received Authorization %q", tok)
		}
	}
}

func TestLookalikeHostNeverGetsTheToken(t *testing.T) {
	for name, loc := range map[string]string{
		"raw U+0130":     "https://gİtlab.example.com/x",
		"encoded U+0130": "https://g%C4%B0tlab.example.com/x",
		"raw U+212A":     "https://Kitlab.example.com/x",
	} {
		t.Run(name, func(t *testing.T) {
			h := newHostileOrigin(t, loc)
			var refreshes atomic.Int32
			c := h.client(t, &refreshes)
			job := model.Artifact{Type: "archive", Size: 100}
			_, gqlErr := c.ListPipelines(context.Background(), "g/p", ListPipelinesOptions{})
			_, pkgErr := c.DownloadPackageFile(context.Background(), model.Package{ID: "gid://gitlab/Packages::Package/7", ProjectID: 3}, model.PackageFile{ID: 9, Size: 100}, 100)
			_, getErr := c.CurrentUser(context.Background())
			_, _, traceErr := c.JobTrace(context.Background(), "g/p", 1, 0)
			_, artErr := c.DownloadArtifact(context.Background(), "g/p", 1, job, 100)
			if getErr == nil || traceErr == nil || artErr == nil || gqlErr == nil || pkgErr == nil {
				t.Fatalf("errors: %v / %v / %v / %v / %v", getErr, traceErr, artErr, gqlErr, pkgErr)
			}
			if StatusCode(getErr) == http.StatusUnauthorized || StatusCode(traceErr) == http.StatusUnauthorized || StatusCode(gqlErr) == http.StatusUnauthorized {
				t.Fatalf("a lookalike host's 401 looks like GitLab's: %v / %v", getErr, traceErr)
			}
			h.assertNoToken(t)
			if refreshes.Load() != 0 {
				t.Fatalf("refreshed %d times after a foreign 401", refreshes.Load())
			}
		})
	}
}

func TestNonASCIIBaseURLIsRejected(t *testing.T) {
	for _, u := range []string{"https://gİtlab.example.com", "https://gitlab.example.comK"} {
		if _, err := New(u, "tok"); err == nil || !strings.Contains(err.Error(), "ASCII") {
			t.Errorf("New(%q) err = %v", u, err)
		}
	}
}

func TestHostKeyUsesASCIIFolding(t *testing.T) {
	u1, _ := url.Parse("https://gİtlab.example.com/")
	u2, _ := url.Parse("https://gitlab.example.com/")
	if hostKey(u1) == hostKey(u2) {
		t.Fatal("hostKey folds U+0130 to i")
	}
}

// kioskLookalikes are URLs whose host folds to homeHost under
// strings.EqualFold (U+212A is k, U+017F is s) but is another host.
var kioskLookalikes = []string{
	"https://gitlab.Kiosk.test/x", "https://gitlab.kioſk.test/x",
	"https://gitlab.%E2%84%AAiosk.test/x", "https://gitlab.kio%C5%BFk.test/x",
	"https://GITLAB.Kiosk.TEST:443/x", "https://gitlab.kiosk.teſt/x",
}

func mustParse(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

type recordTransport struct{ auth []string }

func (r *recordTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.auth = append(r.auth, req.Header.Get("Authorization"))
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
}

// authTransport alone (no redirect rule in front of it) sends no token to a
// host that only folds to the GitLab host.
func TestAuthTransportSendsNoTokenToLookalikes(t *testing.T) {
	home := mustParse(t, "https://"+homeHost)
	for _, loc := range append(kioskLookalikes, "https://sub."+homeHost+"/x", "https://"+homeHost+":8443/x", "http://"+homeHost+"/x") {
		rec := &recordTransport{}
		at := &authTransport{base: rec, origin: originKey(home), token: "SECRETTOK"}
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, loc, http.NoBody)
		req.Header.Set("Authorization", "Bearer SECRETTOK")
		req.Header.Set("PRIVATE-TOKEN", "SECRETTOK")
		req.Header.Set("JOB-TOKEN", "SECRETTOK")
		req.Header.Set("Cookie", "s=SECRETTOK")
		resp, err := at.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if len(rec.auth) != 1 || rec.auth[0] != "" {
			t.Errorf("%s: authorization %q", loc, rec.auth)
		}
	}
	rec := &recordTransport{}
	at := &authTransport{base: rec, origin: originKey(home), token: "T"}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://GitLab.KIOSK.test:443/x", http.NoBody)
	resp, err := at.RoundTrip(req)
	if err != nil || rec.auth[0] != "Bearer T" {
		t.Fatalf("the home host must get the token: %v %q", err, rec.auth)
	}
	_ = resp.Body.Close()
}

func TestRoundTripForeignDropsEveryCredential(t *testing.T) {
	var seen http.Header
	at := &authTransport{base: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		seen = r.Header.Clone()
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
	}), origin: "https://" + homeHost}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://other.test/x", http.NoBody)
	for _, h := range []string{"Authorization", "Private-Token", "Job-Token", "Deploy-Token", "Cookie", "Proxy-Authorization"} {
		req.Header.Set(h, "SECRETTOK")
	}
	req.Header["private-token"] = []string{"SECRETTOK"} // not canonical, set through the map
	req.Header["COOKIE"] = []string{""}                 // present with no value
	req.Header.Set("X-Keep", "yes")
	before := req.Header.Clone()
	resp, err := at.roundTripForeign(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	for k := range seen {
		switch strings.ToLower(k) {
		case "authorization", "private-token", "job-token", "deploy-token", "cookie", "proxy-authorization":
			t.Errorf("%s survived", k)
		}
	}
	if seen.Get("X-Keep") != "yes" || len(seen) != 1 {
		t.Errorf("other headers must stay: %v", seen)
	}
	if len(req.Header) != len(before) || req.Header.Get("Authorization") == "" || req.Header.Get("Proxy-Authorization") == "" {
		t.Errorf("the caller's request was changed: %v", req.Header)
	}
	// without a credential the request is passed on as it is
	plain, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://other.test/x", http.NoBody)
	var got *http.Request
	at.base = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		got = r
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
	})
	resp, _ = at.roundTripForeign(plain)
	_ = resp.Body.Close()
	if got != plain {
		t.Error("a request with no credential is cloned for nothing")
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSameOriginRedirectRefusesLookalikes(t *testing.T) {
	home, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://"+homeHost+"/a", http.NoBody)
	for _, loc := range kioskLookalikes {
		next, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, loc, http.NoBody)
		if err := sameOriginRedirect(next, []*http.Request{home}); err != errCrossOrigin { //nolint:errorlint // sentinel
			t.Errorf("%s: err = %v", loc, err)
		}
	}
	ok, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://GitLab.Kiosk.test:443/b", http.NoBody)
	if err := sameOriginRedirect(ok, []*http.Request{home}); err != nil {
		t.Errorf("same origin refused: %v", err)
	}
}

func TestClientSameOriginRefusesLookalikes(t *testing.T) {
	c := &client{auth: &authTransport{origin: originKey(mustParse(t, "https://"+homeHost))}}
	for _, loc := range kioskLookalikes {
		if c.sameOrigin(mustParse(t, loc)) {
			t.Errorf("%s counts as the GitLab origin", loc)
		}
	}
	if !c.sameOrigin(mustParse(t, "https://GITLAB.kiosk.test:443/x")) {
		t.Error("the home origin is refused")
	}
}
