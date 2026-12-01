package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"

	"gitlab.com/yagizkambak/glabby/internal/config"
)

func TestEnabledPrecedence(t *testing.T) {
	on, off, unset := config.Config{Telemetry: "on"}, config.Config{Telemetry: "off"}, config.Config{}
	cases := []struct {
		name string
		cfg  config.Config
		env  string
		flag bool
		want bool
	}{
		{"on", on, "", false, true},
		{"off", off, "", false, false},
		{"unset means off", unset, "", false, false},
		{"unknown value means off", config.Config{Telemetry: "yes"}, "", false, false},
		{"DO_NOT_TRACK=1 wins", on, "1", false, false},
		{"DO_NOT_TRACK=true wins", on, "true", false, false},
		{"DO_NOT_TRACK=0 does not", on, "0", false, true},
		{"flag wins", on, "", true, false},
		{"flag and env", on, "1", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string {
				if k == "DO_NOT_TRACK" {
					return tc.env
				}
				return ""
			}
			if got := Enabled(tc.cfg, getenv, tc.flag); got != tc.want {
				t.Fatalf("Enabled = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCounterNoopWhenDisabled(t *testing.T) {
	st := &memStore{}
	c := New(st, func() bool { return false }, clockAt("2026-11-28"))
	c.Screen("pipelines")
	c.Action(ActionRetryJob)
	mustPersist(t, c)
	if err := c.Flush(t.Context(), &captureSender{}); err != nil {
		t.Fatal(err)
	}
	if st.loads != 0 || st.updates != 0 {
		t.Fatalf("a disabled counter touched the store: %d loads, %d updates", st.loads, st.updates)
	}
}

func TestCountingNeverTouchesTheStore(t *testing.T) {
	st := &memStore{}
	c := counter(st, "2026-11-28")
	st.loads, st.updates = 0, 0 // the start read the generation
	c.Screen("pipelines")
	c.Action(ActionRetryJob)
	if st.loads != 0 || st.updates != 0 {
		t.Fatalf("counting did I/O (UI goroutine): %d loads, %d updates", st.loads, st.updates)
	}
	mustPersist(t, c)
	if st.updates != 1 {
		t.Fatalf("updates = %d, want 1", st.updates)
	}
	mustPersist(t, c) // nothing new: no write
	if st.updates != 1 {
		t.Fatal("an idle persist wrote")
	}
}

func TestCounterPersistsPerDay(t *testing.T) {
	fs := fileStore(t)
	c := counter(fs, "2026-11-27")
	c.Screen("pipelines")
	c.Screen("pipelines")
	c.Action(ActionRetryJob)
	d2 := counter(fs, "2026-11-28") // a later run, same file
	d2.Screen("joblog")
	mustPersist(t, c, d2)
	ps := d2.Pending()
	if len(ps) != 2 || ps[0].Day != "2026-11-27" || ps[1].Day != "2026-11-28" {
		t.Fatalf("pending = %+v", ps)
	}
	if ps[0].Screens["pipelines"] != 2 || ps[0].Actions["retry_job"] != 1 || ps[1].Screens["joblog"] != 1 {
		t.Fatalf("counts = %+v", ps)
	}
	fi, err := os.Stat(fs.Path())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v %v", fi, err)
	}
}

func TestTwoCountersOneFileMerge(t *testing.T) {
	fs := fileStore(t)
	a, b := counter(fs, "2026-11-27"), counter(fs, "2026-11-27")
	a.Screen("pipelines")
	a.Screen("pipelines")
	b.Screen("pipelines")
	b.Action(ActionRetryJob)
	mustPersist(t, a, b)
	d, err := fs.Load()
	if err != nil || d.Days["2026-11-27"].Screens["pipelines"] != 3 || d.Days["2026-11-27"].Actions["retry_job"] != 1 {
		t.Fatalf("merge lost counts: %+v %v", d.Days["2026-11-27"], err)
	}
	// A flushes the past day; B's later persist must not bring it back.
	a2 := counter(fs, "2026-11-28")
	if err := a2.Flush(t.Context(), &captureSender{}); err != nil {
		t.Fatal(err)
	}
	b2 := counter(fs, "2026-11-28")
	b2.Screen("joblog")
	mustPersist(t, b2)
	d, _ = fs.Load()
	if _, back := d.Days["2026-11-27"]; back || d.Days["2026-11-28"].Screens["joblog"] != 1 {
		t.Fatalf("flushed day returned: %+v", d.Days)
	}
}

func TestFlushSendsPastDaysOnly(t *testing.T) {
	fs := fileStore(t)
	old := counter(fs, "2026-11-27")
	old.Screen("pipelines")
	c := counter(fs, "2026-11-28")
	c.Screen("joblog")
	mustPersist(t, old, c)
	s := &captureSender{}
	if err := c.Flush(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 1 || s.got[0].Day != "2026-11-27" || s.got[0].InstallID != testID {
		t.Fatalf("sent %+v, want only 2026-11-27", s.got)
	}
	left := c.Pending()
	if len(left) != 1 || left[0].Day != "2026-11-28" {
		t.Fatalf("after flush: %+v", left)
	}
}

func TestFlushWindowSkewAndCap(t *testing.T) {
	st := &memStore{data: Data{Gen: memGen, Days: map[string]*Counts{}}}
	for _, d := range []string{"2025-01-01", "2026-12-05", "2026-11-28", "2026-11-29"} {
		st.data.Days[d] = &Counts{Screens: map[string]int{"a": 1}}
	}
	for i := range 10 { // ten ordinary past days
		st.data.Days[time.Date(2026, 11, 1+i, 0, 0, 0, 0, time.Local).Format(dayLayout)] = &Counts{Screens: map[string]int{"a": 1}}
	}
	c := counter(st, "2026-11-29")
	s := &captureSender{}
	if err := c.Flush(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != maxDaysPerStart || s.got[0].Day != "2026-11-01" {
		t.Fatalf("sent %d days from %q, want %d from the oldest", len(s.got), s.got[0].Day, maxDaysPerStart)
	}
	for _, p := range s.got {
		if p.Day >= "2026-11-29" {
			t.Fatalf("sent a day that is not complete: %s", p.Day)
		}
	}
	for _, gone := range []string{"2025-01-01", "2026-12-05"} {
		if _, ok := st.data.Days[gone]; ok {
			t.Errorf("day %s (too old or from a skewed clock) was kept", gone)
		}
	}
	if _, ok := st.data.Days["2026-11-29"]; !ok {
		t.Error("today was deleted")
	}
}

func TestFlushKeepsDayOnFailureAndBadID(t *testing.T) {
	fs := fileStore(t)
	old := counter(fs, "2026-11-27")
	old.Screen("pipelines")
	mustPersist(t, old)
	c := counter(fs, "2026-11-28")
	if err := c.Flush(t.Context(), &captureSender{err: errors.New("down")}); err == nil {
		t.Fatal("want the send error")
	}
	if len(c.Pending()) != 1 {
		t.Fatal("a failed day must stay")
	}
	c.SetMeta(Meta{InstallID: "not-a-uuid"})
	s := &captureSender{}
	if err := c.Flush(t.Context(), s); !errors.Is(err, ErrBadInstallID) || len(s.got) != 0 {
		t.Fatalf("err=%v sent=%d", err, len(s.got))
	}
}

func TestInstallIDIsCreatedOnFirstSendOnly(t *testing.T) {
	st := &memStore{}
	calls := 0
	c := counter(st, "2026-11-28")
	c.SetIDSource(func() (string, error) { calls++; return testID, nil })
	c.Screen("pipelines")
	mustPersist(t, c)
	if err := c.Flush(t.Context(), &captureSender{}); err != nil || calls != 0 {
		t.Fatalf("id requested with nothing to send: calls=%d err=%v", calls, err)
	}
	d := counter(st, "2026-11-29")
	d.SetIDSource(c.idFn)
	if err := d.Flush(t.Context(), &captureSender{}); err != nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	off := New(st, func() bool { return false }, clockAt("2026-11-29"))
	off.SetIDSource(c.idFn)
	_ = off.Flush(t.Context(), &captureSender{})
	if calls != 1 {
		t.Fatal("a disabled counter asked for the install id")
	}
}

func TestSetEnabledFlip(t *testing.T) {
	fs := fileStore(t)
	c := New(fs, func() bool { return false }, clockAt("2026-11-28"))
	c.SetMeta(testMeta())
	c.Screen("pipelines")
	mustPersist(t, c)
	if _, err := os.Stat(fs.Path()); !os.IsNotExist(err) {
		t.Fatal("a disabled counter created the state file")
	}
	if err := c.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	c.Screen("pipelines")
	mustPersist(t, c)
	c.Screen("joblog") // still in memory
	if _, err := os.Stat(fs.Path()); err != nil {
		t.Fatal("no state file after enabling")
	}
	if err := c.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	mustPersist(t, c)
	if d, err := fs.Load(); err != nil || len(d.Days) != 0 || len(c.Pending()) != 0 {
		t.Fatalf("disabling kept counts: %+v %v", c.Pending(), err)
	}
	c.Screen("pipelines")
	if len(c.Pending()) != 0 {
		t.Fatal("counted while disabled")
	}
}

func TestVersionAndThemeFixedPerDay(t *testing.T) {
	st := &memStore{}
	c := counter(st, "2026-11-27")
	c.Screen("a")
	c.SetMeta(Meta{Version: "0.6.0", Theme: "other", OS: "linux", Arch: "amd64"})
	c.Screen("b") // same day: keeps the first label
	mustPersist(t, c)
	p := counter(st, "2026-11-28").Pending()[0]
	if p.Version != "0.5.0" || p.Theme != "tech-innovation" {
		t.Fatalf("payload relabelled: %+v", p)
	}
}

func TestBadVersionDropped(t *testing.T) {
	st := &memStore{}
	c := counter(st, "2026-11-27")
	c.SetMeta(Meta{Version: "v1 (build \"x\")", Theme: "no theme", OS: "linux", Arch: "amd64"})
	c.Screen("a")
	p := c.Pending()[0]
	if p.Version != "" || p.Theme != "" {
		t.Fatalf("version %q theme %q travelled", p.Version, p.Theme)
	}
}

func TestStoreLoadRefusesNonRegularFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.json")
	if err := os.WriteFile(target, []byte(`{"days":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "telemetry.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, err := NewFileStore(link).Load(); err == nil {
		t.Fatal("a symlink was followed")
	}
	if _, err := NewFileStore(dir).Load(); err == nil {
		t.Fatal("a directory was read")
	}
}

func TestUnknownActionDropped(t *testing.T) {
	st := &memStore{}
	c := counter(st, "2026-11-28")
	c.Action("not_in_names")
	c.Action("Retry-Job")
	c.Action("")
	if len(c.Pending()) != 0 {
		t.Fatalf("unknown actions were counted: %+v", c.Pending())
	}
	for _, a := range Actions() {
		if !keyPattern.MatchString(a) {
			t.Errorf("action %q breaks the key rule", a)
		}
		c.Action(a)
	}
	if got := len(c.Pending()[0].Actions); got != len(Actions()) {
		t.Fatalf("counted %d of %d known actions", got, len(Actions()))
	}
}

func TestCounterKeyLimits(t *testing.T) {
	st := &memStore{}
	c := counter(st, "2026-11-28")
	for _, bad := range []string{"Pipelines", "a-b", "has space", "", "123", "waytoolongwaytoolongwaytoolong_x_y"} {
		c.Screen(bad)
	}
	if len(c.Pending()) != 0 {
		t.Fatalf("bad screen keys counted: %+v", c.Pending())
	}
	for i := range maxKeys + 5 {
		c.Screen(string(rune('a'+i/26)) + string(rune('a'+i%26)))
	}
	if n := len(c.delta.Days["2026-11-28"].Screens); n != maxKeys {
		t.Fatalf("%d keys, want the cap %d", n, maxKeys)
	}
	c.delta.Days["2026-11-28"].Screens["aa"] = maxValue
	c.Screen("aa")
	if v := c.delta.Days["2026-11-28"].Screens["aa"]; v != maxValue {
		t.Fatalf("value %d, want clamp to %d", v, maxValue)
	}
}

func TestCounterConcurrentFlushAndCount(t *testing.T) {
	st := &memStore{}
	old := counter(st, "2026-11-27")
	old.Screen("pipelines")
	mustPersist(t, old)
	c := counter(st, "2026-11-28")
	bs := &blockingSender{started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- c.Flush(t.Context(), bs) }()
	<-bs.started
	for range 100 { // while the send is in flight
		c.Screen("joblog")
	}
	close(bs.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mustPersist(t, c)
	d, _ := st.Load()
	if _, ok := d.Days["2026-11-27"]; ok || d.Days["2026-11-28"].Screens["joblog"] != 100 {
		t.Fatalf("days = %+v", d.Days)
	}
}

type blockingSender struct {
	started, release chan struct{}
	once             sync.Once
}

func (b *blockingSender) Send(context.Context, Payload) error {
	b.once.Do(func() { close(b.started) })
	<-b.release
	return nil
}

func TestInstallIDFileLivesInStateDir(t *testing.T) {
	dir := t.TempDir()
	a, err := InstallID(dir)
	b, _ := InstallID(dir)
	if err != nil || !uuidPattern.MatchString(a) || a != b {
		t.Fatalf("ids %q %q err %v", a, b, err)
	}
	fi, err := os.Stat(filepath.Join(dir, idFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("id file: %v %v", fi, err)
	}
	n, err := ResetInstallID(dir)
	if err != nil || n == a {
		t.Fatalf("reset gave %q (old %q) err %v", n, a, err)
	}
}

func TestNewInstallIDIsUUIDv4(t *testing.T) {
	a, err := NewInstallID()
	b, _ := NewInstallID()
	if err != nil || !uuidPattern.MatchString(a) || a == b {
		t.Fatalf("ids %q %q err %v", a, b, err)
	}
}

func TestManyInstancesPersistWithoutLosingCounts(t *testing.T) {
	fs := fileStore(t)
	const workers, rounds = 8, 10
	var counters []*Counter
	for range workers { // the starts are serial: a start has a short lock budget of its own
		counters = append(counters, counter(fs, "2026-11-27"))
	}
	var wg sync.WaitGroup
	for _, c := range counters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				c.Screen("pipelines")
				if err := c.persist(time.Minute, true); err != nil { // a slow disk must not fail the save
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	d, err := fs.Load()
	if err != nil || d.Days["2026-11-27"].Screens["pipelines"] != workers*rounds {
		t.Fatalf("counts = %+v, err %v; want %d", d.Days["2026-11-27"], err, workers*rounds)
	}
}

func TestPersistWritesNothingOnceDisabled(t *testing.T) {
	fs := fileStore(t)
	c := counter(fs, "2026-11-27")
	c.Screen("pipelines")
	c.on.Store(false) // turned off by another path between counting and saving
	mustPersist(t, c)
	if d, err := fs.Load(); err != nil || len(d.Days) != 0 {
		t.Fatalf("a disabled counter wrote its counts: %+v %v", d, err)
	}
}

// consentFrom reads telemetry: on|off from a config file, like the app does.
func consentFrom(path string) func() bool {
	return func() bool {
		cfg, err := config.LoadLenient(path)
		return err == nil && StateOf(*cfg) == StateOn
	}
}

func TestOptOutByAnotherInstanceIsHonoured(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("telemetry: \"on\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fs := fileStore(t)
	a, b := counter(fs, "2026-11-27"), counter(fs, "2026-11-27")
	a.SetConsent(consentFrom(cfgPath))
	b.SetConsent(consentFrom(cfgPath))
	a.Screen("pipelines")
	b.Screen("pipelines")
	mustPersist(t, a)
	// The user opts out in instance A: config says off and the data goes.
	if err := os.WriteFile(cfgPath, []byte("telemetry: \"off\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	// B still runs with unsaved counts and saves on its way out.
	mustPersist(t, b)
	if d, err := fs.Load(); err != nil || len(d.Days) != 0 {
		t.Fatalf("a running instance saved counts after the opt-out: %+v %v", d, err)
	}
	if b.IsEnabled() {
		t.Fatal("the instance kept counting after the opt-out")
	}
	b2 := counter(fs, "2026-11-28")
	b2.SetConsent(consentFrom(cfgPath))
	if err := b2.Flush(t.Context(), &captureSender{}); err != nil || len(b2.Pending()) != 0 {
		t.Fatalf("flush after opt-out: %v %+v", err, b2.Pending())
	}
}

type failingStore struct{ memStore }

func (f *failingStore) UpdateWithin(time.Duration, func(*Data)) error { return errors.New("disk full") }

func TestFailedPersistKeepsCountsOnlyWhileEnabled(t *testing.T) {
	c := counter(&failingStore{}, "2026-11-27")
	c.Screen("a")
	if c.Persist() == nil || len(c.delta.Days) != 1 {
		t.Fatal("a failed persist must keep the counts")
	}
	c.on.Store(false)
	_ = c.Persist()
	if len(c.delta.Days) != 0 {
		t.Fatal("counts came back after the counter was turned off")
	}
}

func TestFirstRunNoCreatesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	c := New(NewFileStore(filepath.Join(dir, "telemetry.json")), func() bool { return false }, clockAt("2026-11-28"))
	if err := c.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("answering no created the state directory")
	}
}

func TestStopIsIdempotentAndBoundedByTheLock(t *testing.T) {
	fs := fileStore(t)
	c := counter(fs, "2026-11-27")
	stop := c.Run(time.Hour)
	unlock, err := fsutil.Lock(fs.Path() + ".lock") // another instance holds it
	if err != nil {
		t.Fatal(err)
	}
	c.Screen("pipelines")
	start := time.Now()
	stop()
	stop() // a second call must not panic
	unlock()
	if time.Since(start) > 3*time.Second {
		t.Fatalf("stop waited %v for the lock", time.Since(start))
	}
	if d, err := fs.Load(); err != nil || len(d.Days) != 0 {
		t.Fatalf("counts were written without the lock: %+v %v", d, err)
	}
}

// funcSender runs fn on every send.
type funcSender func(Payload) error

func (f funcSender) Send(_ context.Context, p Payload) error { return f(p) }

func TestFlushStopsWhenOptedOutDuringASend(t *testing.T) {
	st := &memStore{}
	for _, day := range []string{"2026-11-20", "2026-11-21", "2026-11-22", "2026-11-23"} {
		c := counter(st, day)
		c.Screen("pipelines")
		mustPersist(t, c)
	}
	var optedOut atomic.Bool
	c := counter(st, "2026-11-28")
	c.SetConsent(func() bool { return !optedOut.Load() })
	var sent []string
	err := c.Flush(t.Context(), funcSender(func(p Payload) error {
		sent = append(sent, p.Day)
		optedOut.Store(true) // the user opts out in another terminal during the first send
		return nil
	}))
	if err != nil || len(sent) != 1 {
		t.Fatalf("sent %v (err %v), want exactly one day", sent, err)
	}
}

// signalStore tells a test when a save has started waiting for the lock.
type signalStore struct {
	*FileStore
	entered chan struct{}
	once    sync.Once
}

func (s *signalStore) UpdateWithin(w time.Duration, fn func(*Data)) error {
	s.once.Do(func() { close(s.entered) })
	return s.FileStore.UpdateWithin(w, fn)
}

func TestStopIsFastWithTheLockHeldAndATickWaiting(t *testing.T) {
	fs := &signalStore{FileStore: fileStore(t), entered: make(chan struct{})}
	c := counter(fs, "2026-11-27")
	unlock, err := fsutil.Lock(fs.Path() + ".lock") // another instance holds it
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	c.Screen("pipelines")
	stop := c.Run(time.Millisecond)
	<-fs.entered // a periodic save is now waiting for the lock
	start := time.Now()
	stop()
	if d := time.Since(start); d >= time.Second {
		t.Fatalf("stop took %v with the lock held", d)
	}
}

func TestClearGoesThroughTheLockWhenOnlyTheLockExists(t *testing.T) {
	fs := fileStore(t)
	if err := os.MkdirAll(filepath.Dir(fs.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fs.Path()+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	unlock, err := fsutil.Lock(fs.Path() + ".lock") // another instance is about to write its first counts
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = fs.Clear()
	}()
	select {
	case <-done:
		t.Fatal("Clear did not wait for the lock holder")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	<-done
}

func TestStateOfAnythingButOnIsOff(t *testing.T) {
	cases := map[string]State{"": StateUnset, "on": StateOn, "off": StateOff, "OFF": StateOff, "no": StateOff, "false": StateOff, "ON": StateOff, " ": StateOff}
	for in, want := range cases {
		cfg := config.Config{Telemetry: in}
		if got := StateOf(cfg); got != want {
			t.Errorf("StateOf(%q) = %q, want %q", in, got, want)
		}
		if want != StateOn && Enabled(cfg, func(string) string { return "" }, false) {
			t.Errorf("%q enables telemetry", in)
		}
	}
}

// idBox is a settable install id, the way a reset replaces the file.
type idBox struct{ v atomic.Value }

func newIDBox(id string) *idBox { b := &idBox{}; b.v.Store(id); return b }
func (b *idBox) get() string    { s, _ := b.v.Load().(string); return s }

func TestPersistDropsCountsGatheredBeforeAReset(t *testing.T) {
	st := &memStore{}
	dir := t.TempDir()
	c := counter(st, "2026-11-27")
	c.Screen("pipelines")
	if _, err := Reset(st, dir); err != nil { // telemetry reset in another terminal
		t.Fatal(err)
	}
	mustPersist(t, c)
	if len(st.data.Days) != 0 {
		t.Fatalf("old counts were saved after the reset: %+v", st.data.Days)
	}
	c.Screen("pipelines") // counted after the reset: kept
	mustPersist(t, c)
	if len(st.data.Days) != 1 {
		t.Fatal("counts after the reset were lost")
	}
}

func TestFlushStopsWhenTheIDIsReset(t *testing.T) {
	st := &memStore{}
	for _, day := range []string{"2026-11-20", "2026-11-21", "2026-11-22"} {
		c := counter(st, day)
		c.Screen("pipelines")
		mustPersist(t, c)
	}
	id := newIDBox(testID)
	c := counter(st, "2026-11-28")
	c.SetIDPeek(id.get)
	var sent int
	err := c.Flush(t.Context(), funcSender(func(Payload) error {
		sent++
		id.v.Store("4f1c9a2e-7b4d-4e21-9c0a-5d8e1f6a2b71")
		return nil
	}))
	if err != nil || sent != 1 {
		t.Fatalf("sent %d (err %v), want 1: the old id must not keep sending", sent, err)
	}
}

func TestPendingUsesTheFlushFilter(t *testing.T) {
	st := &memStore{}
	days := map[string]*Counts{"2024-01-01": {Screens: map[string]int{"a": 1}}, "2026-12-30": {Screens: map[string]int{"a": 1}}}
	for d := 1; d <= 9; d++ {
		days[fmt.Sprintf("2026-11-%02d", d)] = &Counts{Screens: map[string]int{"a": 1}}
	}
	c := counter(st, "2026-11-28")
	st.data = Data{Gen: st.data.Gen, Days: days}
	got := c.Pending()
	if len(got) != maxDaysPerStart || got[0].Day != "2026-11-01" || got[len(got)-1].Day != "2026-11-07" {
		t.Fatalf("pending %d days %v..%v, want the 7 oldest valid days", len(got), got[0].Day, got[len(got)-1].Day)
	}
}
