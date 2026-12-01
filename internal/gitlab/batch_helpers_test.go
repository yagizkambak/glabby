package gitlab

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

var batchNameRE = regexp.MustCompile(`(t\d+): __type\(name: "([^"]+)"\)`)

// batchAnswer turns a single-type introspection answer into the answer to
// query: unchanged for a plain __type query, else every alias gets the same
// type (errors and empty answers pass through).
func batchAnswer(t *testing.T, query, single string) string {
	t.Helper()
	aliases := batchNameRE.FindAllStringSubmatch(query, -1)
	if len(aliases) == 0 {
		return single
	}
	var doc struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(single), &doc); err != nil || doc.Data == nil {
		return single
	}
	var out []string
	for _, a := range aliases {
		out = append(out, `"`+a[1]+`":`+string(doc.Data["__type"]))
	}
	return `{"data":{` + strings.Join(out, ",") + `}}`
}

// raw returns the client behind the error-bounding wrapper.
func raw(c Client) *client {
	bc, ok := c.(boundClient)
	if !ok {
		panic("not a boundClient")
	}
	return bc.c
}
