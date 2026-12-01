package telemetry

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzLoad feeds hostile state-file bytes to decode: no panic, and what comes
// back is bounded and passes the payload rules.
func FuzzLoad(f *testing.F) {
	for _, seed := range []string{
		`{"gen":3,"days":{"2026-11-27":{"screens":{"a":1},"actions":{"retry_job":2}}}}`,
		`{"days":{"2026-11-27":null}}`,
		`{"gen":-1,"days":null}`,
		`{"gen":18446744073709551616,"days":{}}`,
		`{"gen":18446744073709551615,"days":{}}`,
		`{"days":{"2026-11-27":{"screens":{"a":999999999999999999999}}}}`,
		`{"days":{"2026-11-27":{"screens":{"a":-5,"A":1}}}}`,
		`{"days":{"2026-11-27":{}},"days":{"x":{}},"gen":1,"gen":2}`,
		"{\"days\":{\"2026-11-27\":{\"screens\":{\"a\\u0000b\":1}}}}\x00",
		strings.Repeat("[", 500),
		`{"days":` + strings.Repeat(`{"a":`, 300) + `1` + strings.Repeat("}", 300) + `}`,
		"",
		"null",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		d, err := decode(raw)
		if err != nil {
			return
		}
		if d.Gen == genUnknown {
			t.Fatal("the reserved generation was accepted")
		}
		checkLoaded(t, d)
		// A load must also be safe to send from and to merge into.
		c := New(&memStore{data: d}, yes, clockAt("2026-12-31"))
		c.SetMeta(testMeta())
		_ = c.Pending()
	})
}

// A file over the size limit is an error, not a partial read.
func TestLoadRefusesAFileOverTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.json")
	raw := append([]byte(`{"days":{}}`), bytes.Repeat([]byte(" "), maxStoreFile)...)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(path).Load(); err == nil {
		t.Fatal("an oversized file was accepted")
	}
}

// checkLoaded is what every loaded file must satisfy.
func checkLoaded(t *testing.T, d Data) {
	t.Helper()
	if len(d.Days) > maxStoredDays {
		t.Fatalf("%d days loaded", len(d.Days))
	}
	for day, k := range d.Days {
		if k == nil || len(k.Screens) > maxKeys || len(k.Actions) > maxKeys {
			t.Fatalf("unbounded or null day %q: %+v", day, k)
		}
		checkMap(t, k.Screens, keyPattern.MatchString)
		checkMap(t, k.Actions, func(s string) bool { return knownActions[s] })
	}
}

func checkMap(t *testing.T, m map[string]int, valid func(string) bool) {
	t.Helper()
	for name, v := range m {
		if !valid(name) || v < 0 || v > maxValue {
			t.Fatalf("bad entry %q=%d", name, v)
		}
	}
}
