package gitlab

import (
	"context"
	"io"
)

// A hostile server can make a small body decode into a huge value: 2 MiB of
// `[{},{},...]` allocates over a GiB in client-go's structs, and 16 MiB (the
// body cap) several GiB. The body cap bounds bytes, not allocation, so every
// JSON answer passes a streaming structural check before anything decodes it:
// it counts array elements, object members and nesting depth in O(1) memory
// and fails the read, with a fixed text, once a limit is passed.

// jsonLimits are the bounds of one class of answers.
type jsonLimits struct {
	depth   int // nesting of arrays and objects
	array   int // elements of any one array
	elems   int // array elements in the whole body
	members int // object members in the whole body
}

// Limits by class. The numbers come from the largest legitimate answers: a REST
// page is at most 100 items, a GraphQL connection 100 nodes per page,
// introspection of one type 733 fields.
var (
	// restLimits: lists are asked with per_page <= 100; ten pages of room
	// per array, and totals that keep what client-go's structs allocate under
	// about 65 MiB (elements of about 1.6 KiB, and members that are pointers).
	restLimits = jsonLimits{depth: 64, array: 1000, elems: 20_000, members: 100_000}
	// graphqlLimits: one pipeline graph of thousands of jobs with their needs
	// fits; the worst body found at the limits allocates about 225 MiB.
	graphqlLimits = jsonLimits{depth: 64, array: 5000, elems: 100_000, members: 250_000}
)

// jsonLimitError is a body that passed a limit. Its text is fixed.
type jsonLimitError struct{ text string }

func (e *jsonLimitError) Error() string { return e.text }

var (
	errTooManyItems = &jsonLimitError{"response has too many items"}
	errTooDeep      = &jsonLimitError{"response is nested too deeply"}
)

// bodyMode tells how a response body is checked. The zero value checks with the
// REST limits, so a new endpoint is guarded without doing anything.
type bodyMode int

const (
	modeREST bodyMode = iota
	modeGraphQL
	modeRaw // a download that sets its own size cap (trace, artifacts, package files)
)

type bodyModeKey struct{}

func withBodyMode(ctx context.Context, m bodyMode) context.Context {
	return context.WithValue(ctx, bodyModeKey{}, m)
}

func bodyModeOf(ctx context.Context) bodyMode {
	m, _ := ctx.Value(bodyModeKey{}).(bodyMode)
	return m
}

// limitedBody wraps body for the mode of ctx; a raw download is left alone.
func limitedBody(ctx context.Context, body io.ReadCloser) io.ReadCloser {
	switch bodyModeOf(ctx) {
	case modeRaw:
		return body
	case modeGraphQL:
		return newJSONGuard(body, graphqlLimits)
	}
	return newJSONGuard(body, restLimits)
}

// jsonFrame is one open array or object.
type jsonFrame struct {
	count   int  // elements so far
	array   bool // else an object
	pending bool // nothing seen yet after the opening bracket
}

// jsonGuard is a body that fails once its JSON passes the limits. It never
// changes the bytes. Strings, escapes and tokens split over reads are handled
// by the scanner state; it needs no allocation per token.
type jsonGuard struct {
	rc  io.ReadCloser
	lim jsonLimits
	err error

	frames  []jsonFrame
	elems   int
	members int
	inStr   bool
	esc     bool
}

func newJSONGuard(rc io.ReadCloser, lim jsonLimits) *jsonGuard {
	return &jsonGuard{rc: rc, lim: lim, frames: make([]jsonFrame, 0, 16)}
}

func (g *jsonGuard) Close() error { return g.rc.Close() }

// Read passes the bytes of the body on. A chunk that passes a limit is not
// passed on: the error is returned instead, and again on every later read.
func (g *jsonGuard) Read(p []byte) (int, error) {
	if g.err != nil {
		return 0, g.err
	}
	n, err := g.rc.Read(p)
	if n > 0 {
		if lerr := g.scan(p[:n]); lerr != nil {
			g.err = lerr
			return 0, lerr
		}
	}
	return n, err
}

// scan advances the scanner over p. Malformed JSON never fails here (encoding/json
// reports it) and costs no memory: an unbalanced closer is ignored, and an open
// string only keeps the scanner in the string.
func (g *jsonGuard) scan(p []byte) error {
	for i := 0; i < len(p); i++ {
		c := p[i]
		if g.inStr {
			i = g.skipString(p, i)
			continue
		}
		var err error
		switch c {
		case ' ', '\t', '\r', '\n':
		case '"':
			err = g.value()
			g.inStr = true
		case '[', '{':
			if err = g.value(); err == nil {
				err = g.push(c == '[')
			}
		case ']', '}':
			g.pop()
		case ',':
			err = g.next()
		case ':':
		default:
			err = g.value()
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// skipString moves from p[i], a byte inside a string, to the last byte it
// uses (the closing quote, the escaped byte, or the end of p).
func (g *jsonGuard) skipString(p []byte, i int) int {
	if g.esc {
		g.esc = false
		return i
	}
	for ; i < len(p); i++ {
		switch p[i] {
		case '"':
			g.inStr = false
			return i
		case '\\':
			if i+1 == len(p) {
				g.esc = true
				return i
			}
			return i + 1
		}
	}
	return i
}

// value notes the start of a value: the first element of the open container
// is counted here, the others at their comma.
func (g *jsonGuard) value() error {
	f := g.top()
	if f == nil || !f.pending {
		return nil
	}
	f.pending = false
	return g.count(f)
}

// next notes a comma: one more element of the open container.
func (g *jsonGuard) next() error {
	f := g.top()
	if f == nil {
		return nil
	}
	f.pending = false
	return g.count(f)
}

func (g *jsonGuard) count(f *jsonFrame) error {
	f.count++
	if !f.array {
		g.members++
		return g.check(g.members > g.lim.members)
	}
	g.elems++
	return g.check(f.count > g.lim.array || g.elems > g.lim.elems)
}

func (g *jsonGuard) check(over bool) error {
	if over {
		return errTooManyItems
	}
	return nil
}

func (g *jsonGuard) top() *jsonFrame {
	if len(g.frames) == 0 {
		return nil
	}
	return &g.frames[len(g.frames)-1]
}

func (g *jsonGuard) push(array bool) error {
	if len(g.frames) >= g.lim.depth {
		return errTooDeep
	}
	g.frames = append(g.frames, jsonFrame{array: array, pending: true})
	return nil
}

func (g *jsonGuard) pop() {
	if len(g.frames) > 0 {
		g.frames = g.frames[:len(g.frames)-1]
	}
}
