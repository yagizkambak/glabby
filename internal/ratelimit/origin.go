package ratelimit

import "net/url"

// HostKey is host (with an optional port) as a comparison key for scheme:
// ASCII-lower-cased, without an empty or default port. It is "" for an empty
// host and for any host with a non-ASCII byte: strings.ToLower would fold
// U+0130 (and U+212A) to ASCII letters that net/http dials as another
// (punycode) host, so such a host is never the GitLab host.
func HostKey(scheme, host string) string {
	if host == "" {
		return ""
	}
	for i := range len(host) {
		if host[i] >= 0x80 {
			return ""
		}
	}
	host = asciiLower(host)
	if host[len(host)-1] == ':' {
		host = host[:len(host)-1]
	}
	switch asciiLower(scheme) {
	case "http":
		return trimSuffix(host, ":80")
	case "https":
		return trimSuffix(host, ":443")
	}
	return host
}

// OriginKey is scheme://HostKey, or "" when the host has no key. Callers must
// treat "" as unequal to everything, itself included.
func OriginKey(u *url.URL) string {
	h := HostKey(u.Scheme, u.Host)
	if h == "" {
		return ""
	}
	return asciiLower(u.Scheme) + "://" + h
}

// SameOrigin reports whether a and b have the same, non-empty origin key.
func SameOrigin(a, b *url.URL) bool {
	k := OriginKey(a)
	return k != "" && k == OriginKey(b)
}

// ASCIILower lower-cases A-Z only.
func ASCIILower(s string) string { return asciiLower(s) }

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

func trimSuffix(s, suffix string) string {
	if len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix {
		return s[:len(s)-len(suffix)]
	}
	return s
}
