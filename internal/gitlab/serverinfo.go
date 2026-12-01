package gitlab

import (
	"context"
	"fmt"
	"unicode/utf8"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

const serverInfoQuery = `query { metadata { version enterprise } currentUser { username } }`

// maxUsernameRunes bounds the user name; GitLab itself allows 255.
const maxUsernameRunes = 255

type gqlServerInfo struct {
	Metadata *struct {
		Version    string `json:"version"`
		Enterprise bool   `json:"enterprise"`
	} `json:"metadata"`
	CurrentUser *struct {
		Username string `json:"username"`
	} `json:"currentUser"`
}

// ServerInfo asks for the server's version and edition and the user name of
// the token in one request. A null metadata or user is not an error: the
// field stays empty.
func (c *client) ServerInfo(ctx context.Context) (model.ServerInfo, error) {
	var data gqlServerInfo
	if err := c.graphql(ctx, serverInfoQuery, nil, &data); err != nil {
		return model.ServerInfo{}, fmt.Errorf("server info: %w", err)
	}
	var info model.ServerInfo
	if m := data.Metadata; m != nil && model.SafeVersion(m.Version) != "" {
		info.Version, info.Enterprise = m.Version, m.Enterprise
	}
	if u := data.CurrentUser; u != nil {
		name := textsafe.Ident(u.Username)
		if utf8.RuneCountInString(name) > maxUsernameRunes {
			name = string([]rune(name)[:maxUsernameRunes])
		}
		info.Username = name
	}
	return info, nil
}
