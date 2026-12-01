package gitlab

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

var fullSchema = map[string][]string{
	"Package":                {"status", "tags"},
	"PackageDetailsType":     {"statusMessage", "pipelines"},
	"PackageFile":            {"fileSha256", "fileMetadata"},
	"HelmFileMetadata":       {"channel"},
	"Project":                {"containerRegistryEnabled"},
	"ContainerRepositoryTag": {"name", "digest", "publishedAt"},
}

// countingServer answers introspection from types (single or batched) and any
// other request with body, counting both kinds. asked records the type names of
// every introspection request.
func countingServer(t *testing.T, types map[string][]string, body string, introspectionErr bool) (c Client, intro, queries *atomic.Int32, asked *[][]string) {
	t.Helper()
	intro, queries = new(atomic.Int32), new(atomic.Int32)
	asked = new([][]string)
	c = traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if !strings.Contains(req.Query, "__type") {
			queries.Add(1)
			_, _ = w.Write([]byte(body))
			return
		}
		intro.Add(1)
		var names []string
		for _, m := range batchNameRE.FindAllStringSubmatch(req.Query, -1) {
			names = append(names, m[2])
		}
		*asked = append(*asked, names)
		if introspectionErr {
			_, _ = w.Write([]byte(`{"errors":[{"message":"introspection disabled"}]}`))
			return
		}
		_, _ = w.Write([]byte(typedAnswer(req, types)))
	})
	return c, intro, queries, asked
}

func TestGetPackageColdRequestCount(t *testing.T) {
	c, intro, queries, asked := countingServer(t, fullSchema, `{"data":{"package":null}}`, false)
	_, _ = c.GetPackage(context.Background(), pkgGID)
	if intro.Load() != 1 || queries.Load() != 1 {
		t.Fatalf("introspections %d, queries %d, want 1 and 1", intro.Load(), queries.Load())
	}
	if got := len((*asked)[0]); got != 4 {
		t.Fatalf("batch asked %v, want 4 types", (*asked)[0])
	}
}

func TestGetPackageAfterListNoIntrospection(t *testing.T) {
	c, intro, queries, _ := countingServer(t, fullSchema, `{"data":{"project":null,"package":null}}`, false)
	_, _ = c.ListPackages(context.Background(), model.Scope{Path: "a/b"}, ListPackagesOptions{})
	_, _ = c.GetPackage(context.Background(), pkgGID)
	if intro.Load() != 1 || queries.Load() != 2 {
		t.Fatalf("introspections %d, queries %d, want 1 and 2", intro.Load(), queries.Load())
	}
}

func TestListImageTagsAfterReposRequestCount(t *testing.T) {
	c, intro, queries, _ := countingServer(t, fullSchema, `{"data":{"project":null}}`, false)
	_, _ = c.ListImageRepositories(context.Background(), model.Scope{Path: "g/p"}, "", "")
	_, _ = c.ListImageTags(context.Background(), repoGID, ListTagsOptions{})
	if intro.Load() != 1 || queries.Load() != 2 {
		t.Fatalf("introspections %d, queries %d, want 1 and 2", intro.Load(), queries.Load())
	}
}

func TestTypeFieldsManyUnknownType(t *testing.T) {
	c, intro, _, _ := countingServer(t, map[string][]string{"Known": {"a"}}, `{}`, false)
	cl := raw(c)
	cl.typeFieldsMany(context.Background(), "Known", "Nope")
	if f, ok := cl.typeFields(context.Background(), "Nope"); ok || f != nil {
		t.Fatalf("unknown type: %v %v, want no fields", f, ok)
	}
	if f, ok := cl.typeFields(context.Background(), "Known"); !ok || !f["a"] {
		t.Fatalf("known type: %v %v", f, ok)
	}
	cl.typeFieldsMany(context.Background(), "Known", "Nope")
	if intro.Load() != 1 {
		t.Fatalf("introspections = %d, want 1 (null is cached)", intro.Load())
	}
}

func TestTypeFieldsManyOnlyAsksUncached(t *testing.T) {
	c, intro, _, asked := countingServer(t, fullSchema, `{}`, false)
	cl := raw(c)
	ctx := context.Background()
	cl.typeFieldsMany(ctx, "Package", "PackageFile", "Package")
	cl.typeFieldsMany(ctx, "Package", "PackageFile", "HelmFileMetadata")
	cl.typeFieldsMany(ctx, "Package", "HelmFileMetadata")
	if intro.Load() != 2 {
		t.Fatalf("introspections = %d, want 2", intro.Load())
	}
	if len((*asked)[0]) != 2 || len((*asked)[1]) != 1 || (*asked)[1][0] != "HelmFileMetadata" {
		t.Fatalf("asked %v", *asked)
	}
}

func TestTypeFieldsManyErrorFallsBack(t *testing.T) {
	// A refused batch is not cached; GetPackage falls back per type, each
	// single answer (also an error) being cached on its own.
	c, intro, queries, _ := countingServer(t, nil, `{"data":{"package":null}}`, true)
	_, _ = c.GetPackage(context.Background(), pkgGID)
	cl := raw(c)
	if len(cl.schema) != 3 {
		t.Fatalf("cached %d types after a failed batch", len(cl.schema))
	}
	if queries.Load() != 1 {
		t.Fatalf("queries %d, want 1 (full query after the fallback)", queries.Load())
	}
	n := intro.Load()
	if _, ok := cl.typeFields(context.Background(), "Package"); ok || intro.Load() != n+1 {
		t.Fatalf("ok %v, introspections %d -> %d", ok, n, intro.Load())
	}
	if _, ok := cl.typeFields(context.Background(), "Package"); ok || intro.Load() != n+1 {
		t.Fatal("single failure not cached for schemaRetry")
	}
}

func TestTypeFieldsManySingleErrorCached(t *testing.T) {
	c, intro, _, _ := countingServer(t, nil, `{}`, true)
	cl := raw(c)
	cl.typeFieldsMany(context.Background(), "Package")
	cl.typeFieldsMany(context.Background(), "Package")
	if intro.Load() != 1 {
		t.Fatalf("introspections = %d, want 1", intro.Load())
	}
}

func TestTypeFieldsConcurrentOneRequest(t *testing.T) {
	c, intro, _, _ := countingServer(t, fullSchema, `{}`, false)
	cl := raw(c)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() { defer wg.Done(); cl.typeFields(context.Background(), "Package") }()
		go func() { defer wg.Done(); cl.typeFieldsMany(context.Background(), "Package") }()
	}
	wg.Wait()
	if intro.Load() != 1 {
		t.Fatalf("introspections = %d, want 1", intro.Load())
	}
}

func TestTypeFieldsManyCancelledCachesNothing(t *testing.T) {
	c, _, _, _ := countingServer(t, fullSchema, `{}`, false)
	cl := raw(c)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cl.typeFieldsMany(ctx, "Package", "PackageFile")
	cl.schemaMu.Lock()
	defer cl.schemaMu.Unlock()
	if len(cl.schemaFlight) != 0 || len(cl.schema) != 0 {
		t.Fatalf("flight %d, cache %d, want both empty", len(cl.schemaFlight), len(cl.schema))
	}
}
