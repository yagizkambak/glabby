package gitlab

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// refFrame is one open container of the reference walk.
type refFrame struct {
	array     bool
	n         int
	expectKey bool
}

// refWalk counts what jsonGuard counts, from encoding/json's tokens.
type refWalk struct {
	counts jsonLimits
	stack  []refFrame
}

// token takes one token.
func (w *refWalk) token(tok json.Token) {
	d, isDelim := tok.(json.Delim)
	if isDelim && (d == ']' || d == '}') {
		w.stack = w.stack[:len(w.stack)-1]
		if n := len(w.stack); n > 0 && !w.stack[n-1].array {
			w.stack[n-1].expectKey = true
		}
		return
	}
	if w.inContainer(isDelim) {
		return
	}
	if isDelim {
		w.stack = append(w.stack, refFrame{array: d == '[', expectKey: d == '{'})
		w.counts.depth = max(w.counts.depth, len(w.stack))
	}
}

// inContainer counts a value or key of the open container; it reports a key.
func (w *refWalk) inContainer(isDelim bool) bool {
	n := len(w.stack)
	if n == 0 {
		return false
	}
	f := &w.stack[n-1]
	switch {
	case f.array:
		f.n++
		w.counts.elems++
		w.counts.array = max(w.counts.array, f.n)
	case f.expectKey:
		w.counts.members++
		f.expectKey = false
		return true
	case !isDelim:
		f.expectKey = true // a scalar value ends the member
	}
	return false
}

// refCounts walks valid JSON with encoding/json and counts what jsonGuard
// counts: nesting depth, the longest array, all array elements, all members.
func refCounts(data []byte) (jsonLimits, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	w := &refWalk{}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return w.counts, true
		}
		if err != nil {
			return w.counts, false
		}
		w.token(tok)
	}
}

var errSentinelTest = errors.New("test")

func readGuard(data []byte, lim jsonLimits, wrap func(io.Reader) io.Reader) ([]byte, error) {
	g := newJSONGuard(io.NopCloser(wrap(bytes.NewReader(data))), lim)
	return io.ReadAll(g)
}

func ident(r io.Reader) io.Reader { return r }

const bs = "\\" // a backslash, spelled out so no tool decodes the escapes

var elementLimits = jsonLimits{depth: 8, array: 5, elems: 100, members: 100}

func arr(n int) string { return "[" + strings.TrimSuffix(strings.Repeat("{},", n), ",") + "]" }

var elementCases = []struct {
	name string
	in   string
	bad  bool
}{
	{"cap elements pass", arr(5), false},
	{"cap+1 elements fail", arr(6), true},
	{"empty array", "[]", false},
	{"empty object", "{}", false},
	{"empty with space", " [ \n\t\r ] ", false},
	{"one element", "[1]", false},
	{"nested cap passes", "[" + arr(5) + "," + arr(5) + "]", false},
	{"nested cap+1 fails", "[" + arr(5) + "," + arr(6) + "]", true},
	{"scalars", "42", false},
	{"string scalar", `"[[[[[[[[[[,,,,,,,,,,"`, false},
	{"brackets in strings", `["[,,,,,,,,,,","],,,,,,,,","{{{{{{{{{{{{{{{{{{{{"]`, false},
	{"escaped quote", `["a\",\",\",\",\",\",\",\",\"","b"]`, false},
	{"escaped backslash then quote", `["a\\","b","c","d","e"]`, false},
	{"escaped backslash end string, commas after", `["\\",1,2,3,4,5]`, true},
	{"unicode escapes", `["` + bs + `u005d` + bs + `u002c` + bs + `u0022,,,,,,,,,","` + bs + `ud83d` + bs + `ude00"]`, false},
	{"garbage no limit trips", "}}}]]],::::", false},
	{"garbage commas trip", "[,,,,,,,,]", true},
	{"unterminated string", `["` + strings.Repeat(`,,,,`, 100), false},
	{"concatenated docs", arr(5) + arr(5) + arr(5), false},
	{"concatenated docs, one bad", arr(5) + arr(6), true},
	{"depth at cap", strings.Repeat("[", 8) + strings.Repeat("]", 8), false},
	{"depth over cap", strings.Repeat("[", 9), true},
	{"objects depth over cap", strings.Repeat(`{"a":`, 9), true},
}

var splits = []struct {
	name string
	wrap func(io.Reader) io.Reader
}{{"whole", ident}, {"onebyte", iotest.OneByteReader}, {"half", iotest.HalfReader}}

// checkGuardRun reads in through the guard and checks the outcome.
func checkGuardRun(t *testing.T, in string, bad bool, wrap func(io.Reader) io.Reader) {
	t.Helper()
	out, err := readGuard([]byte(in), elementLimits, wrap)
	var le *jsonLimitError
	switch {
	case bad && !errors.As(err, &le):
		t.Fatalf("err = %v, want a limit error", err)
	case !bad && (err != nil || string(out) != in):
		t.Fatalf("err = %v, out changed = %v", err, string(out) != in)
	}
}

func TestJSONGuardElementCounts(t *testing.T) {
	for _, tc := range elementCases {
		for _, split := range splits {
			t.Run(tc.name+"/"+split.name, func(t *testing.T) { checkGuardRun(t, tc.in, tc.bad, split.wrap) })
		}
	}
}

func TestJSONGuardTotals(t *testing.T) {
	lim := jsonLimits{depth: 8, array: 100, elems: 10, members: 6}
	for name, tc := range map[string]struct {
		in  string
		bad bool
	}{
		"elems at cap":      {"[1,2,3,4,5,6,7,8,9,10]", false},
		"elems over cap":    {"[1,2,3,4,5,6,7,8,9,10,11]", true},
		"elems over, split": {"[[1,2,3,4,5],[6,7,8,9,10],[11]]", true},
		"members at cap":    {`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6}`, false},
		"members over cap":  {`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7}`, true},
		"members nested":    {`[{"a":1,"b":2,"c":3},{"a":1,"b":2,"c":3,"d":4}]`, true},
		"duplicate keys":    {`{"a":[],"a":[],"a":[],"a":[],"a":[],"a":[],"a":[]}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := readGuard([]byte(tc.in), lim, ident)
			if (err != nil) != tc.bad {
				t.Fatalf("err = %v, bad = %v", err, tc.bad)
			}
		})
	}
}

// Every split of a document into two reads gives the same answer as one read.
func TestJSONGuardEverySplitPoint(t *testing.T) {
	lim := jsonLimits{depth: 4, array: 3, elems: 7, members: 5}
	docs := []string{
		`["a\\\"]",[1,2,3],{"k":"v,\"]"}]`,
		`[[1,2,3],[1,2,3],[1]]`,
		`{"a":"` + bs + `u005d","b":[1,2,3,4]}`,
		`["\\","\\\\",1,2]`,
		`[[1,2,3],[1,2,3],[1,2]]`,
	}
	for _, doc := range docs {
		_, whole := readGuard([]byte(doc), lim, ident)
		for i := 0; i <= len(doc); i++ {
			g := newJSONGuard(io.NopCloser(&splitReader{parts: [][]byte{[]byte(doc[:i]), []byte(doc[i:])}}), lim)
			out, err := io.ReadAll(g)
			if (err == nil) != (whole == nil) {
				t.Fatalf("doc %q split at %d: err = %v, in one read: %v", doc, i, err, whole)
			}
			if err == nil && string(out) != doc {
				t.Fatalf("doc %q split at %d: bytes changed", doc, i)
			}
		}
	}
}

// splitReader returns its parts one read at a time.
type splitReader struct{ parts [][]byte }

func (s *splitReader) Read(p []byte) (int, error) {
	for len(s.parts) > 0 && len(s.parts[0]) == 0 {
		s.parts = s.parts[1:]
	}
	if len(s.parts) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.parts[0])
	s.parts[0] = s.parts[0][n:]
	return n, nil
}

func TestJSONGuardErrorIsSticky(t *testing.T) {
	g := newJSONGuard(io.NopCloser(strings.NewReader("[1,2,3,4]")), jsonLimits{depth: 4, array: 2, elems: 9, members: 9})
	buf := make([]byte, 64)
	for range 3 {
		if n, err := g.Read(buf); n != 0 || !errors.Is(err, errTooManyItems) {
			t.Fatalf("n=%d err=%v", n, err)
		}
	}
}

func TestJSONGuardKeepsUnderlyingError(t *testing.T) {
	g := newJSONGuard(io.NopCloser(io.MultiReader(strings.NewReader("[1"), iotest.ErrReader(errSentinelTest))), restLimits)
	if _, err := io.ReadAll(g); !errors.Is(err, errSentinelTest) {
		t.Fatalf("err = %v", err)
	}
}

// The scanner agrees with encoding/json on what it counts.
func TestJSONGuardCountsMatchReference(t *testing.T) {
	doc := []byte("{\"a\":[1,[2,3],{\"b\":[{},{}],\"c\":\"x,y\"}],\"d\":{\"e\":{\"f\":[ \n\t\r ]}}}")
	ref, ok := refCounts(doc)
	if !ok {
		t.Fatal("reference rejects the document")
	}
	exact := jsonLimits{depth: ref.depth, array: ref.array, elems: ref.elems, members: ref.members}
	if _, err := readGuard(doc, exact, ident); err != nil {
		t.Fatalf("exact limits %+v: %v", exact, err)
	}
	for _, lim := range []jsonLimits{
		{depth: exact.depth - 1, array: exact.array, elems: exact.elems, members: exact.members},
		{depth: exact.depth, array: exact.array - 1, elems: exact.elems, members: exact.members},
		{depth: exact.depth, array: exact.array, elems: exact.elems - 1, members: exact.members},
		{depth: exact.depth, array: exact.array, elems: exact.elems, members: exact.members - 1},
	} {
		if _, err := readGuard(doc, lim, ident); err == nil {
			t.Errorf("limits %+v passed, exact are %+v", lim, exact)
		}
	}
}

// Whitespace is not a value: no element and no member fits these limits.
func TestJSONGuardWhitespaceIsNoValue(t *testing.T) {
	for _, doc := range []string{"[ ]", "[\n]", "[\t]", "[\r]", "{ }", "{\n}", "{\t}", "{\r}"} {
		if _, err := readGuard([]byte(doc), jsonLimits{depth: 1}, ident); err != nil {
			t.Errorf("%q: %v", doc, err)
		}
	}
}

func TestJSONLimitErrorsHaveFixedText(t *testing.T) {
	for _, e := range []*jsonLimitError{errTooManyItems, errTooDeep} {
		got := requestError{op: "h", err: e, read: true}.Error()
		if want := "h: read failed: " + e.text; got != want || strings.Contains(got, "[") {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

// chunked splits data into reads of 1..8 bytes.
func chunked(data []byte, size uint8) *splitReader {
	step := int(size%8) + 1
	r := &splitReader{}
	for rest := data; len(rest) > 0; {
		n := min(step, len(rest))
		r.parts = append(r.parts, rest[:n])
		rest = rest[n:]
	}
	return r
}

var fuzzLimits = jsonLimits{depth: 6, array: 5, elems: 12, members: 9}

func FuzzJSONGuard(f *testing.F) {
	for _, s := range []string{`[]`, `{"a":[1,{"b":"]\\""}]}`, `[[[[1]]]]`, `"x`, `[,,,,]`, `{"a":1,"a":2}`, `[1][2]{}`, `\`, ``} {
		f.Add([]byte(s), uint8(3))
	}
	f.Fuzz(func(t *testing.T, data []byte, chunk uint8) {
		out, err := io.ReadAll(newJSONGuard(io.NopCloser(chunked(data, chunk)), fuzzLimits))
		whole, werr := readGuard(data, fuzzLimits, ident)
		if (err == nil) != (werr == nil) {
			t.Fatalf("chunked err = %v, whole err = %v", err, werr)
		}
		if err == nil && (!bytes.Equal(out, data) || !bytes.Equal(whole, data)) {
			t.Fatal("bytes changed")
		}
		if err != nil && !errors.Is(err, errTooManyItems) && !errors.Is(err, errTooDeep) {
			t.Fatalf("unexpected error %v", err)
		}
		checkAgainstReference(t, data, err)
	})
}

// On valid JSON the guard fails exactly when the reference counts pass a limit.
func checkAgainstReference(t *testing.T, data []byte, guardErr error) {
	t.Helper()
	var v any
	if json.Unmarshal(data, &v) != nil {
		return
	}
	ref, ok := refCounts(data)
	if !ok {
		return
	}
	lim := fuzzLimits
	over := ref.depth > lim.depth || ref.array > lim.array || ref.elems > lim.elems || ref.members > lim.members
	if over != (guardErr != nil) {
		t.Fatalf("reference %+v vs limits %+v: guard err = %v", ref, lim, guardErr)
	}
}
