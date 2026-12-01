//go:build linux

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// jsonString is s as a JSON string literal.
func jsonString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return string(bytes.TrimSpace(b.Bytes()))
}

// failWith answers one route with a status and a body, the rest friendly.
func failWith(only string, status int, body string) responder {
	return func(route string, w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		if route != only {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
		return true
	}
}

// rawStatus answers one route with a hand-written status line and header, so
// that the reason phrase and header values can carry anything.
func rawStatus(only, tag string) responder {
	return func(route string, w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		if route != only {
			return false
		}
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return false
		}
		defer func() { _ = conn.Close() }()
		_, _ = buf.WriteString("HTTP/1.1 502 " + hostileString(tag) + "\r\nX-Gitlab-Meta: " + hostileString(tag) + "\r\n" +
			"Content-Type: text/plain\r\nContent-Length: 4\r\nConnection: close\r\n\r\nnope")
		_ = buf.Flush()
		return true
	}
}

// failureLink is the graph fixture with a hostile failure message.
func failureLink(tag string) responder {
	return func(route string, w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		if route != "gql:graph" {
			return false
		}
		b := bytes.ReplaceAll(fixture("graph_failure_link.json"), []byte("There has been a runner system failure"), []byte(jsonString(hostileString(tag))[1:len(jsonString(hostileString(tag)))-1]))
		jsonOK(w, b)
		return true
	}
}

func TestHostileErrorsAndToasts(t *testing.T) {
	t.Parallel()
	h := func(tag string) string { return jsonString(hostileString(tag)) }
	cases := []struct {
		name   string
		script func(tag string) responder
		keys   []string
		want   string // the fixed text the app shows instead, when it never shows the server's
	}{
		{"graphql errors on 200", func(tag string) responder {
			return failWith("gql:pipelines", 200, `{"errors":[{"message":`+h(tag)+`},{"message":`+h(tag)+`}]}`)
		}, nil, ""},
		{"graphql errors on 500", func(tag string) responder {
			return failWith("gql:pipelines", 500, `{"errors":[{"message":`+h(tag)+`}]}`)
		}, nil, ""},
		{"rest message on 403", func(tag string) responder {
			return failWith("gql:pipelines", 403, `{"message":`+h(tag)+`}`)
		}, nil, "unexpected HTTP status 403"},
		{"rest error on 400", func(tag string) responder {
			return failWith("gql:pipelines", 400, `{"error":`+h(tag)+`}`)
		}, nil, "unexpected HTTP status 400"},
		{"status line and header", func(tag string) responder { return rawStatus("gql:pipelines", tag) }, nil, "invalid response"},
		{"write failure message", func(tag string) responder {
			return failWith("job-retry", 400, `{"message":`+h(tag)+`}`)
		}, []string{"?#1428", "\r", "?compile", "r", "y"}, ""},
		{"write failure message map", func(tag string) responder {
			return failWith("job-retry", 422, `{"message":{"base":[`+h(tag)+`]}}`)
		}, []string{"?#1428", "\r", "?compile", "r", "y"}, ""},
		{"write failure error field", func(tag string) responder {
			return failWith("pipe-retry", 400, `{"error":`+h(tag)+`}`)
		}, []string{"?#1428", "r", "y"}, ""},
		{"job failure message", failureLink, []string{"\r", "l"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tag := tagOf(c.name)
			w := newWorld(t, newFake(t, true, c.script(tag)))
			s := w.start()
			s.mustSee("glabby", 8*time.Second)
			s.drive(c.keys)
			want := canary(tag)
			if c.want != "" {
				want = c.want
			}
			s.mustSee(want, 8*time.Second)
			cleanScreen(t, s, false)
			s.quit()
			w.mustNotLeak()
		})
	}
}
