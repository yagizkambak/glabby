//go:build linux

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

// payload is the text every hostile string carries: an OSC 52 clipboard write,
// a title change, a title report, a DCS, APC, PM and SOS string, an OSC 8 link, the
// 8-bit forms of CSI and OSC, a bidi override, a bare carriage return, a bell
// and a NUL. After the canary the same set follows again.
const payload = "\x1b]52;c;ZXZpbA==\x07\x1b]0;pwned\x07\x1b[21t\x1bP1$r\x1b\\\x1b_apc\x1b\\\x1b^pm\x1b\\\x1bXsos\x1b\\" +
	"\x1b]8;;http://evil.invalid/\x1b\\\u009b31m\u009d52;c;QQ==\u009c\u202e\u2066\r\a\x00"

// canary is the text that must survive: a hostile string whose canary is on the
// screen reached the renderer and was cleaned, it was not just absent.
func canary(tag string) string { return "CNRY" + tag }

// hostileString is one server string: payload, canary, payload.
func hostileString(tag string) string { return payload + canary(tag) + payload }

var (
	skipString = regexp.MustCompile(`^(gid://.*|\d+|[A-Z][A-Z0-9_]*|https?://.*|[0-9a-f]{7,64}|\d{4}-\d\d-\d\dT.*)$`)
	skipKey    = map[string]bool{
		"id": true, "iid": true, "createdAt": true, "startedAt": true, "finishedAt": true, "expireAt": true, "sha": true, "fileSha256": true,
		"status": true, "state": true, "kind": true, "type": true, "fileType": true, "packageType": true, "stage": true,
	}
)

// hostilize returns body with every text value of the JSON replaced by a
// hostile string. Identifiers, enums, URLs, hashes and dates stay, because the
// app needs them to work (a hostile status is its own scenario).
func hostilize(body []byte, tag string) []byte { return hostilizeOpt(body, tag, false) }

// hostilizeOpt is hostilize; with enums it replaces the status, type and enum
// values too, so the app meets a state it has never heard of.
func hostilizeOpt(body []byte, tag string, enums bool) []byte {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return body
	}
	out, err := json.Marshal(walk(v, "", tag, enums))
	if err != nil {
		return body
	}
	return out
}

// keepString says a value stays as it is: identifiers, dates, hashes and urls
// always, enums and statuses unless enums is set.
func keepString(key, x string, enums bool) bool {
	if x == "" || key == "id" || key == "iid" || strings.HasSuffix(key, "At") || strings.HasSuffix(key, "_at") ||
		strings.HasPrefix(x, "gid://") || strings.HasPrefix(x, "http") || key == "sha" || key == "fileSha256" {
		return true
	}
	if enums {
		return false
	}
	return skipKey[key] || skipString.MatchString(x)
}

func walk(v any, key, tag string, enums bool) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = walk(e, k, tag, enums)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = walk(e, key, tag, enums)
		}
		return x
	case string:
		if keepString(key, x, enums) {
			return x
		}
		return hostileString(tag)
	}
	return v
}

// noCR is the payload without the carriage return, which a log legitimately
// uses to overwrite the line.
var noCR = strings.ReplaceAll(payload, "\r", "")

// hostileTrace is a job log with hostile section names, hostile lines and
// colours that are allowed to stay.
func hostileTrace(tag string) string {
	// A section without a name is labelled by its text in the strip above the log.
	unnamed := "section_start:1700000000:\r\x1b[0Kx\u009d52\u009cy\u009b2J\u202e\a\x1b[2Jz\nsection_end:1700000001:\r\x1b[0K\n"
	return unnamed + "section_start:1700000000:step_script" + payload + "\r\x1b[0K\x1b[36;1m" + hostileString(tag) + "\x1b[0;m\n" +
		"\x1b[31mred line " + canary(tag) + "line\x1b[0m " + noCR + "\n" +
		"section_end:1700000001:step_script\r\x1b[0K\n"
}

// routeTag is the canary tag of one route: tag plus the route's name, so that
// a canary on the screen says which answer it came from.
func routeTag(tag, route string) string { return tag + tagOf(route) }

// hostileFixtures serves every fixture with hostile strings, the trace hostile
// too, the token info and schema probe friendly. Each route has its own canary.
func hostileFixtures(tag string) responder {
	return func(route string, w http.ResponseWriter, r *http.Request, _ []byte) bool {
		switch {
		case route == "trace":
			serveTrace(w, r, hostileTrace(routeTag(tag, route)))
		case route == "branches" || route == "tags":
			jsonOK(w, []byte(`[{"name":`+jsonString(hostileString(routeTag(tag, route)))+`,"default":true}]`))
		case friendlyFiles[route] != "":
			jsonOK(w, hostilize(fixture(friendlyFiles[route]), routeTag(tag, route)))
		default:
			return false
		}
		return true
	}
}

// tagOf makes a canary tag from a test name: letters and digits only.
func tagOf(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
