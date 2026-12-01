package gitlab

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

// schemaRetry is how long a definitive introspection failure is remembered
// before trying again.
const schemaRetry = time.Minute

// schemaOp names the schema queries and is sent as operationName: gitlab.com
// answers a __type query without it with its whole schema (8.8 MB), and one
// with it with a short error.
const schemaOp = "schemaFields"

const typeFieldsQuery = `query schemaFields($t: String!) { __type(name: $t) { fields(includeDeprecated: true) { name } } }`

type typeFieldsEntry struct {
	fields map[string]bool
	ok     bool
	at     time.Time
}

// schemaCall is one in-flight introspection; waiters block on done.
type schemaCall struct {
	done   chan struct{}
	fields map[string]bool
	ok     bool
}

func (c *client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// definitiveSchemaError reports whether err is the server's own answer (a
// GraphQL error on a 200 response, or a body over the JSON or the byte limits) rather than
// a transient failure.
func definitiveSchemaError(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var gqlErr *GraphQLError
	return errors.As(err, &gqlErr) || schemaTooLarge(err)
}

// introspectionRefused reports whether a definitive err holds for every type:
// the server has no __type field, or answers it with a body over the limits.
func introspectionRefused(err error) bool {
	if schemaTooLarge(err) {
		return true
	}
	var gqlErr *GraphQLError
	return errors.As(err, &gqlErr) && slices.ContainsFunc(gqlErr.Messages, func(m string) bool {
		return strings.HasPrefix(m, "Field '__type' ")
	})
}

func schemaTooLarge(err error) bool {
	var limitErr *jsonLimitError
	return errors.As(err, &limitErr) || errors.Is(err, ratelimit.ErrBodyTooLarge)
}

func (c *client) schemaQuery(ctx context.Context, query string, vars map[string]any, out any) error {
	return c.graphqlRequest(ctx, gqlRequest{OperationName: schemaOp, Query: query, Variables: vars}, out)
}

// typeFields reports the field names of a GraphQL type on this server, cached
// per client. ok is false when the schema could not be read; callers then fall
// back to their full query. Only definitive answers are cached (successes
// forever, failures for schemaRetry); cancellations, transport errors and HTTP
// errors are not cached. Concurrent callers share one request.
func (c *client) typeFields(ctx context.Context, typ string) (map[string]bool, bool) {
	c.schemaMu.Lock()
	if e, hit := c.schema[typ]; hit && (e.ok || c.clock().Sub(e.at) < schemaRetry) {
		c.schemaMu.Unlock()
		return e.fields, e.ok
	}
	if call, running := c.schemaFlight[typ]; running {
		c.schemaMu.Unlock()
		select {
		case <-call.done:
			return call.fields, call.ok
		case <-ctx.Done():
			return nil, false
		}
	}
	call := &schemaCall{done: make(chan struct{})}
	if c.schemaFlight == nil {
		c.schemaFlight = map[string]*schemaCall{}
	}
	c.schemaFlight[typ] = call
	c.schemaMu.Unlock()

	var entry typeFieldsEntry
	cache := false
	defer func() {
		c.schemaMu.Lock()
		if cache {
			if c.schema == nil {
				c.schema = map[string]typeFieldsEntry{}
			}
			c.schema[typ] = entry
		}
		delete(c.schemaFlight, typ)
		call.fields, call.ok = entry.fields, entry.ok
		c.schemaMu.Unlock()
		close(call.done)
	}()
	entry, cache = c.introspect(ctx, typ)
	return entry.fields, entry.ok
}

// introspect asks the server for typ's fields. cache tells whether the answer
// is definitive enough to remember.
func (c *client) introspect(ctx context.Context, typ string) (entry typeFieldsEntry, cache bool) {
	var data struct {
		Type *struct {
			Fields []struct {
				Name string `json:"name"`
			} `json:"fields"`
		} `json:"__type"`
	}
	entry.at = c.clock()
	err := c.schemaQuery(ctx, typeFieldsQuery, map[string]any{"t": typ}, &data)
	if err != nil {
		return entry, definitiveSchemaError(ctx, err)
	}
	if data.Type == nil || len(data.Type.Fields) == 0 {
		return entry, true
	}
	entry.ok = true
	entry.fields = make(map[string]bool, len(data.Type.Fields))
	for _, f := range data.Type.Fields {
		entry.fields[f.Name] = true
	}
	return entry, true
}

// typeFieldsMany warms the cache for every type not yet known, with one aliased
// __type request instead of one request per type. Answers are read back with
// typeFields/fieldFilter. A type the server does not know answers null and is
// cached as "no fields", like the single path. Types already cached (or being
// fetched by another caller) are not asked again.
func (c *client) typeFieldsMany(ctx context.Context, types ...string) {
	mine, waits := c.claimTypes(types)
	if len(mine) > 0 {
		c.fetchTypes(ctx, mine)
	}
	for _, call := range waits {
		select {
		case <-call.done:
		case <-ctx.Done():
			return
		}
	}
}

// claimTypes splits types into those this caller must fetch (registered as in
// flight) and the in-flight calls of other callers to wait for.
func (c *client) claimTypes(types []string) (map[string]*schemaCall, []*schemaCall) {
	mine := map[string]*schemaCall{}
	var waits []*schemaCall
	c.schemaMu.Lock()
	defer c.schemaMu.Unlock()
	if c.schemaFlight == nil {
		c.schemaFlight = map[string]*schemaCall{}
	}
	for _, typ := range types {
		if e, hit := c.schema[typ]; hit && (e.ok || c.clock().Sub(e.at) < schemaRetry) {
			continue
		}
		if call, running := c.schemaFlight[typ]; running {
			waits = append(waits, call)
			continue
		}
		if _, dup := mine[typ]; dup {
			continue
		}
		call := &schemaCall{done: make(chan struct{})}
		c.schemaFlight[typ] = call
		mine[typ] = call
	}
	return mine, waits
}

// fetchTypes introspects the claimed types in one request, stores definitive
// answers and releases the waiters.
func (c *client) fetchTypes(ctx context.Context, mine map[string]*schemaCall) {
	names := make([]string, 0, len(mine))
	for typ := range mine {
		names = append(names, typ)
	}
	entries := make([]typeFieldsEntry, len(names))
	cache := false
	// Release the claims even if the request panics, like typeFields does.
	defer func() {
		c.schemaMu.Lock()
		if c.schema == nil {
			c.schema = map[string]typeFieldsEntry{}
		}
		for i, typ := range names {
			if cache {
				c.schema[typ] = entries[i]
			}
			call := mine[typ]
			call.fields, call.ok = entries[i].fields, entries[i].ok
			delete(c.schemaFlight, typ)
		}
		c.schemaMu.Unlock()
		for _, call := range mine {
			close(call.done)
		}
	}()
	entries, cache = c.introspectMany(ctx, names)
}

type typeNode struct {
	Fields []struct {
		Name string `json:"name"`
	} `json:"fields"`
}

func batchTypeQuery(names []string) string {
	var b strings.Builder
	b.WriteString("query " + schemaOp + " {")
	for i, n := range names {
		fmt.Fprintf(&b, " t%d: __type(name: %q) { fields(includeDeprecated: true) { name } }", i, n)
	}
	b.WriteString(" }")
	return b.String()
}

// introspectMany is introspect for several types at once; entries are in the
// order of names. cache has the same meaning as for introspect.
func (c *client) introspectMany(ctx context.Context, names []string) ([]typeFieldsEntry, bool) {
	entries := make([]typeFieldsEntry, len(names))
	at := c.clock()
	for i := range entries {
		entries[i].at = at
	}
	var data map[string]*typeNode
	if err := c.schemaQuery(ctx, batchTypeQuery(names), nil, &data); err != nil {
		// A GraphQL error drops the whole answer, and it may come from one
		// alias only. With several types, cache nothing unless introspection
		// itself is refused: the single path retries per type and caches its
		// own definitive answers.
		return entries, definitiveSchemaError(ctx, err) && (len(names) == 1 || introspectionRefused(err))
	}
	for i := range names {
		node := data[fmt.Sprintf("t%d", i)]
		if node == nil || len(node.Fields) == 0 {
			continue
		}
		entries[i].ok = true
		entries[i].fields = make(map[string]bool, len(node.Fields))
		for _, f := range node.Fields {
			entries[i].fields[f.Name] = true
		}
	}
	return entries, true
}
