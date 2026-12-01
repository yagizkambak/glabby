package model

import "regexp"

// ServerInfo is what the server says about itself and the signed-in account.
// An empty field means the server did not say.
type ServerInfo struct {
	Version    string
	Enterprise bool
	Username   string
}

// versionPattern is what a GitLab version looks like ("19.7.0-pre",
// "17.3.1-ee"). It is digit-led and closed, so a hostile server cannot put a
// host, user or token shape into text that is copied.
var versionPattern = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}(\.[0-9]{1,3})?(-(pre|ee|ce|rc[0-9]{1,2}))?$`)

// SafeVersion returns v when it looks like a version, else "".
func SafeVersion(v string) string {
	if versionPattern.MatchString(v) {
		return v
	}
	return ""
}
