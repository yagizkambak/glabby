package gitlab

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

func serverInfo(t *testing.T, body string) (model.ServerInfo, error) {
	t.Helper()
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(body))
	info, err := c.ServerInfo(context.Background())
	return info, err
}

func TestServerInfo(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, fixtureBody(t, "server_info.json"))
	info, err := c.ServerInfo(context.Background())
	want := model.ServerInfo{Version: "19.7.0-pre", Enterprise: true, Username: "someone"}
	if err != nil || info != want {
		t.Fatalf("%+v, %v", info, err)
	}
	if len(reqs) != 1 || !strings.Contains(reqs[0].Query, "metadata") || !strings.Contains(reqs[0].Query, "currentUser") {
		t.Fatalf("requests %+v", reqs)
	}
}

func TestServerInfoNullsAndHostileText(t *testing.T) {
	huge := strings.Repeat("a", 10<<10)
	tests := []struct {
		name, body string
		want       model.ServerInfo
	}{
		{"null metadata", `{"data":{"metadata":null,"currentUser":{"username":"u"}}}`, model.ServerInfo{Username: "u"}},
		{"null user", `{"data":{"metadata":{"version":"17.3.1","enterprise":false},"currentUser":null}}`, model.ServerInfo{Version: "17.3.1"}},
		{"both null", `{"data":{"metadata":null,"currentUser":null}}`, model.ServerInfo{}},
		{"escape in version", `{"data":{"metadata":{"version":"1.2\u001b]52;c;QQ==\u0007","enterprise":true},"currentUser":null}}`, model.ServerInfo{}},
		{"newline in version", `{"data":{"metadata":{"version":"1.2\n3","enterprise":true},"currentUser":null}}`, model.ServerInfo{}},
		{"long version", `{"data":{"metadata":{"version":"1` + strings.Repeat("0", 40) + `","enterprise":true},"currentUser":null}}`, model.ServerInfo{}},
		{"empty version", `{"data":{"metadata":{"version":"","enterprise":true},"currentUser":null}}`, model.ServerInfo{}},
		{"bidi in user", `{"data":{"metadata":null,"currentUser":{"username":"a\u202eb"}}}`, model.ServerInfo{Username: "a\ufffdb"}},
	}
	for _, tc := range tests {
		info, err := serverInfo(t, tc.body)
		if err != nil || info != tc.want {
			t.Errorf("%s: %+v, %v; want %+v", tc.name, info, err, tc.want)
		}
	}
	info, err := serverInfo(t, `{"data":{"metadata":{"version":"`+huge+`","enterprise":true},"currentUser":{"username":"`+huge+`"}}}`)
	if err != nil || info.Version != "" || utf8.RuneCountInString(info.Username) != maxUsernameRunes {
		t.Errorf("10 kB: version %d bytes, user %d runes, %v", len(info.Version), utf8.RuneCountInString(info.Username), err)
	}
}

func TestServerInfoErrors(t *testing.T) {
	for _, body := range []string{`{"errors":[{"message":"nope"}]}`, `not json`} {
		if _, err := serverInfo(t, body); err == nil {
			t.Errorf("%s: no error", body)
		}
	}
}
