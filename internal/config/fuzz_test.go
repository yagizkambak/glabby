package config

import (
	"context"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const fuzzMaxTime = 2 * time.Second

// hostSeeds mix real hosts with the inputs that make URL parsers disagree:
// userinfo, backslashes, fragments, percent escapes, brackets, ports, scheme
// tricks, Unicode lookalikes, control bytes, NUL and very long names.
var hostSeeds = []string{
	"gitlab.com", " https://GitLab.com/group/ ", "gitlab.example.com:8443", "http://localhost:8080/", "[::1]:8443", "[fe80::1%25eth0]",
	"user:pass@gitlab.com", "https://u:p@evil.example@gitlab.com", "gitlab.com@evil.example", "evil.example\\@gitlab.com", "gitlab.com\\evil.example",
	"gitlab.com?x", "gitlab.com#x", "a/b://gitlab.com", "evil.example/x@y://gitlab.com", "u@h://gitlab.com", "gitlab.com#@evil.example", "gitlab.com?@evil.example", "gitlab.com/%2e%2e/", "gitlab.com%2f@evil.example", "gitlab.com%00", "gitlab.com\x00evil.example",
	"gitlab.com\r\nHost: evil.example", "gitlab.com\t", "git lab.com", "gitlab.com:", "gitlab.com::", "gitlab.com:0", "gitlab.com:99999999999",
	"gitlab.com:abc", ":443", "://x", "https://", "//gitlab.com", "ftp://gitlab.com", "a://b://gitlab.com", "ht!tp://gitlab.com",
	"g\u0130tlab.com", "gitla\u212a.com", "\u202egitlab.com", "gitlab\u2024com", "xn--e1afmkfd.xn--p1ai", "\u0433\u0438\u0442.\u0440\u0444",
	"[::1", "::1", "[::1]x", "[]", "1.2.3.4", "1.2.3.4.5", "0x7f.1", "999.999.999.999", "-gitlab.com", "gitlab-.com", "_a.com", "a..b", ".", "..",
	strings.Repeat("a", 300) + ".com", strings.Repeat("a.", 3000) + "com", strings.Repeat("/", 5000), strings.Repeat("@", 500),
	"HTTPS://GITLAB.COM", "https://gitlab.com/a/b?x=y#z", "gitlab.com;evil.example", "gitlab.com,evil.example", "gitlab.com evil.example", "\xff.com", "\u00a0gitlab.com",
}

func FuzzParseHost(f *testing.F) {
	for _, s := range hostSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		start := time.Now()
		out, err := ParseHost(in)
		norm := NormalizeHost(in)
		if el := time.Since(start); el > fuzzMaxTime {
			t.Fatalf("%d bytes took %v", len(in), el)
		}
		if err != nil {
			if norm != "" || out != "" {
				t.Fatalf("%q: error %v but NormalizeHost %q", in, err, norm)
			}
			if msg := err.Error(); msg != ErrBadHost.Error() && msg != "empty host" {
				t.Fatalf("the error is not a fixed text: %v", err)
			}
			return
		}
		if norm != out {
			t.Fatalf("ParseHost %q, NormalizeHost %q", out, norm)
		}
		checkHost(t, in, out)
	})
}

// hostOracle is a name or a bracketed literal (a url.Parse host), and a port.
var hostOracle = regexp.MustCompile(`^(?:[a-z0-9._-]+|\[[0-9a-z:.%!$&'()*+,;=~_-]+\])(?::[0-9]+)?$`)

// inputOracle finds the authority in an accepted input: after a scheme that
// holds nothing of an authority, up to the first slash, less one empty port.
var inputOracle = regexp.MustCompile(`^(?:[^/@:?#%\[\]]+://)?([^/]*?):?(?:/.*)?$`)

// checkHost holds what a token scoped to a host relies on: the accepted host
// is plain ASCII, stable under a second pass, and is exactly the host that a
// request to BaseURL goes to, with no userinfo, path, query or fragment.
func checkHost(t *testing.T, in, out string) {
	t.Helper()
	if out == "" || len(out) > len(in) {
		t.Fatalf("ParseHost(%q) = %q", in, out)
	}
	if !hostOracle.MatchString(out) {
		t.Fatalf("ParseHost(%q) = %q is not a plain host", in, out)
	}
	if m := inputOracle.FindStringSubmatch(strings.TrimSpace(in)); m == nil || strings.ToLower(m[1]) != out {
		t.Fatalf("ParseHost(%q) = %q, but its authority is %q", in, out, m)
	}
	if again, err := ParseHost(out); err != nil || again != out {
		t.Fatalf("ParseHost(%q) = %q is not stable: %q, %v", in, out, again, err)
	}
	u, err := url.Parse("https://" + out)
	if err != nil || u.Host != out || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" {
		t.Fatalf("https://%s parses as %+v (%v)", out, u, err)
	}
	c := Context{Host: in}
	if c.BaseURL() != "https://"+out || c.HostLabel() != out {
		t.Fatalf("BaseURL %q, HostLabel %q for %q", c.BaseURL(), c.HostLabel(), out)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, c.BaseURL()+"/api/v4/user", http.NoBody)
	if err != nil || req.URL.Host != out || req.Host != out || req.URL.User != nil || req.URL.Path != "/api/v4/user" {
		t.Fatalf("a request to %q goes to host %q, path %q (%v)", c.BaseURL(), req.URL.Host, req.URL.Path, err)
	}
}

var registrySeeds = []string{
	"registry.corp", " HTTPS://Registry.Corp:5050/Mirror/ ", "http://registry.corp/", "localhost", "localhost:5000", "[::1]:5000/x", "[::ffff:1.2.3.4]",
	"[::1", "[g::1]", "[1.2.3.4]", "[1::2::3]", "[:::]", "[::1]:0", "[::1]:99999", "registry.corp:0", "registry", "registry:0", "registry:65536", "registry:099999", "a..b", ".a.b", "a.b.", "a.b//x", "a.b/x//y", "a.b/X",
	"a.b/-x", "a.b/x-", "a.b/x__y", "a.b/x.y_z-w", "user@a.b", "a.b?x", "a.b#x", "a.b\\x", "a.b/%2e", "a.b\x00", "a.b\u202e", "a.b\r\n",
	strings.Repeat("a", 254) + ".b", strings.Repeat("a.", 200), strings.Repeat("/x", 300), "", "   ", "https://", "https:///x",
}

func FuzzNormalizeRegistryHost(f *testing.F) {
	for _, s := range registrySeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		start := time.Now()
		out, err := NormalizeRegistryHost(in)
		addr := Context{RegistryHost: in}.ImageAddress("gitlab.example.com/g/p/img")
		if el := time.Since(start); el > fuzzMaxTime {
			t.Fatalf("%d bytes took %v", len(in), el)
		}
		if err != nil {
			if out != "" || err.Error() != errRegistryHost.Error() {
				t.Fatalf("output %q, error %v", out, err)
			}
			return
		}
		if out == "" {
			if strings.TrimSpace(in) != "" {
				t.Fatalf("%q accepted as empty", in)
			}
			return
		}
		checkRegistry(t, in, out, addr)
	})
}

const registryMax = 255 // written out: a longer limit must fail a seed

var registryOracle = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?|\[[0-9a-f:.]+\])(?::[0-9]{1,5})?(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*$`)

func checkRegistry(t *testing.T, in, out, addr string) {
	t.Helper()
	if len(out) > registryMax || !registryOracle.MatchString(out) || strings.Contains(out, "..") || strings.HasSuffix(out, "/") {
		t.Fatalf("NormalizeRegistryHost(%q) = %q", in, out)
	}
	if again, err := NormalizeRegistryHost(out); err != nil || again != out {
		t.Fatalf("NormalizeRegistryHost(%q) = %q is not stable: %q, %v", in, out, again, err)
	}
	if want := out + "/g/p/img"; addr != want {
		t.Fatalf("ImageAddress = %q, want %q", addr, want)
	}
	first, _, _ := strings.Cut(out, "/")
	if i := strings.LastIndexByte(first, ':'); i >= 0 && !strings.HasSuffix(first, "]") {
		if p, err := strconv.Atoi(first[i+1:]); err != nil || p < 1 || p > 65535 {
			t.Fatalf("NormalizeRegistryHost(%q) = %q has no usable port", in, out)
		}
	}
	if v6, _, ok := strings.Cut(strings.TrimPrefix(first, "["), "]"); ok && (net.ParseIP(v6) == nil || !strings.Contains(v6, ":")) {
		t.Fatalf("NormalizeRegistryHost(%q) = %q is not an address", in, out)
	}
	if !strings.ContainsAny(first, ".:") && first != "localhost" && !strings.HasPrefix(first, "[") {
		t.Fatalf("%q reads as a Docker Hub namespace", out)
	}
}

func FuzzParseSize(f *testing.F) {
	for _, s := range []string{
		"2GiB", "500MiB", "10KiB", "1B", "1", "0", "-1", "+1", " 5 mib ", "9223372036854775807", "9223372036854775808", "9007199254740993KiB",
		"8589934591GiB", "8589934592GiB", "8796093022207MiB", "8796093022208MiB", "9223372036854775807B", "1e3", "0x10", "1_000", "1.5GiB", "1GB", "1 GiB x", "",
		"\u0661\u0662", "1\u202eGiB", "1\x00", strings.Repeat("9", 5000), strings.Repeat("9", 5000) + "GiB", "00000000000000000001GiB",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		start := time.Now()
		n, err := ParseSize(in)
		if el := time.Since(start); el > fuzzMaxTime {
			t.Fatalf("%d bytes took %v", len(in), el)
		}
		if err != nil {
			if n != 0 {
				t.Fatalf("error with size %d", n)
			}
			return
		}
		if n <= 0 {
			t.Fatalf("ParseSize(%q) = %d", in, n)
		}
		if want := sizeOracle(in); want.Cmp(big.NewInt(n)) != 0 {
			t.Fatalf("ParseSize(%q) = %d, want %v", in, n, want)
		}
	})
}

// sizeOracle reads an accepted size with numbers that cannot overflow.
func sizeOracle(in string) *big.Int {
	t := strings.TrimSpace(in)
	digits := t[:len(t)-len(strings.TrimLeft(t, "0123456789"))]
	n, _ := new(big.Int).SetString(digits, 10)
	shift := map[string]uint{"": 0, "b": 0, "kib": 10, "mib": 20, "gib": 30}
	s, ok := shift[strings.ToLower(strings.TrimSpace(t[len(digits):]))]
	if n == nil || !ok {
		return big.NewInt(-1)
	}
	return n.Lsh(n, s)
}

var yamlSeeds = []string{
	"",
	"current-context: work\ncontexts:\n  - name: work\n    host: gitlab.com\n    project: g/p\n    poll_interval: 5s\n    registry_host: registry.corp:5050/m\ntheme: dark\ndownload_dir: ~/dl\ndownload_max_size: 2GiB\nexperimental: [a]\ntelemetry: \"on\"\n",
	"contexts:\n  - name: a\n    host: https://u:p@evil.example/\n",
	"contexts:\n  - name: a\n    host: gitlab.com\n  - name: a\n    host: gitlab.com\n",
	"current-context: nope\ncontexts: []\n",
	"contexts: [\n", "contexts: {a: b}\n", "contexts: 5\n", "\t\n", "---\n---\n", "...\n", "%YAML 1.2\n---\n", "!!binary x\n", "!!python/object:os.system x\n",
	"a: &a [*a]\n", "contexts: &a\n  - *a\n", "x: &a\n  host: gitlab.com\ncontexts:\n  - <<: *a\n    name: n\n",
	"contexts:\n  - name: &n n\n    host: &h gitlab.com\n    project: *n\n",
	"a: &a [x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c]\ne: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d]\nf: &f [*e,*e,*e,*e,*e,*e,*e,*e,*e]\ng: &g [*f,*f,*f,*f,*f,*f,*f,*f,*f]\nh: &h [*g,*g,*g,*g,*g,*g,*g,*g,*g]\ncontexts: *h\n",
	"contexts: " + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + "\n",
	"contexts:\n" + strings.Repeat("  - name: c\n    host: gitlab.com\n", 2000),
	"theme: " + strings.Repeat("x", 100000) + "\n",
	"poll_interval: 99999999999999999999\ncontexts:\n  - name: a\n    host: g.com\n    poll_interval: 1e400\n",
	"contexts:\n  - name: a\n    host: g.com\n    host: h.com\n", "contexts:\n  - name: \"\\x1b]52;c;x\\x07\"\n    host: \"g.com\\u202e\"\n",
	"\xff\xfe", "\xef\xbb\xbfcontexts: []\n", "contexts:\n  - name: a\n    host: gitlab.com\x00\n", "? [a]\n: b\n", "contexts: !!set {a, b}\n", "key: |\n  " + strings.Repeat("x", 4000) + "\n",
}

// loadErrRe is every error text a load may give. A name is the only value of
// the file in it, quoted.
var loadErrRe = func() *regexp.Regexp {
	const name = `"(?:[^"\\\x00-\x1f\x7f]|\\.)*"`
	one := `(?:context ` + name + ` has no host|context ` + name + `: host: ` + regexp.QuoteMeta(ErrBadHost.Error()) +
		`|context ` + name + `: registry_host: ` + regexp.QuoteMeta(errRegistryHost.Error()) +
		`|duplicate context ` + name + `|current-context does not exist: ` + name + `)`
	return regexp.MustCompile(`^config is not valid YAML(?: \(line \d+\))?$|^invalid config \(config\.yaml\): ` + one + `(?:; ` + one + `)*$`)
}()

// FuzzLoadYAML feeds hostile bytes through Load and LoadLenient: no panic, the
// time is bounded (alias bombs included), the lenient error is a fixed text
// with at most a line number, and an accepted config is usable data.
func FuzzLoadYAML(f *testing.F) {
	for _, s := range yamlSeeds {
		f.Add([]byte(s))
	}
	dir := f.TempDir()
	path := filepath.Join(dir, "config.yaml")
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			t.Skip("over the read cap, which has its own tests")
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		lenient, lerr := LoadLenient(path)
		strict, serr := Load(path)
		if el := time.Since(start); el > fuzzMaxTime {
			t.Fatalf("%d bytes took %v", len(data), el)
		}
		checkLoadErrors(t, lerr, serr)
		if lerr == nil {
			checkLoaded(t, lenient, serr)
		}
		if serr == nil && (strict == nil || len(strict.Contexts) != len(lenient.Contexts)) {
			t.Fatal("strict and lenient disagree")
		}
	})
}

func checkLoadErrors(t *testing.T, lerr, serr error) {
	t.Helper()
	for _, err := range []error{lerr, serr} {
		if err != nil && !loadErrRe.MatchString(err.Error()) {
			t.Fatalf("error text %q is not one of the fixed forms", err)
		}
	}
	if lerr != nil && serr == nil {
		t.Fatalf("lenient failed (%v) but strict read it", lerr)
	}
}

func checkLoaded(t *testing.T, cfg *Config, strictErr error) {
	t.Helper()
	if cfg == nil {
		t.Fatal("nil config without error")
	}
	for _, c := range cfg.Contexts {
		h := c.HostLabel()
		if h != "" && h != "(invalid host)" && NormalizeHost(c.Host) != h {
			t.Fatalf("HostLabel %q for host %q", h, c.Host)
		}
		if strictErr == nil {
			if err := c.Problem(); err != nil {
				t.Fatalf("strict load accepted a context with a problem: %v", err)
			}
		}
		if !utf8.ValidString(c.Host) || c.Poll() <= 0 {
			t.Fatalf("context %+v", c)
		}
	}
}

// FuzzLoadContext writes a context with a hostile host and registry_host
// through YAML and checks that the strict load keeps both values out of its
// error text, and that a context it accepts is what ParseHost accepts.
func FuzzLoadContext(f *testing.F) {
	for _, h := range hostSeeds {
		f.Add(h, "registry.corp")
	}
	for _, r := range registrySeeds {
		f.Add("gitlab.com", r)
	}
	dir := f.TempDir()
	path := filepath.Join(dir, "config.yaml")
	f.Fuzz(func(t *testing.T, host, registry string) {
		data, ok := contextFile(host, registry)
		if !ok {
			t.Skip("yaml.v3 does not round-trip this value")
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Load(path)
		_, herr := ParseHost(host)
		_, rerr := NormalizeRegistryHost(registry)
		if want := strings.TrimSpace(host) == "" || herr != nil || rerr != nil; want != (err != nil) {
			t.Fatalf("host %q registry %q: Load error %v, ParseHost %v, registry %v", host, registry, err, herr, rerr)
		}
		if err != nil {
			if text := err.Error(); !loadErrRe.MatchString(text) || strings.Count(text, `"`) != 2*strings.Count(text, `context "c"`) {
				t.Fatalf("Load error %q is not one of the fixed forms", err)
			}
			return
		}
		checkHost(t, host, NormalizeHost(got.Contexts[0].Host))
	})
}

// roundTrips reports whether data reads back with the same host and
// registry_host. yaml.v3 writes a value such as " #\n" as a block scalar that
// it reads back as "" (a library fault, reported apart); such a file never
// held the values under test.
func roundTrips(data []byte, host, registry string) bool {
	var back Config
	return yaml.Unmarshal(data, &back) == nil && len(back.Contexts) == 1 &&
		back.Contexts[0].Host == host && back.Contexts[0].RegistryHost == registry
}

// contextFile is the YAML of one context with the given values, and whether it
// reads back as those values.
func contextFile(host, registry string) ([]byte, bool) {
	if !utf8.ValidString(host) || !utf8.ValidString(registry) {
		return nil, false // yaml writes invalid UTF-8 as an escaped string
	}
	data, err := yaml.Marshal(Config{CurrentContext: "c", Contexts: []Context{{Name: "c", Host: host, RegistryHost: registry}}})
	return data, err == nil && roundTrips(data, host, registry)
}
