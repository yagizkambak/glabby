package trace

import (
	"bytes"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/sections.log")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDocSections(t *testing.T) {
	var d Doc
	d.Append(fixture(t))
	ls := d.Lines()
	want := []Line{
		{Text: "Running with gitlab-runner 17.0"},
		{Text: "\x1b[36;1mPreparing the \"docker\" executor\x1b[0;m", Section: "prepare_executor", Depth: 0, Header: true, Duration: 5 * time.Second, Collapsed: true},
		{Text: "Using Docker executor", Section: "prepare_executor", Depth: 1},
		{Text: "Pulling image", Section: "pull", Depth: 1, Header: true, Duration: 3 * time.Second},
		{Text: "pulling layer", Section: "pull", Depth: 2},
		{Text: "\x1b[32;1m$ make test\x1b[0;m", Section: "step_script", Header: true, Duration: 25 * time.Second},
		{Text: "ok  \tpkg\t0.1s", Section: "step_script", Depth: 1},
		{Text: "stray", Section: "step_script", Depth: 1},
		{Text: "after-unknown", Section: "step_script", Depth: 1},
		{Text: "Job succeeded"},
	}
	if !reflect.DeepEqual(ls, want) {
		for i, l := range ls {
			t.Logf("%d %+v", i, l)
		}
		t.Fatalf("lines mismatch (got %d, want %d)", len(ls), len(want))
	}
	if d.Bytes() != int64(len(fixture(t))) {
		t.Fatalf("bytes %d", d.Bytes())
	}
}

func tsFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/timestamped.log")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDocChunkBoundaries(t *testing.T) {
	for name, base := range map[string][]byte{"plain": fixture(t), "timestamped": tsFixture(t)} {
		t.Run(name, func(t *testing.T) { chunkBoundaries(t, base) })
	}
}

func chunkBoundaries(t *testing.T, base []byte) {
	data := append(base, append(bytes.Repeat([]byte("x"), 2*maxPending+5), '\n')...)
	data = append(data, append(bytes.Repeat([]byte("y"), maxPending), '\n')...)
	var ref Doc
	ref.Append(data)
	want := ref.Lines()
	feed := func(sizes func() int) []Line {
		var d Doc
		calls := 0
		for rest := data; len(rest) > 0; {
			n := min(sizes(), len(rest))
			d.Append(rest[:n])
			if calls++; calls%50 == 0 {
				_ = d.Lines() // mid-stream reads must not disturb state
			}
			rest = rest[n:]
		}
		return d.Lines()
	}
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // seeded for a reproducible test
	for name, f := range map[string]func() int{
		"1":      func() int { return 1 },
		"7":      func() int { return 7 },
		"random": func() int { return 1 + rng.Intn(40) },
	} {
		if got := feed(f); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s-byte chunks differ:\n got %+v\nwant %+v", name, got, want)
		}
	}
}

func TestDocPendingLine(t *testing.T) {
	var d Doc
	d.Append([]byte("one\ntw"))
	ls := d.Lines()
	if len(ls) != 2 || ls[1].Text != "tw" {
		t.Fatalf("%+v", ls)
	}
	d.Append([]byte("o\n"))
	ls = d.Lines()
	if len(ls) != 2 || ls[1].Text != "two" {
		t.Fatalf("%+v", ls)
	}
}

func TestDocCarriageReturn(t *testing.T) {
	var d Doc
	d.Append([]byte("progress 10%\rprogress 55%\rprogress 100%\nwin\r\nlast\r"))
	var got []string
	for _, l := range d.Lines() {
		got = append(got, l.Text)
	}
	want := []string{"progress 100%", "win", "last"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestDocInvalidUTF8(t *testing.T) {
	var d Doc
	d.Append([]byte("a\xffb\xc3\n\x00\x01binary\xfe\xfe\n"))
	ls := d.Lines()
	if ls[0].Text != "a\uFFFDb\uFFFD" || len(ls) != 2 {
		t.Fatalf("%q", ls[0].Text)
	}
}

func TestDocCollapsedOption(t *testing.T) {
	var d Doc
	d.Append([]byte("\x1b[0Ksection_start:5:a[collapsed=true]\r\x1b[0KA\n\x1b[0Ksection_start:5:b\r\x1b[0KB\n"))
	ls := d.Lines()
	if len(ls) != 2 || !ls[0].Collapsed || !ls[0].Header || ls[1].Collapsed || ls[1].Depth != 1 {
		t.Fatalf("%+v", ls)
	}
}

func TestDocNeverPanics(*testing.T) {
	rng := rand.New(rand.NewSource(2)) //nolint:gosec // seeded for a reproducible test
	var d Doc
	junk := make([]byte, 1<<16)
	for range 20 {
		_, _ = rng.Read(junk)
		d.Append(junk)
		d.Append([]byte("\x1b[0Ksection_start:x:\r\x1b[0Ksection_end::\rsection_start:1:[\n"))
		_ = d.Lines()
	}
	d.Append(make([]byte, 1<<20)) // one huge unterminated line
	_ = d.Lines()
}

func TestDocMarkerMidLine(t *testing.T) {
	var d Doc
	d.Append([]byte("\x1b[0Ksection_start:1:s\r\x1b[0KS\nout\x1b[0Ksection_end:4:s\r\x1b[0K\nnext\n"))
	ls := d.Lines()
	if len(ls) != 3 || ls[1].Text != "out" || ls[1].Section != "s" || ls[1].Depth != 1 ||
		ls[0].Duration != 3*time.Second || ls[2].Text != "next" || ls[2].Section != "" {
		t.Fatalf("%+v", ls)
	}
}

func TestDocLinesDoesNotAllocateOrderN(t *testing.T) {
	var d Doc
	d.Append(bytes.Repeat([]byte("line of log output\n"), 50000))
	d.Append([]byte("partial"))
	_ = d.Lines()
	if n := testing.AllocsPerRun(20, func() { _ = d.Lines() }); n > 2 {
		t.Fatalf("allocs per Lines() = %v", n)
	}
	if ls := d.Lines(); ls[len(ls)-1].Text != "partial" || len(ls) != 50001 {
		t.Fatal("pending line missing")
	}
	d.Append([]byte(" done\n"))
	if ls := d.Lines(); ls[len(ls)-1].Text != "partial done" || len(ls) != 50001 {
		t.Fatal("pending line not committed")
	}
}

func TestDocParsedCountsChunkOnly(t *testing.T) {
	var d Doc
	var big bytes.Buffer
	for range 1000 {
		big.WriteString("some log line\n")
	}
	d.Append(big.Bytes())
	_ = d.Lines()
	before := d.Parsed()
	if before != int64(big.Len()-1000) { // newlines are not parsed
		t.Fatalf("Parsed() = %d, want %d", before, big.Len()-1000)
	}
	d.Append([]byte("one more\n"))
	if got := d.Parsed() - before; got != int64(len("one more")) {
		t.Fatalf("Parsed grew by %d, want %d", got, len("one more"))
	}
}

type hdr struct {
	name string
	dur  time.Duration
}

// timestampedHeaders checks every line is stamped and prefix-free, and returns the section headers.
func timestampedHeaders(t *testing.T, lines []Line) []hdr {
	t.Helper()
	var got []hdr
	for i, l := range lines {
		if l.Time.IsZero() {
			t.Fatalf("line %d has no Time: %+v", i, l)
		}
		if strings.Contains(l.Text, "Z 00O") || strings.Contains(l.Text, "Z 01O") || strings.HasPrefix(l.Text, "2026-") {
			t.Fatalf("line %d keeps the prefix: %q", i, l.Text)
		}
		if !l.Header {
			continue
		}
		if l.Text == "" {
			t.Fatalf("header %q has no title", l.Section)
		}
		got = append(got, hdr{l.Section, l.Duration})
	}
	return got
}

func TestDocTimestampedSections(t *testing.T) {
	var d Doc
	d.Append(tsFixture(t))
	got := timestampedHeaders(t, d.Lines())
	want := []hdr{
		{"prepare_executor", 15 * time.Second},
		{"prepare_script", 6 * time.Second},
		{"get_sources", time.Second},
		{"restore_cache", 21 * time.Second},
		{"step_script", time.Second},
		{"archive_cache", 17 * time.Second},
		{"upload_artifacts_on_success", time.Second},
		{"cleanup_file_variables", time.Second},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("headers %+v", got)
	}
	ls := d.Lines()
	if ls[0].Text != "Running with gitlab-runner 19.7.0~pre.79.ge7a8f01d (e7a8f01d)\x1b[0;m" {
		t.Fatalf("first line %q", ls[0].Text)
	}
	if want := time.Date(2026, 11, 27, 19, 4, 26, 94865000, time.UTC); !ls[0].Time.Equal(want) {
		t.Fatalf("time %v", ls[0].Time)
	}
	h := ls[4]
	if !h.Header || h.Text != "\x1b[36;1mPreparing the \"docker+machine\" executor\x1b[0;m\x1b[0;m" ||
		!h.Time.Equal(time.Date(2026, 11, 27, 19, 4, 26, 94924000, time.UTC)) {
		t.Fatalf("header line %+v", h)
	}
	if last := ls[len(ls)-1]; last.Section != "" || last.Text != "\x1b[32;1mJob succeeded\x1b[0;m" {
		t.Fatalf("last %+v", last)
	}
}

func TestDocTimestampedContinuation(t *testing.T) {
	const p = "2026-11-27T19:04:26.094884Z "
	var d Doc
	d.Append([]byte(p + "00O one\n" + p + "00O+ two\n" + p + "00O+three\n"))
	ls := d.Lines()
	if len(ls) != 1 || ls[0].Text != "one twothree" {
		t.Fatalf("%+v", ls)
	}
	d.Append([]byte(p + "00O next\nplain\n"))
	ls = d.Lines()
	if len(ls) != 3 || ls[0].Text != "one twothree" || ls[1].Text != "next" || ls[2].Text != "plain" || !ls[2].Time.IsZero() {
		t.Fatalf("%+v", ls)
	}
	// committed lines are never rewritten by a later continuation
	var e Doc
	e.Append([]byte(p + "00O a\n"))
	first := e.Lines()[0]
	e.Append([]byte(p + "00O+b\n"))
	if e.Lines()[0].Text != "ab" || first.Text != "a" {
		t.Fatalf("%+v", e.Lines())
	}
	// a different stream never continues the line
	var f Doc
	f.Append([]byte(p + "00O a\n" + p + "00E+b\n"))
	if ls := f.Lines(); len(ls) != 2 || ls[0].Text != "a" || ls[1].Text != "b" {
		t.Fatalf("%+v", ls)
	}
}

func TestDocContinuationPerStream(t *testing.T) {
	const p = "2026-11-27T19:04:26.094884Z "
	var d Doc
	d.Append([]byte(p + "01E 10%\n" + p + "00O runner line\n" + p + "01E+\r100%\n"))
	var got []string
	for _, l := range d.Lines() {
		got = append(got, l.Text)
	}
	if want := []string{"10%", "runner line", "100%"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestDocPlainCommitsAtNewline(t *testing.T) {
	var d Doc
	d.Append([]byte("\x1b[0Ksection_start:1:a\r\x1b[0KA\nx\n\x1b[0Ksection_end:5:a\r\x1b[0K\n"))
	ls := d.Lines()
	if len(ls) != 2 || ls[0].Duration != 4*time.Second {
		t.Fatalf("%+v", ls)
	}
	d.Append([]byte("after\n"))
	if ls := d.Lines(); ls[2].Section != "" {
		t.Fatalf("%+v", ls)
	}
}

func TestDocCloseCommitsOpenLine(t *testing.T) {
	const p = "2026-11-27T19:04:26.094884Z "
	var d Doc
	d.Append([]byte(p + "00O section_start:1:a\r\x1b[0K\n" + p + "00O+A\n" + p + "00O section_end:5:a\r\x1b[0K\n"))
	if ls := d.Lines(); len(ls) != 1 || ls[0].Duration != 0 {
		t.Fatalf("%+v", ls)
	}
	d.Close()
	d.Close()
	if ls := d.Lines(); len(ls) != 1 || ls[0].Duration != 4*time.Second || ls[0].Text != "A" {
		t.Fatalf("%+v", ls)
	}
	d.Append([]byte(p + "00O tail\n"))
	if ls := d.Lines(); len(ls) != 2 || ls[1].Section != "" {
		t.Fatalf("%+v", ls)
	}
}

func TestDocOpenLineDepthAfterEnd(t *testing.T) {
	const p = "2026-11-27T19:04:26.094884Z "
	var d Doc
	d.Append([]byte(p + "00O section_start:1:a\r\x1b[0K\n" + p + "00O+A\n" +
		p + "00O section_end:2:a\r\x1b[0K\n" + p + "00O+section_start:2:b\r\x1b[0K\n" + p + "00O+B\n"))
	open := d.Lines()
	d.Append([]byte(p + "00O x\n"))
	committed := d.Lines()
	if open[1].Depth != 0 || !open[1].Header || committed[1].Depth != 0 || open[1].Text != "B" {
		t.Fatalf("open %+v committed %+v", open[1], committed[1])
	}
}

func TestDocParsedLongLine(t *testing.T) {
	var d Doc
	d.Append(append(bytes.Repeat([]byte("z"), 2*maxPending+5), '\n'))
	_ = d.Lines()
	if got := d.Parsed(); got != int64(2*maxPending+5) {
		t.Fatalf("Parsed() = %d", got)
	}
}

func TestDocTimestampPrefixStrict(t *testing.T) {
	for _, in := range []string{
		"2026-11-27T19:04:26.094884Z  hello",    // wrong stream shape
		"2026-11-27T19:04:26.094884Z 00X hello", // bad stream type
		"2026-11-27T19:04:26.094884Z 0O  hello", // short stream id
		"2026-11-27 19:04:26.094884Z 00O hello", // space instead of T
		"2026-11-27T19:04:26Z 00O hello",        // no fraction
		"2026-11-27T19:04:26.094884 00O hello",  // no Z
		"2026-11-27T19:04:26.094884Z 00Ohello",  // no separator
		"2026-13-27T19:04:26.094884Z 00O hello", // impossible month
		"2026-11-27: build started",             // date only
	} {
		var d Doc
		d.Append([]byte(in + "\nnext\n"))
		ls := d.Lines()
		if len(ls) != 2 || ls[0].Text != in || !ls[0].Time.IsZero() {
			t.Fatalf("%q was altered: %+v", in, ls)
		}
	}
	var d Doc
	d.Append([]byte("2026-11-27T19:04:26.094884Z 00O hello\n"))
	if ls := d.Lines(); len(ls) != 1 || ls[0].Text != "hello" {
		t.Fatalf("%+v", ls)
	}
}

func TestDocSectionNameSanitised(t *testing.T) {
	var d Doc
	d.Append([]byte("\x1b[0Ksection_start:1700000000:\x1b]0;pwned\x07\x1b[6n\r\x1b[0Kx\nbody\n"))
	for _, l := range d.Lines() {
		if strings.ContainsAny(l.Section, "\x1b\x07") || strings.Contains(l.Section, "[6n") {
			t.Fatalf("section name %q carries a control sequence", l.Section)
		}
	}
}

func TestDocCapMidChunk(t *testing.T) {
	if MaxBytes != 256<<20 {
		t.Fatalf("MaxBytes = %d, want %d", MaxBytes, 256<<20)
	}
	var d Doc
	d.SetMaxBytes(10)
	d.Append([]byte("hello\nworld\n"))
	if !d.Truncated() {
		t.Fatal("expected Truncated() to be true")
	}
	if d.Bytes() != 10 {
		t.Fatalf("Bytes() = %d, want 10", d.Bytes())
	}
	if d.hasBuf {
		t.Fatal("expected open line to be committed on truncation")
	}
	ls := d.Lines()
	if len(ls) != 2 || ls[0].Text != "hello" || ls[1].Text != "worl" {
		t.Fatalf("lines = %+v, want [hello worl]", ls)
	}
	// Subsequent appends are ignored.
	d.Append([]byte("more\n"))
	if d.Bytes() != 10 || len(d.Lines()) != 2 {
		t.Fatalf("post-cap append mutated doc: bytes=%d lines=%+v", d.Bytes(), d.Lines())
	}
}

func TestDocCapExactAndCommitsOpenLine(t *testing.T) {
	const p = "2026-11-27T19:04:26.094884Z "
	first := p + "00O one\n"
	second := p + "00O two\n"
	var d Doc
	d.SetMaxBytes(int64(len(first) + len(second)))
	d.Append([]byte(first))
	if d.Truncated() || d.Bytes() != int64(len(first)) {
		t.Fatalf("after first chunk: truncated=%v bytes=%d", d.Truncated(), d.Bytes())
	}
	d.Append([]byte(second))
	if !d.Truncated() || d.Bytes() != int64(len(first)+len(second)) {
		t.Fatalf("after exact cap: truncated=%v bytes=%d", d.Truncated(), d.Bytes())
	}
	if d.hasBuf {
		t.Fatal("expected timestamped open line to be committed at exact cap")
	}
	ls := d.Lines()
	if len(ls) != 2 || ls[0].Text != "one" || ls[1].Text != "two" {
		t.Fatalf("lines = %+v", ls)
	}
	d.Append([]byte(p + "00O three\n"))
	if len(d.Lines()) != 2 {
		t.Fatalf("post-cap append added line: %+v", d.Lines())
	}
}

func TestDocSetMaxBytesDefaultsAndOverCap(t *testing.T) {
	var d Doc
	d.SetMaxBytes(8)
	d.Append([]byte("1234567890"))
	if !d.Truncated() || d.Bytes() != 8 || d.buf != nil || d.pre != nil {
		t.Fatalf("capped: truncated=%v bytes=%d buf=%v pre=%v", d.Truncated(), d.Bytes(), d.buf, d.pre)
	}
	// Non-positive SetMaxBytes restores MaxBytes on a fresh Doc.
	var e Doc
	e.SetMaxBytes(4)
	e.SetMaxBytes(0)
	e.Append([]byte("abcdefghij"))
	if e.Truncated() || e.Bytes() != 10 {
		t.Fatalf("default cap not restored: truncated=%v bytes=%d", e.Truncated(), e.Bytes())
	}
	// Empty chunk before cap does not truncate; lowering cap below current bytes truncates on next append.
	e.Append(nil)
	if e.Truncated() {
		t.Fatal("empty chunk before cap should not truncate")
	}
	e.SetMaxBytes(5)
	e.Append(nil)
	if !e.Truncated() || e.Bytes() != 10 {
		t.Fatalf("expected truncation when already over cap: truncated=%v bytes=%d", e.Truncated(), e.Bytes())
	}
}

func TestDocCapNewlineFlood(t *testing.T) {
	if MaxLines != 1<<20 {
		t.Fatalf("MaxLines = %d, want %d", MaxLines, 1<<20)
	}
	var d Doc
	d.SetMaxLines(5)
	d.Append(bytes.Repeat([]byte("\n"), 100))
	if !d.Truncated() {
		t.Fatal("expected Truncated() on newline flood")
	}
	if got := len(d.Lines()); got != 5 {
		t.Fatalf("len(Lines()) = %d, want 5", got)
	}
	if d.buf != nil || d.pre != nil {
		t.Fatalf("buffers not released on truncation: buf=%v pre=%v", d.buf, d.pre)
	}
	// Timestamped lines also stop at lineLimit without committing an extra open line.
	const p = "2026-11-27T19:04:26.094884Z 00O "
	var ts Doc
	ts.SetMaxLines(2)
	ts.Append([]byte(p + "a\n" + p + "b\n" + p + "c\n" + p + "d\n"))
	if !ts.Truncated() || len(ts.Lines()) != 2 {
		t.Fatalf("timestamped cap: truncated=%v lines=%+v", ts.Truncated(), ts.Lines())
	}
}

func TestDocCapInvalidUTF8Expansion(t *testing.T) {
	var d Doc
	d.SetMaxBytes(30)
	// ToValidUTF8 turns each run of invalid bytes into one U+FFFD (3 bytes), so
	// "\xffa" x10 (20 input bytes, 26 with the rest, < 30) is stored as 40 bytes (>= 30).
	chunk := append(bytes.Repeat([]byte{0xff, 'a'}, 10), []byte("\nmore\n")...)
	d.Append(chunk)
	if !d.Truncated() {
		t.Fatal("expected Truncated() when UTF-8 replacement exceeds byte cap")
	}
	if got := len(d.Lines()); got != 1 {
		t.Fatalf("len(Lines()) = %d, want 1 (more should not be parsed)", got)
	}
	if d.buf != nil || d.pre != nil {
		t.Fatalf("buffers not released: buf=%v pre=%v", d.buf, d.pre)
	}
	// Huge newline-free chunk stops mid-line once the stored bytes reach the cap.
	var big Doc
	big.SetMaxBytes(4 * maxPending)
	big.Append(bytes.Repeat([]byte{0xff, 'a'}, 5*maxPending/2))
	if !big.Truncated() {
		t.Fatal("expected Truncated() on huge 0xff chunk")
	}
	// Each maxPending of "\xffa" pairs is stored as 2*maxPending, so 2 chunks reach 4*maxPending.
	if got := len(big.Lines()); got != 2 {
		t.Fatalf("big lines = %d, want 2", got)
	}
}

func TestDocLongLineBoundsPendingBuf(t *testing.T) {
	var d Doc
	d.Append(append(bytes.Repeat([]byte("a"), 3*maxPending+17), '\n'))
	if got := len(d.Lines()); got != 4 {
		t.Fatalf("len(Lines()) = %d, want 4", got)
	}
	if cap(d.buf) > maxPending {
		t.Fatalf("cap(d.buf) = %d, want <= %d", cap(d.buf), maxPending)
	}
}

func TestDocStopKeepsTheOpenLine(t *testing.T) {
	var d Doc
	d.Append([]byte("one\ntw"))
	d.Stop()
	ls := d.Lines()
	if !d.Truncated() || len(ls) != 2 || ls[1].Text != "tw" {
		t.Fatalf("%v %+v", d.Truncated(), ls)
	}
	d.Append([]byte("more\n"))
	if len(d.Lines()) != 2 {
		t.Fatal("Append after Stop must be ignored")
	}
}
