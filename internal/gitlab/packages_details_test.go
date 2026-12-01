package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

func getPackage(t *testing.T, introspect string, body func(gqlRequest) string) (model.PackageDetails, []gqlRequest, error) {
	t.Helper()
	var reqs []gqlRequest
	c := registryServer(t, introspect, &reqs, body)
	d, err := c.GetPackage(context.Background(), pkgGID)
	return d, reqs, err
}

func TestGetPackageVersionsNewestFirst(t *testing.T) {
	d, reqs, err := getPackage(t, "", fixtureBody(t, "package_details.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 || reqs[0].Variables["id"] != pkgGID || !strings.Contains(reqs[0].Query, "versions(first: 100)") ||
		!strings.Contains(reqs[0].Query, "packageFiles(first: 100)") {
		t.Fatalf("requests %+v", reqs)
	}
	var got []string
	for _, v := range d.Versions {
		got = append(got, v.Version)
	}
	// The server lists the others oldest first and without the package itself.
	if strings.Join(got, ",") != "1.2.0,1.1.0,1.0.0" || d.Versions[0].ID != pkgGID || d.MoreVersions || d.MoreFiles {
		t.Fatalf("versions %v, %+v", got, d)
	}
	checkProjectPackage(t, d.Package)
	if len(d.Files) != 3 || d.Files[1].ID != 8000002 || d.Files[1].Name != "app-cli_1.2.0_linux_amd64.tar.gz" ||
		d.Files[1].Size != 4935480 || d.Files[1].SHA256 != strings.Repeat("1b", 32) || d.Files[1].Channel != "stable" {
		t.Fatalf("files %+v", d.Files)
	}
}

func TestGetPackageKeepsMalformedSHA(t *testing.T) {
	f := func(id int, sha string) string {
		return `{"id":"gid://gitlab/Packages::PackageFile/` + strconv.Itoa(id) + `","fileName":"a.whl","size":"5","fileSha256":` + jsonString(sha) + `,"fileMetadata":null}`
	}
	upper := strings.Repeat("AB", 32)
	body := `{"data":{"package":{"id":"` + pkgGID + `","name":"x","packageFiles":{"pageInfo":{"hasNextPage":true},"nodes":[` +
		strings.Join([]string{f(1, " "+upper+"\n"), f(2, "not-a-hash"), f(3, ""), f(4, "abc"), f(5, "\u001b]52;c;QQ==\u0007"), f(6, strings.Repeat("é", 200))}, ",") + `]}}}}`
	d, _, err := getPackage(t, "", constBody(body))
	if err != nil || len(d.Files) != 6 || !d.MoreFiles {
		t.Fatalf("%+v %v", d, err)
	}
	want := []string{strings.ToLower(upper), "not-a-hash", "", "abc"}
	for i, f := range d.Files[:4] {
		if f.SHA256 != want[i] {
			t.Errorf("file %d sha %q, want %q", f.ID, f.SHA256, want[i])
		}
	}
	if osc := d.Files[4].SHA256; osc == "" || strings.ContainsAny(osc, "\x1b\x07") {
		t.Errorf("escape sequence kept or lost: %q", osc)
	}
	if long := d.Files[5].SHA256; len(long) > 128 || len(long) < 127 || !utf8.ValidString(long) {
		t.Errorf("long value: %d bytes, valid %v", len(long), utf8.ValidString(long))
	}
}

func TestGetPackageFilesAndChannel(t *testing.T) {
	body := `{"data":{"package":{"id":"` + pkgGID + `","name":"x","packageFiles":{"pageInfo":{"hasNextPage":false},"nodes":[
	 {"id":"gid://gitlab/Packages::PackageFile/1","fileName":"c.tgz","size":"-9","fileMetadata":{"channel":"beta\u001b[2J"}},
	 {"id":"gid://gitlab/Packages::PackageFile/2","fileName":"d.tgz","size":"x","fileMetadata":{"channel":""}},
	 {"id":"gid://gitlab/Packages::PackageFile/2x","fileName":"e.tgz","size":"1"},
	 {"id":"gid://gitlab/Project/3","fileName":"f.tgz","size":"1"}]}}}}`
	d, _, err := getPackage(t, "", constBody(body))
	if err != nil || len(d.Files) != 2 {
		t.Fatalf("%+v %v", d.Files, err)
	}
	if want := textsafe.Ident("beta\u001b[2J"); want == "" || strings.ContainsRune(want, 0x1b) || d.Files[0].Channel != want || d.Files[0].Size != 0 ||
		d.Files[1].Channel != "stable" || d.Files[1].Size != 0 {
		t.Fatalf("%+v", d.Files)
	}
}

func versionNode(id int, ver string, at time.Time) string {
	return `{"id":"gid://gitlab/Packages::Generic::Package/` + strconv.Itoa(id) + `","version":"` + ver + `","createdAt":"` + at.Format(time.RFC3339) + `"}`
}

func versionsBody(self string, selfAt time.Time, nodes []string, more bool) string {
	return `{"data":{"package":{"id":"` + pkgGID + `","name":"x","version":"` + self + `","createdAt":"` + selfAt.Format(time.RFC3339) +
		`","versions":{"pageInfo":{"hasNextPage":` + strconv.FormatBool(more) + `},"nodes":[` + strings.Join(nodes, ",") + `]}}}}`
}

func TestGetPackageVersionCaps(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var vs []string
	for i := range packagesPageSize + 1 { // 101 others, all newer than the package
		vs = append(vs, versionNode(100+i, "v"+strconv.Itoa(i), base.Add(time.Duration(i+1)*time.Hour)))
	}
	vs = append(vs, `{"id":"gid://gitlab/Project/9","version":"bad"}`)
	d, _, err := getPackage(t, "", constBody(versionsBody("self", base, vs, false)))
	if err != nil || len(d.Versions) != packagesPageSize || !d.MoreVersions {
		t.Fatalf("%d versions, more %v, err %v", len(d.Versions), d.MoreVersions, err)
	}
	if last := d.Versions[len(d.Versions)-1]; last.Version != "self" || last.ID != pkgGID {
		t.Fatalf("the opened package was cut: last is %+v", last)
	}
	if first := d.Versions[0].Version; first != "v"+strconv.Itoa(packagesPageSize) {
		t.Fatalf("the newest version was cut: first is %s", first)
	}
	for _, v := range d.Versions {
		if v.Version == "bad" {
			t.Fatalf("kept %+v", v)
		}
	}
}

func TestGetPackageVersionsDedupeAndTies(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	vs := []string{
		versionNode(9, "nine", at), versionNode(100, "hundred", at), versionNode(10, "ten", at),
		versionNode(10, "ten-again", at), versionNode(7000003, "self-again", at.Add(time.Hour)), versionNode(2, "old", at.Add(-time.Hour)),
	}
	d, _, err := getPackage(t, "", constBody(versionsBody("self", at, vs, false)))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range d.Versions {
		got = append(got, v.Version)
	}
	// Equal times: the higher numeric id first (self is 7000003); repeated ids are dropped.
	if strings.Join(got, ",") != "self,hundred,ten,nine,old" || d.MoreVersions {
		t.Fatalf("versions %v more %v", got, d.MoreVersions)
	}
}

func TestGetPackageFileCap(t *testing.T) {
	var fs []string
	for i := range packagesPageSize + 4 {
		fs = append(fs, `{"id":"gid://gitlab/Packages::PackageFile/`+strconv.Itoa(i+1)+`","fileName":"f","size":"1"}`)
	}
	body := `{"data":{"package":{"id":"` + pkgGID + `","name":"x","packageFiles":{"pageInfo":{"hasNextPage":false},"nodes":[` + strings.Join(fs, ",") + `]}}}}`
	d, _, err := getPackage(t, "", constBody(body))
	if err != nil || len(d.Files) != packagesPageSize || !d.MoreFiles {
		t.Fatalf("%d files, more %v, err %v", len(d.Files), d.MoreFiles, err)
	}
}

func TestGetPackageRejectsForeignAndMissing(t *testing.T) {
	var reqs []gqlRequest
	c := registryServer(t, "", &reqs, constBody(`{"data":{"package":null}}`))
	for _, id := range []string{
		"", "70", "gid://gitlab/Project/1", "gid://gitlab/Packages::Generic::Package/", "gid://gitlab/Packages::Generic::Package/12abc",
		"gid://gitlab/Packages::Generic::Package/1/../2", "gid://gitlab/Packages::Generic::Package/" + strings.Repeat("9", 30), "x\x1b[2J",
	} {
		if _, err := c.GetPackage(context.Background(), id); !errors.Is(err, ErrNotFound) {
			t.Errorf("id %q: err %v, want not found", id, err)
		}
	}
	if len(reqs) != 0 {
		t.Fatalf("sent %d requests", len(reqs))
	}
	if _, err := c.GetPackage(context.Background(), pkgGID); !errors.Is(err, ErrNotFound) || len(reqs) != 1 {
		t.Fatalf("missing package: err %v, %d requests", err, len(reqs))
	}
}

func TestGetPackageOlderServerAndErrors(t *testing.T) {
	old := `{"data":{"__type":{"fields":[{"name":"id"},{"name":"name"}]}}}`
	d, reqs, err := getPackage(t, old, fixtureBody(t, "package_details.json"))
	if err != nil || len(d.Files) != 3 || len(reqs) != 1 {
		t.Fatalf("%+v %v %d", d, err, len(reqs))
	}
	for _, s := range []string{"fileSha256", "fileMetadata", "statusMessage", "pipelines", "tags"} {
		if strings.Contains(reqs[0].Query, s) {
			t.Errorf("narrow query still selects %s", s)
		}
	}
	_, reqs, err = getPackage(t, "", constBody(`{"errors":[{"message":"Internal server error"}]}`))
	var gqlErr *GraphQLError
	if !errors.As(err, &gqlErr) || len(reqs) != 1 {
		t.Fatalf("err %v, requests %d", err, len(reqs))
	}
}

func typeJSON(types map[string][]string, name string) string {
	fields, known := types[name]
	if !known {
		return "null"
	}
	var fs []string
	for _, f := range fields {
		fs = append(fs, `{"name":"`+f+`"}`)
	}
	return `{"fields":[` + strings.Join(fs, ",") + `]}`
}

// typedAnswer answers a single-type or an aliased batch introspection.
func typedAnswer(req gqlRequest, types map[string][]string) string {
	if name, ok := req.Variables["t"].(string); ok {
		return `{"data":{"__type":` + typeJSON(types, name) + `}}`
	}
	parts := batchNameRE.FindAllStringSubmatch(req.Query, -1)
	var out []string
	for _, m := range parts {
		out = append(out, `"`+m[1]+`":`+typeJSON(types, m[2]))
	}
	return `{"data":{` + strings.Join(out, ",") + `}}`
}

// typedServer answers introspection per type name (the "t" variable) and any
// other request with body, so a query that reads fields from the wrong type
// gets the wrong answer.
func typedServer(t *testing.T, types map[string][]string, reqs *[]gqlRequest, body string) Client {
	t.Helper()
	return traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if !strings.Contains(req.Query, "__type") {
			*reqs = append(*reqs, req)
			_, _ = w.Write([]byte(body))
			return
		}
		_, _ = w.Write([]byte(typedAnswer(req, types)))
	})
}

func TestGetPackageReadsEachTypeItsOwnFields(t *testing.T) {
	var reqs []gqlRequest
	c := typedServer(t, map[string][]string{
		"Package":            {"status", "tags"},
		"PackageDetailsType": {"statusMessage", "pipelines"},
		"PackageFile":        {"fileMetadata"},
		"HelmFileMetadata":   {"channel"},
	}, &reqs, `{"data":{"package":null}}`)
	_, _ = c.GetPackage(context.Background(), pkgGID)
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	q := reqs[0].Query
	for _, want := range []string{"statusMessage", "pipelines(first: 1)", "fileMetadata { ... on HelmFileMetadata { channel } }"} {
		if !strings.Contains(q, want) {
			t.Errorf("missing %q:\n%s", want, q)
		}
	}
	for _, bad := range []string{"tags {", "fileSha256", "status "} {
		if strings.Contains(q, bad) {
			t.Errorf("selects %q from the wrong type:\n%s", bad, q)
		}
	}
	reqs = nil
	_, _ = c.ListPackages(context.Background(), model.Scope{Path: "a/b"}, ListPackagesOptions{})
	q = reqs[0].Query
	if !strings.Contains(q, "tags {") || strings.Contains(q, "pipelines") || strings.Contains(q, "statusMessage") {
		t.Fatalf("list query reads the wrong type:\n%s", q)
	}
}

func TestGetPackageHelmFragmentNeedsTheType(t *testing.T) {
	for name, tc := range map[string]struct {
		types map[string][]string
		want  bool
	}{
		"type unknown": {types: map[string][]string{"PackageFile": {"fileSha256", "fileMetadata"}}},
		"no channel":   {types: map[string][]string{"PackageFile": {"fileSha256", "fileMetadata"}, "HelmFileMetadata": {"other"}}},
		"known":        {types: map[string][]string{"PackageFile": {"fileSha256", "fileMetadata"}, "HelmFileMetadata": {"channel"}}, want: true},
		"unreadable":   {want: true}, // else a beta chart would look stable
	} {
		var reqs []gqlRequest
		c := typedServer(t, tc.types, &reqs, `{"data":{"package":null}}`)
		_, _ = c.GetPackage(context.Background(), pkgGID)
		if len(reqs) != 1 || strings.Contains(reqs[0].Query, "HelmFileMetadata") != tc.want {
			t.Errorf("%s: fragment selected must be %v:\n%v", name, tc.want, reqs)
		}
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
