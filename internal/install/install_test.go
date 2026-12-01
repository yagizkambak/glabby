package install

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

const (
	testHost = "gitlab.corp:8443"
	testBase = "https://gitlab.corp:8443/api/v4/projects/42/packages"
)

func pkg(typ, name, version string) model.Package {
	return model.Package{Type: typ, Name: name, Version: version, ProjectID: 42, ProjectPath: "acme/team/app"}
}

var testFile = &model.PackageFile{ID: 7, Name: "tool-1.0.tgz", Channel: "stable"}

func f(label, text string) Form  { return Form{Label: label, Text: text} }
func fn(label, text string) Form { return Form{Label: label, Text: text, Note: registryNote} }

// fs is a snippet form: drawn behind its target file, not behind "$ ".
func fs(label, target, text string) Form {
	return Form{Label: label, Text: text, Note: registryNote, Target: target}
}

func TestPackageCommands(t *testing.T) {
	tests := []struct {
		p    model.Package
		want []Form
	}{
		{pkg("npm", "left-pad", "1.3.0"), []Form{
			f("npm", "npm install left-pad@1.3.0 --registry="+testBase+"/npm/"),
		}},
		{pkg("npm", "@acme/left-pad", "1.3.0-rc.1+b5"), []Form{
			f("npm", "npm install @acme/left-pad@1.3.0-rc.1+b5 --@acme:registry="+testBase+"/npm/"),
		}},
		{pkg("nuget", "Acme.Tool", "2.0.1.4"), []Form{
			f("dotnet", "dotnet add package Acme.Tool --version 2.0.1.4 --source "+testBase+"/nuget/index.json"),
		}},
		{pkg("maven", "com/acme/app", "1.0-SNAPSHOT"), []Form{
			fs("maven", "pom.xml", "<dependency><groupId>com.acme</groupId><artifactId>app</artifactId><version>1.0-SNAPSHOT</version></dependency>"),
			fs("gradle", "build.gradle", `implementation( "com.acme:app:1.0-SNAPSHOT" )`),
		}},
		{pkg("pypi", "acme-tool", "1.2.3rc1.post2"), []Form{
			f("pip", `PIP_INDEX_URL="https://__token__:$GITLAB_TOKEN@gitlab.corp:8443/api/v4/projects/42/packages/pypi/simple" pip install --only-binary=:all: acme-tool==1.2.3rc1.post2`),
		}},
		{pkg("composer", "acme/tool", "1.0.0"), []Form{fn("composer", "composer require acme/tool:1.0.0")}},
		{pkg("conan", "zlib", "1.3"), []Form{fn("conan", "conan install --requires=zlib/1.3 -r gitlab")}},
		{pkg("helm", "chart", "v0.4.0"), []Form{
			f("helm", "helm pull chart --version v0.4.0 --repo "+testBase+"/helm/stable"),
		}},
		{pkg("golang", "gitlab.corp/acme/tool", "v1.2.3+incompatible"), []Form{{Label: "go", Text: "go get gitlab.corp/acme/tool@v1.2.3+incompatible", Note: "set GOPRIVATE=gitlab.corp first"}}},
		{pkg("cargo", "serde", "1.0.0"), []Form{fn("cargo", "cargo add serde@1.0.0 --registry gitlab")}},
		{pkg("generic", "tool", "1.0"), []Form{
			f("curl", `printf 'user = "__token__:%s"\n' "$GITLAB_TOKEN" | curl -fL -K - -o tool-1.0-tool-1.0.tgz `+testBase+"/generic/tool/1.0/tool-1.0.tgz"),
		}},
		{pkg("terraform_module", "vpc/aws", "3.1.0"), []Form{
			{Label: "terraform", Target: "main.tf", Text: "source = \"gitlab.corp:8443/acme/vpc/aws\"\nversion = \"3.1.0\""},
		}},
	}
	for _, tc := range tests {
		got, err := Package(testHost, tc.p, testFile)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.p.Type, tc.p.Name, err)
		}
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.p.Type, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s form %d:\n got %q\nwant %q", tc.p.Type, i, got[i], tc.want[i])
			}
		}
	}
}

func TestPackageVersions(t *testing.T) {
	tests := []struct {
		typ, name string
		good, bad []string
	}{
		{"npm", "a", []string{"1.0.0", "1.0.0-beta.1", "1.0.0+x"}, []string{"1.0", "v1.0.0", "latest", "1.0.0;x", "1.0.0-", "01.0", "1.0.0.0", "^1.0.0", "1.0.0 "}},
		{"cargo", "a", []string{"0.1.0"}, []string{"1", "=1.0.0", "*", "1.0.0/x"}},
		{"helm", "a", []string{"1.0.0", "v1.0.0"}, []string{"vv1.0.0", "1.0", "V1.0.0", "latest"}},
		{"terraform_module", "a/b", []string{"1.0.0"}, []string{"v1.0.0", "1.0", "~> 1.0"}},
		{"nuget", "a", []string{"1.0.0", "1.0.0.1", "1.0.0-rc"}, []string{"1.0", "1.0.0.1.1", "1.*", "[1.0,2.0)"}},
		{"pypi", "a", []string{"1.0", "1", "1.0a1", "1.0.post1", "1.0.dev2", "1.0+local.1", "2.1.0rc3"}, []string{"1.0.zip", "1.0+a.zip", "1.0+a.tar.gz", "1.0+x.whl", "1.0+a.egg", "1!2.0", "1.0 ", "latest", "1.0;x", "1.0.", ".1"}},
		{"golang", "gitlab.corp/a", []string{"v1.0.0", "v2.1.0-rc.1", "v1.0.0+incompatible"}, []string{"1.0.0", "v1.0", "master", "v1.0.0+x", "v1.0.0@x"}},
		{"maven", "a/b", []string{"1.0", "1.0-SNAPSHOT", "2.0.1.RELEASE"}, []string{"1.0+", "latest", "LATEST", "Release", "RELEASE", "latest.integration", "release", "1.+"}},
		{"conan", "a", []string{"1.0", "1.0.0-rc_1", "9"}, []string{"-1", "_1", ".1", "1+x", "1..0", "1/x"}},
		{"composer", "a/b", []string{"1.0.0", "dev-main"}, []string{"-x", "a b"}},
	}
	for _, tc := range tests {
		for _, v := range tc.good {
			if _, err := Package(testHost, pkg(tc.typ, tc.name, v), testFile); err != nil {
				t.Errorf("%s %q refused: %v", tc.typ, v, err)
			}
		}
		for _, v := range tc.bad {
			if _, err := Package(testHost, pkg(tc.typ, tc.name, v), testFile); !errors.Is(err, ErrUnsafe) {
				t.Errorf("%s %q accepted: %v", tc.typ, v, err)
			}
		}
	}
}

func TestPackageNameRules(t *testing.T) {
	bad := []model.Package{
		pkg("golang", "other.corp/a", "v1.0.0"), pkg("golang", "gitlab.corp.evil/a", "v1.0.0"), pkg("golang", "gitlab.corp", "v1.0.0"),
		pkg("composer", "a", "1.0.0"), pkg("composer", "a/b/c", "1.0.0"),
		pkg("terraform_module", "a", "1.0.0"), pkg("terraform_module", "a/b/c", "1.0.0"), pkg("terraform_module", "A/b", "1.0.0"),
		pkg("terraform_module", "a_b/c", "1.0.0"), pkg("terraform_module", "a.b/c", "1.0.0"),
	}
	for _, p := range bad {
		if _, err := Package(testHost, p, testFile); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s %q accepted: %v", p.Type, p.Name, err)
		}
	}
	// terraform needs a dotted host; go compares the host without its port.
	if _, err := Package("gitlab", pkg("terraform_module", "a/b", "1.0.0"), nil); !errors.Is(err, ErrUnsafe) {
		t.Errorf("terraform with a dotless host: %v", err)
	}
	if _, err := Package("gitlab", pkg("golang", "gitlab/a", "v1.0.0"), nil); err != nil {
		t.Errorf("go on a dotless host: %v", err)
	}
}

func TestPackagePlainHostAndIPv6(t *testing.T) {
	for _, h := range []string{"gitlab.com", "gitlab", "10.0.0.5:3000"} {
		if _, err := Package(h, pkg("nuget", "a", "1.0.0"), nil); err != nil {
			t.Errorf("host %q: %v", h, err)
		}
	}
	for _, h := range []string{"[::1]:8080", "[::1]"} {
		if _, err := Package(h, pkg("nuget", "a", "1.0.0"), nil); !errors.Is(err, ErrUnsafe) {
			t.Errorf("IPv6 host %q must be refused: %v", h, err)
		}
	}
}

func TestPackageNoCommand(t *testing.T) {
	_, err := Package(testHost, pkg("rpm", "a", "1"), nil)
	if !errors.Is(err, ErrNoCommand) || err.Error() != "no install command for rpm" {
		t.Errorf("got %v", err)
	}
	_, err = Package(testHost, pkg(strings.Repeat("x", 41), "a", "1"), nil)
	if err == nil || err.Error() != "no install command for this type" {
		t.Errorf("long type: %v", err)
	}
	_, err = Package(testHost, pkg("x$(id)", "a", "1"), nil)
	if !errors.Is(err, ErrNoCommand) || strings.Contains(err.Error(), "$") {
		t.Errorf("hostile type leaked: %v", err)
	}
}

func TestPackagePickFile(t *testing.T) {
	for _, typ := range []string{"generic", "helm"} {
		_, err := Package(testHost, pkg(typ, "a", "1"), nil)
		if !errors.Is(err, ErrPickFile) || err.Error() != "enter to pick a file" {
			t.Errorf("%s: got %v", typ, err)
		}
	}
	if _, err := Package(testHost, pkg("npm", "a", "1.0.0"), nil); err != nil {
		t.Errorf("npm needs no file: %v", err)
	}
}

// TestNoTokenValue: the commands only name $GITLAB_TOKEN, and the package
// has no way to read the environment, files or network.
func TestNoTokenValue(t *testing.T) {
	secret := "glpat" + "-SECRET-VALUE"
	t.Setenv("GITLAB_TOKEN", secret)
	for _, typ := range []string{"pypi", "generic"} {
		forms, err := Package(testHost, pkg(typ, "a", "1.0.0"), testFile)
		if err != nil || !strings.Contains(forms[0].Text, "$GITLAB_TOKEN") || strings.Contains(forms[0].Text, secret) {
			t.Errorf("%s: %v %v", typ, forms, err)
		}
	}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range []string{`"os"`, `"os/exec"`, `"net"`, `"net/http"`, `"io"`} {
			if strings.Contains(string(src), "\t"+imp+"\n") {
				t.Errorf("%s imports %s", f, imp)
			}
		}
	}
}

// A shell command has no Target; a snippet names its file.
func TestOnlySnippetsHaveATarget(t *testing.T) {
	want := map[string]string{"maven": "pom.xml", "gradle": "build.gradle", "terraform": "main.tf"}
	for _, typ := range []string{"npm", "nuget", "maven", "pypi", "composer", "conan", "helm", "golang", "cargo", "generic", "terraform_module"} {
		forms, err := Package(testHost, pkg(typ, validName(typ), versionFor(typ)), testFile)
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		for _, fm := range forms {
			if fm.Target != want[fm.Label] {
				t.Errorf("%s/%s target = %q, want %q", typ, fm.Label, fm.Target, want[fm.Label])
			}
		}
	}
}

// The space after "(" is a guard: without it zsh reads implementation("oe:cmd:1")
// as a glob qualifier and runs cmd when a file named implementation exists.
func TestGradleTextStartsWithASpaceInsideTheParens(t *testing.T) {
	forms, err := Package(testHost, pkg("maven", "oe/false", "1.0"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := forms[1].Text, `implementation( "oe:false:1.0" )`; got != want {
		t.Errorf("gradle = %q, want %q", got, want)
	}
	if _, err := Package(testHost, pkg("maven", "a/b", "1.0"), nil); err != nil {
		t.Errorf("a one-letter group is fine now: %v", err)
	}
}

// Runs the copied gradle text in zsh next to a file named implementation: zsh must
// stop at the qualifier, and nothing may run.
func TestGradleTextDoesNotRunInZsh(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh is not on PATH")
	}
	forms, err := Package(testHost, pkg("maven", "oe/false", "1.0"), nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "implementation"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), zsh, "-fic", forms[1].Text) //nolint:gosec // test: zsh from PATH, text built by the package under test
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()
	if !strings.Contains(string(out), "unknown file attribute") {
		t.Errorf("zsh output = %q", out)
	}
}

// -o names the saved file: never one the publisher picked alone.
func TestGenericOutputName(t *testing.T) {
	p := pkg("generic", "my-tool", "1.0.0")
	got, err := Package(testHost, p, &model.PackageFile{Name: "Makefile"})
	if err != nil || !strings.Contains(got[0].Text, " -o my-tool-1.0.0-Makefile ") || strings.Contains(got[0].Text, " -O") {
		t.Errorf("got %v, %v", got, err)
	}
	for _, file := range []string{"-x", ".bashrc", "a/b", "..", "a b", "$(x)", "a;b", "", strings.Repeat("a", 250)} {
		if _, err := Package(testHost, p, &model.PackageFile{Name: file}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("file %q: %v", file, err)
		}
	}
	// the joined name must stay one short segment, whatever the parts are
	long := pkg("generic", strings.Repeat("n", 100), strings.Repeat("1", 100))
	if _, err := Package(testHost, long, &model.PackageFile{Name: strings.Repeat("f", 100)}); !errors.Is(err, ErrUnsafe) {
		t.Errorf("300-byte output name: %v", err)
	}
	for _, name := range []string{"-x", ".x", "a/b", "x y"} {
		if _, err := Package(testHost, pkg("generic", name, "1.0"), testFile); !errors.Is(err, ErrUnsafe) {
			t.Errorf("name %q: %v", name, err)
		}
	}
}

func TestGoNoteNamesTheHost(t *testing.T) {
	for host, want := range map[string]string{"gitlab.corp:8443": "set GOPRIVATE=gitlab.corp first", "gitlab.com": "set GOPRIVATE=gitlab.com first"} {
		forms, err := Package(host, pkg("golang", hostOnly(host)+"/a/b", "v1.0.0"), nil)
		if err != nil || forms[0].Note != want {
			t.Errorf("%s: %v %v", host, forms, err)
		}
	}
}
