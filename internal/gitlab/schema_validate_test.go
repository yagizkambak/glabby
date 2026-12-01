package gitlab

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2"
	gqlast "github.com/vektah/gqlparser/v2/ast"
)

// The vendored schema is dumped by scripts/dump-schema.sh. Refresh it when a
// query starts using a field the dump does not have.
const (
	schemaEE = "testdata/schema/gitlab.com.graphql"
	// schemaCE is an optional dump of a Community Edition instance; the "none"
	// MR variant is validated against it when the file exists.
	schemaCE = "testdata/schema/ce.graphql"
)

func loadSchema(t *testing.T, path string) *gqlast.Schema {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	s, gerr := gqlparser.LoadSchema(&gqlast.Source{Name: path, Input: string(src)})
	if gerr != nil {
		t.Fatalf("load %s: %v", path, gerr)
	}
	return s
}

func validate(t *testing.T, schema *gqlast.Schema, query string) {
	t.Helper()
	if _, errs := gqlparser.LoadQueryWithRules(schema, query, nil); len(errs) > 0 {
		t.Errorf("query does not validate: %v", errs)
	}
}

func mrQuery(all bool) string {
	q, _ := buildMRQuery(func(string) bool { return all })
	return q
}

func runnersTemplate(all bool) string {
	return buildRunnersQuery(func(string) bool { return all })
}

func TestQueriesValidateAgainstSchema(t *testing.T) {
	schema := loadSchema(t, schemaEE)
	queries := map[string]string{
		"pipelinesQuery":       pipelinesQuery,
		"graphQuery":           graphQuery,
		"projectJobsQuery":     projectJobsQuery,
		"schedulesQuery":       schedulesQuery,
		"environments/all":     buildEnvironmentsQuery(deploymentStatuses),
		"environments/success": buildEnvironmentsQuery([]string{"SUCCESS"}),
		"pipelineInputsQuery":  pipelineInputsQuery,
		"jobArtifactsQuery":    jobArtifactsQuery,
		"serverInfoQuery":      serverInfoQuery,
		// typeFieldsQuery uses __type; gqlparser adds the introspection fields
		// to the loaded schema, so it validates like any other query.
		"typeFieldsQuery":         typeFieldsQuery,
		"mergeRequests/all":       mrQuery(true),
		"mergeRequests/none":      mrQuery(false),
		"runners/all":             runnersTemplate(true),
		"runners/none":            runnersTemplate(false),
		"repositories/project":    buildRepositoriesQuery(false, true),
		"repositories/projectOld": buildRepositoriesQuery(false, false),
		"repositories/group":      buildRepositoriesQuery(true, true),
		"tags/all":                buildTagsQuery(func(string) bool { return true }),
		"tags/none":               buildTagsQuery(func(string) bool { return false }),
		"packages/project":        buildPackagesQuery(false, func(string) bool { return true }),
		"packages/group":          buildPackagesQuery(true, func(string) bool { return true }),
		"packages/none":           buildPackagesQuery(false, func(string) bool { return false }),
		"package/all":             buildPackageQuery(func(string) bool { return true }, packageFileFields{true, true}),
		"package/sha":             buildPackageQuery(func(string) bool { return true }, packageFileFields{sha256: true}),
		"package/none":            buildPackageQuery(func(string) bool { return false }, packageFileFields{}),
	}
	for name, q := range queries {
		t.Run(name, func(t *testing.T) { validate(t, schema, q) })
	}
}

// covered maps every query constant to the validation case that exercises it.
// TestEveryQueryIsValidated fails when the package gains one that is not here.
var covered = map[string]bool{
	"pipelinesQuery": true, "graphQuery": true, "projectJobsQuery": true,
	"schedulesQuery": true, "environmentsQueryTemplate": true, "pipelineInputsQuery": true, "jobArtifactsQuery": true,
	"serverInfoQuery": true,
	"typeFieldsQuery": true, "mergeRequestsQueryTemplate": true, "runnersQueryTemplate": true,
	"repositoriesQueryTemplate": true, "tagsQueryTemplate": true,
	"packagesQueryTemplate": true, "packageQueryTemplate": true,
}

func TestEveryQueryIsValidated(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			checkQueryNode(t, fset, name, f, n)
			return true
		})
	}
}

// checkQueryNode reports query declarations missing from covered and inline GraphQL literals.
func checkQueryNode(t *testing.T, fset *token.FileSet, name string, f *ast.File, n ast.Node) {
	t.Helper()
	switch n := n.(type) {
	case *ast.ValueSpec:
		for _, id := range n.Names {
			if (strings.HasSuffix(id.Name, "Query") || strings.HasSuffix(id.Name, "QueryTemplate")) && !covered[id.Name] {
				t.Errorf("%s: %s is not validated against the schema; add it to TestQueriesValidateAgainstSchema and covered", name, id.Name)
			}
		}
	case *ast.BasicLit:
		if isGraphQLLiteral(n) && !constLiteral(f, n) {
			// Inline literals must be named constants to be covered.
			t.Errorf("%s: inline GraphQL literal at %v is not a named *Query constant", name, fset.Position(n.Pos()))
		}
	}
}

// isGraphQLLiteral reports whether lit is a raw string starting a query or mutation.
func isGraphQLLiteral(lit *ast.BasicLit) bool {
	if lit.Kind != token.STRING || !strings.HasPrefix(lit.Value, "`") {
		return false
	}
	body := strings.TrimSpace(strings.Trim(lit.Value, "`"))
	return strings.HasPrefix(body, "query") || strings.HasPrefix(body, "mutation")
}

// constLiteral reports whether lit is the value of a top-level const.
func constLiteral(f *ast.File, lit *ast.BasicLit) bool {
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, sp := range g.Specs {
			for _, v := range sp.(*ast.ValueSpec).Values {
				if v == ast.Expr(lit) {
					return true
				}
			}
		}
	}
	return false
}

func TestMergeRequestQueryValidatesAgainstCE(t *testing.T) {
	if _, err := os.Stat(schemaCE); err != nil {
		t.Skip("no CE schema dump at " + schemaCE + "; run scripts/dump-schema.sh <ce-host> " + schemaCE)
	}
	validate(t, loadSchema(t, schemaCE), mrQuery(false))
}
