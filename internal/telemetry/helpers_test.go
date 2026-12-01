package telemetry

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const testID = "3f1c9a2e-7b4d-4e21-9c0a-5d8e1f6a2b70"

// memGen is the generation a memStore gives a store that has none.
const memGen = 7

// memStore records how often it was touched so tests can see that counting
// and a disabled counter do no I/O.
type memStore struct {
	mu      sync.Mutex
	data    Data
	loads   int
	updates int
}

func (m *memStore) Load() (Data, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loads++
	return cloneData(m.data), nil
}

func (m *memStore) Clear() error { return m.Bump(nil) }

func (m *memStore) Bump(after func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, err := newGen()
	if err != nil {
		return err
	}
	m.data = Data{Gen: g}
	if after != nil {
		return after()
	}
	return nil
}

func (m *memStore) UpdateWithin(_ time.Duration, fn func(*Data)) error { return m.Update(fn) }

func (m *memStore) Update(fn func(*Data)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updates++
	d := cloneData(m.data)
	if d.Gen == 0 { // like FileStore: no generation, a fresh one and no days
		d = Data{Gen: memGen, Days: map[string]*Counts{}}
	}
	fn(&d)
	m.data = d
	return nil
}

func cloneData(d Data) Data {
	out := Data{Gen: d.Gen, Days: map[string]*Counts{}}
	for k, v := range d.Days {
		c := *v
		c.Screens, c.Actions = copyMap(v.Screens), copyMap(v.Actions)
		out.Days[k] = &c
	}
	return out
}

func copyMap(m map[string]int) map[string]int {
	if m == nil {
		return nil
	}
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

type captureSender struct {
	got []Payload
	err error
}

func (c *captureSender) Send(_ context.Context, p Payload) error {
	if c.err != nil {
		return c.err
	}
	c.got = append(c.got, p)
	return nil
}

func clockAt(day string) func() time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", day+" 10:00", time.Local)
	if err != nil {
		panic(err)
	}
	return func() time.Time { return t }
}

func yes() bool { return true }

func fileStore(t *testing.T) *FileStore {
	t.Helper()
	return NewFileStore(filepath.Join(t.TempDir(), "state", "telemetry.json"))
}

func testMeta() Meta {
	return Meta{InstallID: testID, Version: "0.5.0", OS: "linux", Arch: "amd64", Theme: "tech-innovation"}
}

// counter is an enabled counter on the given day, with the test meta.
func counter(st Store, day string) *Counter {
	c := New(st, yes, clockAt(day))
	c.SetMeta(testMeta())
	c.SyncGeneration()
	return c
}

func mustPersist(t *testing.T, cs ...*Counter) {
	t.Helper()
	for _, c := range cs {
		if err := c.Persist(); err != nil {
			t.Fatal(err)
		}
	}
}
