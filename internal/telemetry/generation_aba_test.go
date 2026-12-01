package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// oldBinary rewrites the state file the way a glabby without generations does
// when it saves: the same days, no gen.
func (r *rig) oldBinary() {
	r.t.Helper()
	m := map[string]json.RawMessage{"days": json.RawMessage(`{}`)}
	if raw, err := os.ReadFile(r.store.Path()); err == nil {
		if err := json.Unmarshal(raw, &m); err != nil {
			r.t.Fatal(err)
		}
	}
	delete(m, "gen")
	raw, err := json.Marshal(m)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.store.Path(), raw, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// finish checks the machine ends up sending only what is counted afterwards.
func (r *rig) finish(a *Counter) {
	r.t.Helper()
	a.Screen("new")
	r.persist(a)
	r.flush(a, "2026-11-28")
	r.wantWire("2026-11-27 new=1")
}

func TestOldBinaryStripAfterResetDropsEarlierCounts(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("old")
	r.reset()
	r.oldBinary()
	r.persist(a)
	if len(r.stored()) != 0 {
		t.Fatalf("counts from before the reset were saved: %+v", r.stored())
	}
	r.finish(a)
}

func TestTwoOldBinaryStripsNeverAdoptGenerationZero(t *testing.T) {
	r := newRig(t)
	a := r.start()
	r.reset()
	r.oldBinary()
	a.Screen("oa")
	r.persist(a) // must not adopt generation 0
	a.Screen("ob")
	r.reset()
	r.oldBinary()
	r.persist(a)
	if len(r.stored()) != 0 {
		t.Fatalf("counts from before the second reset were saved: %+v", r.stored())
	}
	r.finish(a)
}

func TestOldBinaryStripAfterOffAndOnDropsCounts(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("ca")
	r.persist(a)
	a.Screen("ca")
	r.choose(false)
	a.Screen("whileoff")
	r.choose(true)
	r.oldBinary()
	r.persist(a)
	if len(r.stored()) != 0 {
		t.Fatalf("counts from before the cycle were saved: %+v", r.stored())
	}
	r.finish(a)
}

func TestDeletedStateFileAfterResetDropsEarlierCounts(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("old")
	r.reset()
	if err := os.Remove(r.store.Path()); err != nil {
		t.Fatal(err)
	}
	r.persist(a)
	if len(r.stored()) != 0 {
		t.Fatalf("counts from before the reset were saved: %+v", r.stored())
	}
	r.finish(a)
}

func TestWipedStateDirectoryAfterResetDropsEarlierCounts(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("old")
	r.reset()
	if err := os.RemoveAll(r.dir); err != nil {
		t.Fatal(err)
	}
	r.persist(a)
	if len(r.stored()) != 0 {
		t.Fatalf("counts from before the reset were saved: %+v", r.stored())
	}
	r.finish(a)
}

// A counter that never read a generation holds 0, which matches nothing.
func TestBatchTaggedZeroNeverMerges(t *testing.T) {
	r := newRig(t)
	if err := r.store.Bump(nil); err != nil {
		t.Fatal(err)
	}
	a := New(r.store, yes, r.now) // no SyncGeneration: generation 0
	a.SetMeta(testMeta())
	a.Screen("x")
	r.persist(a)
	if len(r.stored()) != 0 {
		t.Fatalf("a batch tagged 0 was merged: %+v", r.stored())
	}
}

func TestFlushNeverSendsFromAFileWithoutAGeneration(t *testing.T) {
	r := newRig(t)
	raw := `{"days":{"2026-11-26":{"screens":{"pipelines":2}}}}`
	if err := os.WriteFile(r.store.Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	a := New(r.store, yes, r.now) // generation 0 as well
	a.SetMeta(testMeta())
	called := false
	a.SetIDSource(func() (string, error) { called = true; return InstallID(r.dir) })
	r.flush(a, "2026-11-28")
	r.wantWire()
	if called || len(r.stored()) != 1 {
		t.Fatalf("flush touched a file without a generation (id asked: %v)", called)
	}
}

func TestUpdateReplacesAFileWithoutAGeneration(t *testing.T) {
	r := newRig(t)
	raw := `{"days":{"2026-11-26":{"screens":{"pipelines":2}}}}`
	if err := os.WriteFile(r.store.Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	var seen Data
	if err := r.store.Update(func(d *Data) { seen = *d }); err != nil {
		t.Fatal(err)
	}
	if seen.Gen == 0 || len(seen.Days) != 0 {
		t.Fatalf("fn saw %+v, want a fresh generation and no days", seen)
	}
}

func TestDecodeRejectsTheUnknownGeneration(t *testing.T) {
	if _, err := decode([]byte(`{"gen":18446744073709551615,"days":{}}`)); err == nil {
		t.Fatal("the reserved unknown generation was accepted from a file")
	}
}

// An enabled counter finds no generation (hand-written "on", an old file, a
// wiped directory) and creates one, so its first counts are kept.
func TestSyncGenerationCreatesOneWhenEnabled(t *testing.T) {
	for _, tc := range []struct{ name, content string }{
		{"missing", ""}, {"old file", `{"days":{}}`}, {"corrupt", "{{"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			if tc.content != "" {
				if err := os.WriteFile(r.store.Path(), []byte(tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			a := r.start()
			if g := a.genOf(); g == 0 || g == genUnknown {
				t.Fatalf("generation %d after sync", g)
			}
			r.finish(a)
		})
	}
}

func TestSyncGenerationCreatesNothingWhileOff(t *testing.T) {
	r := newRig(t)
	r.cfgOn.Store(false)
	c := r.start() // off: start does not sync
	c.Screen("x")
	r.persist(c)
	if _, err := os.Stat(filepath.Dir(r.store.Path()) + "/telemetry.json"); !os.IsNotExist(err) {
		t.Fatal("an off counter created state")
	}
}

// The choice is read again after the generation: off and half of on in
// another terminal must not let off-counts through.
func TestSyncGenerationReReadsTheChoice(t *testing.T) {
	r := newRig(t)
	c := New(r.store, yes, r.now)
	c.SetConsent(func() bool { return false }) // the config says off by now
	c.SyncGeneration()
	if c.IsEnabled() {
		t.Fatal("the counter stayed on although the choice is off")
	}
	c.Screen("x")
	if len(c.delta.Days) != 0 {
		t.Fatal("counted while off")
	}
}

func TestSetEnabledTrueChecksTheChoiceFirst(t *testing.T) {
	r := newRig(t)
	c := New(r.store, func() bool { return false }, r.now)
	c.SetConsent(func() bool { return false })
	if err := c.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if c.IsEnabled() {
		t.Fatal("SetEnabled(true) turned on against the persisted choice")
	}
}

type countingClient struct{ calls int }

func (c *countingClient) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls++
	return nil, errors.New("no network in tests")
}

// idleSender is the sender of an empty endpoint with a client that fails.
func idleSender(rt *countingClient) Sender { return HTTPSender("", &http.Client{Transport: rt}) }

func TestFlushWithoutAnEndpointKeepsEverything(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("old")
	r.persist(a)
	asked := false
	a.SetIDSource(func() (string, error) { asked = true; return InstallID(r.dir) })
	rt := &countingClient{}
	s := HTTPSender("", &http.Client{Transport: rt})
	r.setDay("2026-11-28")
	if err := a.Flush(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if asked || rt.calls != 0 {
		t.Fatalf("id asked %v, network calls %d", asked, rt.calls)
	}
	if _, ok := ReadInstallID(r.dir); ok {
		t.Fatal("an install id was created although nothing can be sent")
	}
	if len(r.stored()) != 1 {
		t.Fatalf("counts were deleted: %+v", r.stored())
	}
}
