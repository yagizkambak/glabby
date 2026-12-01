package config

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

const maxRegistryHost = 255

const registryPrefix = `(/[a-z0-9]+([._-][a-z0-9]+)*)*`

var (
	registryNameRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9.-]*[a-z0-9])?)(:([0-9]{1,5}))?` + registryPrefix + `$`)
	registryV6Re   = regexp.MustCompile(`^\[([0-9a-f:.]+)\](:([0-9]{1,5}))?` + registryPrefix + `$`)
)

var errRegistryHost = errors.New("must be host[:port][/prefix] with a dot or port in the host")

// NormalizeRegistryHost reduces " HTTPS://Registry.Corp:5050/Mirror/ " to
// "registry.corp:5050/mirror": a leading http:// or https:// (any case) and
// trailing slashes go, the rest is lower-cased and must match
// host[:port][/prefix]. A bracketed IPv6 literal is allowed. Docker reads a
// first segment without "." or a port as a Docker Hub namespace, so it must
// contain "." or ":port", be an IPv6 literal, or be "localhost". Only an
// all-blank input yields "" and no error.
func NormalizeRegistryHost(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	s = strings.ToLower(s)
	for _, scheme := range []string{"https://", "http://"} {
		if strings.HasPrefix(s, scheme) {
			s = s[len(scheme):]
			break
		}
	}
	s = strings.TrimRight(s, "/")
	if len(s) > maxRegistryHost {
		return "", errRegistryHost
	}
	if m := registryV6Re.FindStringSubmatch(s); m != nil {
		if ip := net.ParseIP(m[1]); ip == nil || !strings.Contains(m[1], ":") || !validPort(m[3]) {
			return "", errRegistryHost
		}
		return s, nil
	}
	m := registryNameRe.FindStringSubmatch(s)
	if m == nil || strings.Contains(m[1], "..") || !validPort(m[4]) {
		return "", errRegistryHost
	}
	if m[4] == "" && m[1] != "localhost" && !strings.Contains(m[1], ".") {
		return "", errRegistryHost
	}
	return s, nil
}

// validPort accepts "" (no port) and 1..65535.
func validPort(p string) bool {
	if p == "" {
		return true
	}
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535
}

// ImageAddress replaces the host part of an image location (everything before
// the first "/") with the context's registry_host. Without registry_host, with
// an unusable one, or for a location without "/", it returns location as is.
// The result is NOT validated; internal/install checks it before any copy.
func (c Context) ImageAddress(location string) string {
	if c.RegistryHost == "" {
		return location
	}
	host, err := NormalizeRegistryHost(c.RegistryHost)
	i := strings.IndexByte(location, '/')
	if err != nil || host == "" || i < 0 {
		return location
	}
	return host + location[i:]
}

// faults lists every fault of c; the text never echoes the registry_host value.
func (c Context) faults() []error {
	var out []error
	if strings.TrimSpace(c.Host) == "" {
		out = append(out, fmt.Errorf("context %q has no host", c.Name))
	} else if _, err := ParseHost(c.Host); err != nil {
		out = append(out, fmt.Errorf("context %q: host: %w", c.Name, err))
	}
	if _, err := NormalizeRegistryHost(c.RegistryHost); err != nil {
		out = append(out, fmt.Errorf("context %q: registry_host: %w", c.Name, err))
	}
	return out
}

// Problem reports every reason c cannot be used (no host, bad registry_host),
// nil when it is fine. Load, --context and the UI context switch all use it.
func (c Context) Problem() error {
	if f := c.faults(); len(f) > 0 {
		return problemList(f)
	}
	return nil
}
