// Package celebrate synthesises short melodies and plays them with the system player.
//
// The melodies are kept as notes in code (royalty-free: Handel, 1741, and a
// traditional carol) and rendered as an 8-bit square wave; no recorded file
// is shipped and nothing from a server ever reaches the player.
package celebrate

import (
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	sampleRate  = 22050
	amplitude   = 0.12 // fraction of full scale
	gate        = 0.8  // share of a note that sounds; the rest is a gap
	release     = 5 * time.Millisecond
	silence     = 128 // 8-bit unsigned PCM zero level
	headerSize  = 44
	a4Frequency = 440.0
)

// step is one note (or rest) of a melody.
type step struct {
	name  string // "D5", "C#5" or "r" for a rest
	beats float64
}

// Melody is a sequence of notes at a tempo.
type Melody struct {
	steps []step
	bpm   float64
}

// Hallelujah is the opening of Handel's Hallelujah chorus (1741), 108 bpm.
func Hallelujah() Melody {
	return Melody{bpm: 108, steps: []step{
		{"D5", 1.5},
		{"A4", .5},
		{"B4", .5},
		{"A4", 1},
		{"r", .5},
		{"D5", 1.5},
		{"A4", .5},
		{"B4", .5},
		{"A4", 1},
		{"r", .5},
		{"D5", .25},
		{"D5", .25},
		{"D5", .5},
		{"A4", .5},
		{"r", .25},
		{"D5", .25},
		{"D5", .25},
		{"D5", .5},
		{"A4", .5},
		{"r", .25},
		{"D5", 1.5},
		{"C#5", .5},
		{"D5", 2},
	}}
}

// Christmas is "We Wish You a Merry Christmas" (traditional), 168 bpm.
func Christmas() Melody {
	return Melody{bpm: 168, steps: []step{
		{"D4", 1},
		{"G4", 1},
		{"G4", .5},
		{"A4", .5},
		{"G4", .5},
		{"F#4", .5},
		{"E4", 1},
		{"E4", 1},
		{"E4", 1},
		{"A4", 1},
		{"A4", .5},
		{"B4", .5},
		{"A4", .5},
		{"G4", .5},
		{"F#4", 1},
		{"D4", 1},
		{"D4", 1},
		{"B4", 1},
		{"B4", .5},
		{"C5", .5},
		{"B4", .5},
		{"A4", .5},
		{"G4", 1},
		{"E4", 1},
		{"D4", .5},
		{"D4", .5},
		{"E4", 1},
		{"A4", 1},
		{"F#4", 1},
		{"G4", 2},
	}}
}

// samples is the length of a step in samples.
func (m Melody) samples(s step) int {
	return int(math.Round(s.beats * 60 / m.bpm * sampleRate))
}

// Duration is the playing time of the melody.
func (m Melody) Duration() time.Duration {
	n := 0
	for _, s := range m.steps {
		n += m.samples(s)
	}
	return time.Duration(n) * time.Second / sampleRate
}

var semitones = map[byte]int{'C': -9, 'D': -7, 'E': -5, 'F': -4, 'G': -2, 'A': 0, 'B': 2}

// frequency returns the equal-tempered pitch (A4 = 440 Hz); ok is false for
// a rest or a name that is not a note.
func frequency(name string) (hz float64, ok bool) {
	if len(name) < 2 {
		return 0, false
	}
	off, found := semitones[name[0]]
	if !found {
		return 0, false
	}
	rest := name[1:]
	if strings.HasPrefix(rest, "#") {
		off++
		rest = rest[1:]
	}
	oct, err := strconv.Atoi(rest)
	if err != nil {
		return 0, false
	}
	off += (oct - 4) * 12
	return a4Frequency * math.Pow(2, float64(off)/12), true
}

// WAV renders the melody as PCM 8-bit unsigned mono at 22050 Hz.
func (m Melody) WAV() []byte {
	total := 0
	for _, s := range m.steps {
		total += m.samples(s)
	}
	odd := total % 2 // a RIFF chunk has an even length: one more silent sample
	total += odd
	out := make([]byte, headerSize, headerSize+total)
	copy(out, "RIFF")
	binary.LittleEndian.PutUint32(out[4:], uint32(36+total))
	copy(out[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(out[16:], 16)
	binary.LittleEndian.PutUint16(out[20:], 1) // PCM
	binary.LittleEndian.PutUint16(out[22:], 1) // mono
	binary.LittleEndian.PutUint32(out[24:], sampleRate)
	binary.LittleEndian.PutUint32(out[28:], sampleRate) // bytes per second
	binary.LittleEndian.PutUint16(out[32:], 1)          // block align
	binary.LittleEndian.PutUint16(out[34:], 8)          // bits per sample
	copy(out[36:], "data")
	binary.LittleEndian.PutUint32(out[40:], uint32(total))
	for _, s := range m.steps {
		out = appendStep(out, s.name, m.samples(s))
	}
	if odd == 1 {
		out = append(out, silence)
	}
	return out
}

// appendStep appends n samples: the gated square wave with a short linear
// release, then silence for the rest of the step.
func appendStep(out []byte, name string, n int) []byte {
	hz, ok := frequency(name)
	sounding := 0
	if ok {
		sounding = int(float64(n) * gate)
	}
	rel := int(release * sampleRate / time.Second)
	rel = min(rel, sounding/2)
	peak := math.Round(amplitude * 127)
	for i := range n {
		if i >= sounding {
			out = append(out, silence)
			continue
		}
		level := peak
		if left := sounding - i; rel > 0 && left <= rel {
			level = math.Round(peak * float64(left) / float64(rel))
		}
		if math.Mod(float64(i)*hz/sampleRate, 1) >= 0.5 {
			level = -level
		}
		out = append(out, byte(silence+int(level))) //nolint:gosec // |level| <= 15, so the sum fits a byte
	}
	return out
}
