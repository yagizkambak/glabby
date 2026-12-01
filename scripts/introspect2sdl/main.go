// Command introspect2sdl converts a GraphQL introspection response (JSON on
// stdin) into schema SDL on stdout. It exists only for scripts/dump-schema.sh
// and uses the standard library alone.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

type typeRef struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	OfType *typeRef `json:"ofType"`
}

type inputValue struct {
	Name         string  `json:"name"`
	Type         typeRef `json:"type"`
	DefaultValue *string `json:"defaultValue"`
}

type field struct {
	Name string       `json:"name"`
	Args []inputValue `json:"args"`
	Type typeRef      `json:"type"`
}

type fullType struct {
	Kind          string                  `json:"kind"`
	Name          string                  `json:"name"`
	Fields        []field                 `json:"fields"`
	InputFields   []inputValue            `json:"inputFields"`
	Interfaces    []typeRef               `json:"interfaces"`
	EnumValues    []struct{ Name string } `json:"enumValues"`
	PossibleTypes []typeRef               `json:"possibleTypes"`
}

type directive struct {
	Name      string       `json:"name"`
	Locations []string     `json:"locations"`
	Args      []inputValue `json:"args"`
}

type response struct {
	Data struct {
		Schema struct {
			QueryType        *typeRef    `json:"queryType"`
			MutationType     *typeRef    `json:"mutationType"`
			SubscriptionType *typeRef    `json:"subscriptionType"`
			Types            []fullType  `json:"types"`
			Directives       []directive `json:"directives"`
		} `json:"__schema"`
	} `json:"data"`
}

func (t typeRef) String() string {
	switch t.Kind {
	case "NON_NULL":
		return t.OfType.String() + "!"
	case "LIST":
		return "[" + t.OfType.String() + "]"
	}
	return t.Name
}

func args(a []inputValue) string {
	if len(a) == 0 {
		return ""
	}
	parts := make([]string, len(a))
	for i, v := range a {
		parts[i] = v.String()
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func (v inputValue) String() string {
	s := v.Name + ": " + v.Type.String()
	if v.DefaultValue != nil {
		s += " = " + *v.DefaultValue
	}
	return s
}

func main() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		fail(err)
	}
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		fail(err)
	}
	s := r.Data.Schema
	if s.QueryType == nil {
		fail(fmt.Errorf("no __schema in input"))
	}
	var b strings.Builder
	b.WriteString("schema {\n  query: " + s.QueryType.Name + "\n")
	if s.MutationType != nil {
		b.WriteString("  mutation: " + s.MutationType.Name + "\n")
	}
	if s.SubscriptionType != nil {
		b.WriteString("  subscription: " + s.SubscriptionType.Name + "\n")
	}
	b.WriteString("}\n\n")
	sort.Slice(s.Types, func(i, j int) bool { return s.Types[i].Name < s.Types[j].Name })
	for _, t := range s.Types {
		if strings.HasPrefix(t.Name, "__") {
			continue
		}
		writeType(&b, t)
	}
	for _, d := range s.Directives {
		switch d.Name {
		case "skip", "include", "deprecated", "specifiedBy", "oneOf":
			continue
		}
		fmt.Fprintf(&b, "directive @%s%s on %s\n\n", d.Name, args(d.Args), strings.Join(d.Locations, " | "))
	}
	fmt.Print(b.String())
}

// emptyType reports whether t is a kind that must have members but has none
// (such a type is omitted from the SDL).
func emptyType(t fullType) bool {
	switch t.Kind {
	case "OBJECT", "INTERFACE":
		return len(t.Fields) == 0
	case "INPUT_OBJECT":
		return len(t.InputFields) == 0
	case "ENUM":
		return len(t.EnumValues) == 0
	}
	return false
}

func writeType(b *strings.Builder, t fullType) {
	if emptyType(t) {
		return
	}
	switch t.Kind {
	case "SCALAR":
		writeScalar(b, t)
	case "OBJECT", "INTERFACE":
		writeObject(b, t)
	case "INPUT_OBJECT":
		fmt.Fprintf(b, "input %s {\n", t.Name)
		for _, f := range t.InputFields {
			fmt.Fprintf(b, "  %s\n", f)
		}
		b.WriteString("}\n\n")
	case "ENUM":
		fmt.Fprintf(b, "enum %s {\n", t.Name)
		for _, v := range t.EnumValues {
			fmt.Fprintf(b, "  %s\n", v.Name)
		}
		b.WriteString("}\n\n")
	case "UNION":
		names := make([]string, len(t.PossibleTypes))
		for i, p := range t.PossibleTypes {
			names[i] = p.Name
		}
		fmt.Fprintf(b, "union %s = %s\n\n", t.Name, strings.Join(names, " | "))
	}
}

// writeScalar writes a custom scalar; the built-in ones are omitted.
func writeScalar(b *strings.Builder, t fullType) {
	switch t.Name {
	case "String", "Int", "Float", "Boolean", "ID":
		return
	}
	fmt.Fprintf(b, "scalar %s\n\n", t.Name)
}

// writeObject writes an object or interface type with its fields.
func writeObject(b *strings.Builder, t fullType) {
	kw := "type"
	if t.Kind == "INTERFACE" {
		kw = "interface"
	}
	fmt.Fprintf(b, "%s %s", kw, t.Name)
	if len(t.Interfaces) > 0 {
		names := make([]string, len(t.Interfaces))
		for i, in := range t.Interfaces {
			names[i] = in.Name
		}
		b.WriteString(" implements " + strings.Join(names, " & "))
	}
	b.WriteString(" {\n")
	for _, f := range t.Fields {
		fmt.Fprintf(b, "  %s%s: %s\n", f.Name, args(f.Args), f.Type)
	}
	b.WriteString("}\n\n")
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "introspect2sdl:", err)
	os.Exit(1)
}
