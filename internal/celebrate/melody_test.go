package celebrate

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func TestMelodyDurations(t *testing.T) {
	cases := []struct {
		name string
		m    Melody
		want time.Duration
	}{
		{"hallelujah", Hallelujah(), 8611 * time.Millisecond},
		{"christmas", Christmas(), 8571 * time.Millisecond},
	}
	for _, c := range cases {
		got := c.m.Duration()
		if d := got - c.want; d < -2*time.Millisecond || d > 2*time.Millisecond {
			t.Errorf("%s duration = %v, want about %v", c.name, got, c.want)
		}
		if got > MaxDuration {
			t.Errorf("%s is longer than %v", c.name, MaxDuration)
		}
	}
}

func TestMelodyWAVHeader(t *testing.T) {
	m := Hallelujah()
	w := m.WAV()
	data := len(w) - headerSize
	if string(w[:4]) != "RIFF" || string(w[8:16]) != "WAVEfmt " || string(w[36:40]) != "data" {
		t.Fatalf("bad chunk ids: %q", w[:44])
	}
	le := binary.LittleEndian
	got := []uint32{le.Uint32(w[4:]), le.Uint32(w[16:]), le.Uint32(w[24:]), le.Uint32(w[28:]), le.Uint32(w[40:])}
	want := []uint32{uint32(36 + data), 16, sampleRate, sampleRate, uint32(data)} //nolint:gosec // a few hundred KB
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("header field %d = %d, want %d", i, got[i], want[i])
		}
	}
	if le.Uint16(w[20:]) != 1 || le.Uint16(w[22:]) != 1 || le.Uint16(w[32:]) != 1 || le.Uint16(w[34:]) != 8 {
		t.Errorf("format is not PCM mono 8-bit: %v", w[20:36])
	}
	if d := time.Duration(data)*time.Second/sampleRate - m.Duration(); d < 0 || d > time.Second/sampleRate+1 {
		t.Errorf("data length %d does not match Duration %v", data, m.Duration())
	}
}

func TestMelodyWAVPeak(t *testing.T) {
	for _, m := range []Melody{Hallelujah(), Christmas()} {
		peak := 0
		for _, b := range m.WAV()[headerSize:] {
			peak = max(peak, abs(int(b)-silence))
		}
		if peak != 15 { // 12 % of 127, rounded
			t.Errorf("peak = %d, want 15", peak)
		}
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func TestMelodyRestsAreSilent(t *testing.T) {
	m := Hallelujah()
	data := m.WAV()[headerSize:]
	pos, rests := 0, 0
	for _, s := range m.steps {
		n := m.samples(s)
		seg := data[pos : pos+n]
		pos += n
		from := 0
		if s.name != "r" {
			from = int(float64(n) * gate) // the gap after the gate is silent too
		} else {
			rests++
		}
		for i, b := range seg[from:] {
			if b != silence {
				t.Fatalf("step %s: sample %d = %d, want silence", s.name, from+i, b)
			}
		}
	}
	if rests != 4 {
		t.Fatalf("checked %d rests, want 4", rests)
	}
}

func TestMelodyFirstNoteFrequency(t *testing.T) {
	cases := []struct {
		m    Melody
		hz   float64
		name string
	}{
		{Hallelujah(), 587.33, "D5"},
		{Christmas(), 293.66, "D4"},
	}
	for _, c := range cases {
		const window = sampleRate / 10 // 0.1 s, inside the first note
		data := c.m.WAV()[headerSize : headerSize+window]
		crossings := 0
		for i := 1; i < len(data); i++ {
			if (data[i-1] > silence) != (data[i] > silence) {
				crossings++
			}
		}
		got := float64(crossings) / 2 / 0.1
		if got < c.hz*0.98 || got > c.hz*1.02 {
			t.Errorf("%s: measured %.1f Hz, want about %.1f", c.name, got, c.hz)
		}
	}
}

func TestMelodiesDiffer(t *testing.T) {
	if bytes.Equal(Hallelujah().WAV(), Christmas().WAV()) {
		t.Fatal("the two melodies render identically")
	}
}

func TestMelodyDataIsEven(t *testing.T) {
	for _, beats := range []float64{1, 1 + 1.0/sampleRate} {
		m := Melody{bpm: 60, steps: []step{{"A4", beats}}}
		w := m.WAV()
		if n := len(w) - headerSize; n%2 != 0 || binary.LittleEndian.Uint32(w[40:]) != uint32(n) { //nolint:gosec // small
			t.Errorf("%v beats: %d data bytes", beats, n)
		}
	}
}

func TestMelodyNotesRelease(t *testing.T) {
	m := Melody{bpm: 60, steps: []step{{"A4", 1}}}
	data := m.WAV()[headerSize:]
	last := abs(int(data[int(float64(m.samples(m.steps[0]))*gate)-1]) - silence)
	if last >= 5 {
		t.Errorf("last sounding sample is %d of 15, want a release", last)
	}
}
