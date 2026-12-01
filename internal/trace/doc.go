// Package trace parses GitLab job traces (ANSI text with section markers)
// incrementally: Append costs time proportional to the chunk, never to the
// whole log.
//
// Runner 19.x prefixes every physical line with
// "<RFC3339Nano>Z <2 hex><O|E><' '|'+'>"; the prefix is stripped, and a '+'
// means the record continues the previous line, so the previous newline is
// not a line break. Because a committed Line is never rewritten, the last
// line stays open until the next record's prefix shows whether it continues.
package trace

import (
	"bytes"
	"math"
	"strconv"
	"strings"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// MaxBytes is the default cap on total bytes appended to a Doc.
const MaxBytes int64 = 256 << 20

// MaxLines is the default cap on lines held by a Doc; it bounds memory against
// logs made of newlines, where each byte becomes a Line.
const MaxLines = 1 << 20

// maxPending bounds an unterminated line; longer ones are flushed as lines so
// binary or newline-free logs cannot make Lines() or memory grow quadratically.
const maxPending = 64 << 10

// MaxSectionDepth caps the open-section stack. A section_start beyond it is
// shown as a plain text line, so a hostile log of unclosed sections cannot make
// per-line work grow with the nesting depth.
const MaxSectionDepth = 256

const clearEOL = "\x1b[0K"

// Line is one display line of a trace.
type Line struct {
	Text      string        // ANSI colours kept, section markers stripped, last \r segment only
	Section   string        // innermost section name, "" outside sections
	Depth     int           // open sections around the line; a header sits at its parent's depth
	Header    bool          // first line of a section
	Duration  time.Duration // header lines: end-start once the section has ended
	Collapsed bool          // header lines: [collapsed=true]
	Time      time.Time     // timestamp of the line's first record; zero for logs without prefixes
}

type openSection struct {
	name  string
	start int64
	line  int // index of the header line
}

type marker struct {
	start     bool
	ts        int64
	name      string
	collapsed bool
}

// Doc is an incrementally parsed trace.
type Doc struct {
	lines     []Line
	stack     []openSection
	bytes     int64
	maxBytes  int64 // 0 means MaxBytes
	truncated bool
	stored    int64 // bytes of line text committed so far (after UTF-8 repair)
	maxLines  int   // 0 means MaxLines
	// parsed counts input bytes handed to the line parser; fresh is the part
	// of the open line fed since it was last parsed.
	parsed int64
	fresh  int
	// scans counts stack entries examined by end; tests bound it by the depth cap.
	scans int64

	// buf is the open logical line: content of every record seen so far that
	// belongs to it. It is committed once a later record starts a new line.
	buf     []byte
	hasBuf  bool
	bufTime time.Time
	// bufStream is the "<hex hex><O|E>" of the open line's first record;
	// bufPlain marks a line without a prefix, which ends at its newline.
	bufStream [3]byte
	bufPlain  bool
	// atStart: the next byte begins a physical line; pre holds its undecided
	// leading bytes while they still could form a timestamp prefix.
	atStart bool
	started bool
	pre     []byte

	pendLine  Line // cached rendering of buf
	pendShown bool // pendLine should be shown
	pendValid bool // cache is current for buf and stack
}

// Bytes is the number of trace bytes appended so far.
func (d *Doc) Bytes() int64 { return d.bytes }

// SetMaxBytes overrides the total byte cap for this document; n <= 0 restores MaxBytes.
func (d *Doc) SetMaxBytes(n int64) {
	if n <= 0 {
		d.maxBytes = 0
		return
	}
	d.maxBytes = n
}

// Truncated reports whether the document reached its byte or line cap.
func (d *Doc) Truncated() bool { return d.truncated }

// SetMaxLines overrides the line cap for this document; n <= 0 restores MaxLines.
func (d *Doc) SetMaxLines(n int) { d.maxLines = max(n, 0) }

func (d *Doc) lineLimit() int {
	if d.maxLines > 0 {
		return d.maxLines
	}
	return MaxLines
}

// Stop marks the document truncated without more input, for a source that
// cannot deliver the rest of the log. The open line is committed first, so the
// last line stays. Later Append calls are ignored.
func (d *Doc) Stop() {
	d.Close()
	d.stop()
}

// stop marks the document truncated and releases the open line buffers.
func (d *Doc) stop() {
	d.truncated = true
	d.buf, d.pre = nil, nil
	d.hasBuf, d.pendValid = false, false
}

func (d *Doc) limit() int64 {
	if d.maxBytes > 0 {
		return d.maxBytes
	}
	return MaxBytes
}

// Parsed is the cumulative number of input bytes the parser has processed,
// including re-parses of the open line. It exists so callers can verify that
// Append costs time proportional to the chunk.
func (d *Doc) Parsed() int64 { return d.parsed }

// Append feeds the next chunk of the trace, stopping once the byte cap is
// reached. Cost is proportional to the chunk; the open line is only
// re-rendered by Lines().
func (d *Doc) Append(chunk []byte) {
	if d.truncated {
		return
	}
	limit := d.limit()
	if d.bytes >= limit {
		d.truncated = true
		d.Close()
		return
	}
	if len(chunk) == 0 {
		return
	}
	hitCap := false
	if avail := limit - d.bytes; int64(len(chunk)) >= avail {
		chunk = chunk[:avail]
		hitCap = true
	}
	d.ingest(chunk)
	if hitCap {
		d.Close()
		d.stop()
	}
}

func (d *Doc) ingest(chunk []byte) {
	if !d.started {
		d.started, d.atStart = true, true
	}
	d.bytes += int64(len(chunk))
	for len(chunk) > 0 && !d.truncated {
		if d.atStart {
			d.pre = append(d.pre, chunk[0])
			chunk = chunk[1:]
			st, stream, cont, ts := matchPrefix(d.pre)
			switch st {
			case prefixMore:
			case prefixNone:
				d.atStart = false
				d.startRecord(false, false, [3]byte{}, time.Time{})
				var rb [48]byte // pre is short: a prefix is under 40 bytes
				replay := append(rb[:0], d.pre...)
				d.pre = d.pre[:0]
				d.feed(replay) // may end in '\n', which re-arms atStart
			default:
				d.atStart = false
				d.startRecord(true, cont, stream, ts)
				d.pre = d.pre[:0]
			}
			continue
		}
		i := bytes.IndexByte(chunk, '\n')
		if i < 0 {
			d.feed(chunk)
			break
		}
		d.feed(chunk[:i+1])
		chunk = chunk[i+1:]
	}
}

// feed appends record content; a trailing '\n' ends the physical line.
func (d *Doc) feed(b []byte) {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
		d.atStart = true
		defer d.endPlain()
	}
	if len(b) == 0 {
		return
	}
	if !d.hasBuf { // the log goes on after Close took an unfinished line
		d.buf = d.buf[:0]
		d.hasBuf, d.bufPlain, d.bufTime = true, true, time.Time{}
	}
	d.pendValid = false
	d.parsed += int64(len(b))
	d.fresh += len(b)
	for len(b) > maxPending-len(d.buf) {
		room := maxPending - len(d.buf)
		d.appendBuf(b[:room])
		b = b[room:]
		d.commitBytes(d.buf)
		if d.truncated {
			return
		}
		d.buf = d.buf[:0]
	}
	d.appendBuf(b)
}

// appendBuf appends to the open line, never growing its capacity past
// maxPending (the caller keeps len(buf)+len(b) <= maxPending).
func (d *Doc) appendBuf(b []byte) {
	if need := len(d.buf) + len(b); need > cap(d.buf) {
		nb := make([]byte, len(d.buf), min(max(2*cap(d.buf), need), maxPending))
		copy(nb, d.buf)
		d.buf = nb
	}
	d.buf = append(d.buf, b...)
}

// endPlain commits an unprefixed open line at its newline, exactly like the
// old format: only prefixed lines can be continued by a following record.
func (d *Doc) endPlain() {
	if d.hasBuf && d.bufPlain {
		d.Close()
	}
}

// Close commits the open line. Call it when the trace is complete so a final
// section_end takes effect; it is idempotent.
func (d *Doc) Close() {
	if len(d.pre) > 0 && d.atStart && !d.truncated { // the log ends inside what could have been a prefix
		d.atStart = false
		d.startRecord(false, false, [3]byte{}, time.Time{})
		rest := d.pre
		d.pre = nil
		d.feed(rest)
	}
	if !d.hasBuf {
		return
	}
	d.commitBytes(d.buf)
	d.buf = d.buf[:0]
	d.hasBuf = false
}

// startRecord handles a decided physical-line start. A '+' record extends the
// open line only when it comes from the same stream (id and type); anything
// else commits the open line and opens a new one, so output is never lost.
func (d *Doc) startRecord(prefixed, cont bool, stream [3]byte, ts time.Time) {
	if prefixed && cont && d.hasBuf && !d.bufPlain && d.bufStream == stream {
		return
	}
	if d.hasBuf {
		d.commitBytes(d.buf)
		if d.truncated {
			return
		}
	}
	d.buf = d.buf[:0]
	d.hasBuf, d.bufTime = true, ts
	d.bufStream, d.bufPlain = stream, !prefixed
	d.pendValid = false
}

// Lines returns the parsed lines, including the open last line. The result
// must not be modified, and is only valid until the next Append: the open line
// occupies spare capacity of the internal slice, which the next Append may
// overwrite. Cost is O(1) amortised.
func (d *Doc) Lines() []Line {
	if !d.hasBuf {
		return d.lines
	}
	if !d.pendValid {
		d.render()
	}
	if !d.pendShown {
		return d.lines
	}
	if len(d.lines) == cap(d.lines) {
		d.lines = append(d.lines, Line{})[:len(d.lines)]
	}
	return append(d.lines, d.pendLine)
}

// render caches the display form of the open line.
func (d *Doc) render() {
	if !d.hasBuf || d.pendValid {
		return
	}
	d.reparsed(len(d.buf))
	ms, text := parseLine(d.buf)
	d.pendValid = true
	d.pendShown = true
	d.pendLine = Line{}
	depths, last := d.plan(ms)
	if last >= 0 {
		d.pendLine = Line{Text: text, Section: ms[last].name, Depth: depths[last], Header: true, Collapsed: ms[last].collapsed, Time: d.bufTime}
		if !endAfter(ms, last) {
			return
		}
	}
	if text == "" && len(ms) > 0 {
		d.pendShown = false
		return
	}
	d.pendLine = d.current()
	d.pendLine.Text = text
	d.pendLine.Time = d.bufTime
}

func (d *Doc) current() Line {
	if n := len(d.stack); n > 0 {
		return Line{Section: d.stack[n-1].name, Depth: n}
	}
	return Line{}
}

// reparsed accounts for parsing n bytes of the open line again: bytes fed
// since the last parse were already counted on ingest.
func (d *Doc) reparsed(n int) {
	c := min(d.fresh, n)
	d.parsed += int64(n - c)
	d.fresh -= c
}

// commitBytes commits raw as lines stamped with the open line's time.
func (d *Doc) commitBytes(raw []byte) {
	if !d.pendValid { // otherwise the render cache already counted these bytes
		d.reparsed(len(raw))
	}
	n := len(d.lines)
	d.commit(raw)
	for i := n; i < len(d.lines); i++ {
		d.lines[i].Time = d.bufTime
		d.stored += int64(len(d.lines[i].Text))
	}
	d.pendValid = false
	if d.stored >= d.limit() || len(d.lines) >= d.lineLimit() {
		d.stop()
	}
}

// commit applies one complete line (without its newline).
func (d *Doc) commit(raw []byte) {
	ms, text := parseLine(raw)
	depths, last := d.plan(ms)
	if last < 0 {
		// Text precedes any end marker on the line, so it belongs inside the section.
		if text != "" || len(ms) == 0 {
			l := d.current()
			l.Text = text
			d.lines = append(d.lines, l)
		}
		for _, m := range ms {
			if !m.start {
				d.end(m)
			}
		}
		return
	}
	for i, m := range ms {
		switch {
		case !m.start:
			d.end(m)
		case depths[i] >= 0:
			d.lines = append(d.lines, Line{Section: m.name, Depth: len(d.stack), Header: true, Collapsed: m.collapsed})
			d.stack = append(d.stack, openSection{name: m.name, start: m.ts, line: len(d.lines) - 1})
			if i == last {
				d.lines[len(d.lines)-1].Text = text // the last opened header carries the text
			}
		}
	}
}

// endAfter reports whether an end marker follows ms[i].
func endAfter(ms []marker, i int) bool {
	for _, m := range ms[i+1:] {
		if !m.start {
			return true
		}
	}
	return false
}

// plan simulates ms over the open stack. depths[i] is the depth at which start
// marker i opens a section, or -1 when it is an end marker or exceeds
// MaxSectionDepth (it then stays plain text). last is the index of the last
// start that opens, -1 if none.
func (d *Doc) plan(ms []marker) (depths []int, last int) {
	last = -1
	if len(ms) == 0 {
		return nil, last
	}
	depths = make([]int, len(ms))
	names := make([]string, len(d.stack), len(d.stack)+len(ms))
	for i, o := range d.stack {
		names[i] = o.name
	}
	for i, m := range ms {
		depths[i] = -1
		if m.start {
			if len(names) < MaxSectionDepth {
				depths[i], last = len(names), i
				names = append(names, m.name)
			}
			continue
		}
		for j := len(names) - 1; j >= 0; j-- { // bounded by MaxSectionDepth
			if names[j] == m.name {
				names = names[:j]
				break
			}
		}
	}
	return depths, last
}

type prefixStatus int

const (
	prefixMore  prefixStatus = iota // b is a proper start of a prefix
	prefixNone                      // b cannot be a prefix
	prefixMatch                     // b[:n] is a complete prefix
)

const prefixHead = "dddd-dd-ddTdd:dd:dd." // 'd' stands for any digit

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHex(c byte) bool { return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

// prefixTail holds one byte matcher per byte after the fraction digits:
// "Z", " ", two hex digits of the stream id, the stream type and the continuation flag.
var prefixTail = [...]func(byte) bool{
	func(c byte) bool { return c == 'Z' },
	func(c byte) bool { return c == ' ' },
	isHex,
	isHex,
	func(c byte) bool { return c == 'O' || c == 'E' },
	func(c byte) bool { return c == ' ' || c == '+' },
}

// matchBytes reports prefixMatch when every byte of b satisfies its matcher,
// prefixMore when b ends first, and prefixNone on the first mismatch.
func matchBytes(b []byte, match func(i int, c byte) bool, n int) prefixStatus {
	for i := range n {
		if i >= len(b) {
			return prefixMore
		}
		if !match(i, b[i]) {
			return prefixNone
		}
	}
	return prefixMatch
}

// matchPrefix strictly matches
// YYYY-MM-DDTHH:MM:SS.f{1,9}Z <hex><hex>(O|E)( |+) at the start of b.
func matchPrefix(b []byte) (st prefixStatus, stream [3]byte, cont bool, ts time.Time) {
	if st := matchBytes(b, func(i int, c byte) bool {
		if prefixHead[i] == 'd' {
			return isDigit(c)
		}
		return c == prefixHead[i]
	}, len(prefixHead)); st != prefixMatch {
		return st, stream, false, ts
	}
	i := len(prefixHead)
	for i < len(b) && i < len(prefixHead)+9 && isDigit(b[i]) {
		i++
	}
	if i == len(prefixHead) && i < len(b) { // needs at least one fraction digit
		return prefixNone, stream, false, ts
	}
	zEnd := i
	if st := matchBytes(b[i:], func(k int, c byte) bool { return prefixTail[k](c) }, len(prefixTail)); st != prefixMatch {
		return st, stream, false, ts
	}
	i += len(prefixTail)
	ts, err := time.Parse(time.RFC3339Nano, string(b[:zEnd+1]))
	if err != nil {
		return prefixNone, stream, false, time.Time{}
	}
	copy(stream[:], b[zEnd+2:zEnd+5])
	return prefixMatch, stream, b[i-1] == '+', ts.UTC()
}

// end closes the innermost open section called m.name (and any children left
// open above it); unknown names are ignored.
func (d *Doc) end(m marker) {
	for i := len(d.stack) - 1; i >= 0; i-- {
		d.scans++
		if d.stack[i].name != m.name {
			continue
		}
		if dur := m.ts - d.stack[i].start; m.ts > d.stack[i].start && dur > 0 && dur <= int64(math.MaxInt64/time.Second) {
			d.lines[d.stack[i].line].Duration = time.Duration(dur) * time.Second
		}
		d.stack = d.stack[:i]
		return
	}
}

// nextMarker finds the next section marker in s: the index of the clearEOL
// that introduces it (or of the keyword at the start of s) and of the keyword.
func nextMarker(s string) (lead, kw int, start bool, ok bool) {
	for pos := 0; pos < len(s); {
		i := strings.Index(s[pos:], "section_")
		if i < 0 {
			return 0, 0, false, false
		}
		i += pos
		rest := s[i:]
		isStart, isEnd := strings.HasPrefix(rest, "section_start:"), strings.HasPrefix(rest, "section_end:")
		if (isStart || isEnd) && (i == 0 || strings.HasSuffix(s[:i], clearEOL)) {
			lead = i
			if i > 0 {
				lead = i - len(clearEOL)
			}
			return lead, i, isStart, true
		}
		pos = i + len("section_")
	}
	return 0, 0, false, false
}

// parseLine extracts section markers (anywhere in the line) and the cleaned
// display text; text before a marker is kept as content.
func parseLine(raw []byte) ([]marker, string) {
	s := string(raw)
	var ms []marker
	var content strings.Builder
	for {
		lead, kw, start, ok := nextMarker(s)
		if !ok {
			content.WriteString(s)
			return ms, cleanText(content.String())
		}
		content.WriteString(s[:lead])
		s = s[kw:]
		if start {
			s = s[len("section_start:"):]
		} else {
			s = s[len("section_end:"):]
		}
		body := s
		if i := strings.IndexByte(s, '\r'); i >= 0 {
			body, s = s[:i], s[i+1:]
		} else {
			s = ""
		}
		ms = append(ms, parseMarker(start, body))
	}
}

func parseMarker(start bool, body string) marker {
	m := marker{start: start}
	ts, rest, _ := strings.Cut(body, ":")
	m.ts, _ = strconv.ParseInt(ts, 10, 64)
	name, opts, hasOpts := strings.Cut(rest, "[")
	m.name = textsafe.Text(name)
	if hasOpts {
		opts, _, _ = strings.Cut(opts, "]")
		for _, o := range strings.Split(opts, ",") {
			if strings.TrimSpace(o) == "collapsed=true" {
				m.collapsed = true
			}
		}
	}
	return m
}

func cleanText(s string) string {
	s = strings.TrimSuffix(s, "\r")
	if i := strings.LastIndexByte(s, '\r'); i >= 0 {
		s = s[i+1:]
	}
	s = strings.ReplaceAll(s, clearEOL, "")
	return strings.ToValidUTF8(s, "�")
}
