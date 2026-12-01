package gitlab

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// optionalFields are the fields a query asks for only when the server has
// them, by GraphQL type. Only these can be learned as missing.
func optionalFields() map[string][]string {
	names := func(sel [][2]string) []string {
		out := make([]string, len(sel))
		for i, f := range sel {
			out[i] = f[0]
		}
		return out
	}
	return map[string][]string{
		"MergeRequest":           names(mrOptionalFields()),
		"CiRunner":               names(runnerOptionalFields()),
		"Project":                {"containerRegistryEnabled"},
		"ContainerRepositoryTag": names(tagOptionalFields),
		"Package":                names(packageOptional),
		"PackageDetailsType":     names(packageOptional),
		"PackageFile":            {"fileSha256", "fileMetadata"},
		"HelmFileMetadata":       {"channel"},
	}
}

var (
	missingFieldRE = regexp.MustCompile(`^Field '(\w+)' doesn't exist on type '(\w+)'`)
	missingTypeRE  = regexp.MustCompile(`^No such type (\w+), so it can't be a fragment condition`)
)

// learnMissing records the optional fields of query that err, the server's own
// answer, says do not exist, for the life of the client. It reports whether
// there is one, so that the query is built again, also when another request
// learned it meanwhile. A permission or a transient error has another text and teaches
// nothing, and an answer teaches nothing about a field it was not asked for.
func (c *client) learnMissing(query string, err error) bool {
	var gqlErr *GraphQLError
	if !errors.As(err, &gqlErr) {
		return false
	}
	learned := false
	for _, msg := range gqlErr.Messages {
		if m := missingFieldRE.FindStringSubmatch(msg); m != nil {
			learned = (selects(query, m[1]) && c.markMissing(m[2], m[1])) || learned
		} else if m := missingTypeRE.FindStringSubmatch(msg); m != nil {
			for _, f := range optionalFields()[m[1]] {
				learned = (selects(query, m[1]) && c.markMissing(m[1], f)) || learned
			}
		}
	}
	return learned
}

// selects reports whether query names word as a whole word.
func selects(query, word string) bool {
	return slices.Contains(strings.FieldsFunc(query, func(r rune) bool {
		return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), word)
}

// markMissing remembers an optional field as missing; false when it is not an
// optional field.
func (c *client) markMissing(typ, field string) bool {
	for _, f := range optionalFields()[typ] {
		if f != field {
			continue
		}
		c.schemaMu.Lock()
		defer c.schemaMu.Unlock()
		if c.missing == nil {
			c.missing = map[[2]string]bool{}
		}
		c.missing[[2]string{typ, field}] = true
		return true
	}
	return false
}

func (c *client) isMissing(typ, field string) bool {
	c.schemaMu.Lock()
	defer c.schemaMu.Unlock()
	return c.missing[[2]string{typ, field}]
}

// graphqlOptional runs the query that build makes for the fields the server is
// known to have. When the server answers that an optional field does not exist
// (its schema could not be read, or an older answer is stale), it builds and
// asks once more without it.
func (c *client) graphqlOptional(ctx context.Context, build func() string, vars map[string]any, out any) error {
	query := build()
	return c.graphqlOptionalPage(ctx, &query, build, vars, out)
}

// graphqlOptionalPage is graphqlOptional for a query that several pages share:
// it replaces *query only when the server taught something.
func (c *client) graphqlOptionalPage(ctx context.Context, query *string, build func() string, vars map[string]any, out any) error {
	err := c.graphql(ctx, *query, vars, out)
	if !c.learnMissing(*query, err) {
		return err
	}
	*query = build()
	return c.graphql(ctx, *query, vars, out)
}
