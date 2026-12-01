package install

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// The oracle is independent of the code: one anchored regexp per type and
// form over the WHOLE text. A guard that lets a value through shows up as a
// text outside its regexp.
const (
	oSeg    = `[A-Za-z0-9_][A-Za-z0-9._+-]*`
	oSemver = `[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?`
	oBase   = `[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?(?::[0-9]{1,5})?/api/v4/projects/[1-9][0-9]*/packages`
	oLower  = `[a-z0-9-]+`
	oHostTf = `[a-z0-9][a-z0-9.-]*\.[a-z0-9.-]*[a-z0-9](?::[0-9]{1,5})?`
	oNuget  = `[0-9]+\.[0-9]+\.[0-9]+(?:\.[0-9]+)?(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?`
	oPyPI   = `[0-9]+(?:\.[0-9]+)*(?:(?:a|b|rc)[0-9]+)?(?:\.post[0-9]+)?(?:\.dev[0-9]+)?(?:\+[A-Za-z0-9]+(?:[._-][A-Za-z0-9]+)*)?`
)

func templates() map[string]string {
	p := func(format string, args ...any) string { return fmt.Sprintf(format, args...) }
	return map[string]string{
		"npm/npm":                    p(`npm install (?:@%[1]s/%[1]s|%[1]s)@%[2]s --(?:@%[1]s:)?registry=https://%[3]s/npm/`, oSeg, oSemver, oBase),
		"nuget/dotnet":               p(`dotnet add package %s --version %s --source https://%s/nuget/index.json`, oSeg, oNuget, oBase),
		"maven/maven":                p(`<dependency><groupId>%[1]s</groupId><artifactId>%[1]s</artifactId><version>%[1]s</version></dependency>`, oSeg),
		"maven/gradle":               p(`implementation\( "%[1]s:%[1]s:%[1]s" \)`, oSeg),
		"pypi/pip":                   p(`PIP_INDEX_URL="https://__token__:\$GITLAB_TOKEN@%s/pypi/simple" pip install --only-binary=:all: %s==%s`, oBase, oSeg, oPyPI),
		"composer/composer":          p(`composer require %[1]s/%[1]s:%[1]s`, oSeg),
		"conan/conan":                p(`conan install --requires=%s/[0-9A-Za-z][0-9A-Za-z._-]* -r gitlab`, oSeg),
		"helm/helm":                  p(`helm pull %s --version v?%s --repo https://%s/helm/%s`, oSeg, oSemver, oBase, oSeg),
		"golang/go":                  p(`go get %[1]s(?:/%[1]s)*@v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+incompatible)?`, oSeg),
		"cargo/cargo":                p(`cargo add %s@%s --registry gitlab`, oSeg, oSemver),
		"generic/curl":               p(`printf 'user = "__token__:%%s"\\n' "\$GITLAB_TOKEN" \| curl -fL -K - -o %[1]s-%[1]s-%[1]s https://%[2]s/generic/%[1]s/%[1]s/%[1]s`, oSeg, oBase),
		"terraform_module/terraform": p("source = \"%s/%s/%s/%s\"\nversion = \"%s\"", oHostTf, oSeg, oLower, oLower, oSemver),
	}
}

var oracles = func() map[string]*regexp.Regexp {
	out := map[string]*regexp.Regexp{}
	for k, v := range templates() {
		out[k] = regexp.MustCompile(`^` + v + `$`)
	}
	return out
}()

var fuzzTypes = []string{"npm", "nuget", "maven", "pypi", "composer", "conan", "helm", "golang", "cargo", "generic", "terraform_module"}

const goodVersion = "1.0.0"

// versionFor is a valid version of the type; go wants a leading v.
func versionFor(typ string) string {
	if typ == "golang" {
		return "v1.0.0"
	}
	return goodVersion
}

func FuzzPackageIsShellSafe(f *testing.F) {
	bad := append([]string{"latest", "1.0", "v1.0.0", "1.0.0;x", "1.0.zip", "1.0+a.zip", "a/b", "1.0+", "RELEASE", "[::1]:8080", "[fe80::1]", "other.corp/a", "1.0+x.tar.gz", "1.0.0-x.tgz", "1.0.0+x.tar.gz", "1.0.0-x.TAR", "1.0+x.tar", "1.0+x.tlz", "1.0+x.tbz", "1.0.0-.", "1.0.0-a..b", strings.Repeat("9", 200) + ".0.0", "evil.tgz", "other.corp.evil/x", testHost + ".evil/x", strings.Repeat("a", 3000) + "/b"}, hostile...)
	for _, typ := range fuzzTypes {
		name, gv := validName(typ), versionFor(typ)
		f.Add(typ, name, gv, "f.bin", "stable", "app", testHost, 42)
		f.Add(typ, "a", goodVersion, "f.bin", "stable", "g/app", testHost, 42)
		f.Add(typ, name, gv, "f.bin", "stable", "g/app", testHost, 42)
		f.Add(typ, name, gv, "f.bin", "stable", "g/app", testHost, 0)
		for _, h := range bad {
			f.Add(typ, h, goodVersion, "f.bin", "stable", "g/app", testHost, 42)
			f.Add(typ, name, h, "f.bin", "stable", "g/app", testHost, 42)
			f.Add(typ, name, gv, h, "stable", "g/app", testHost, 42)
			f.Add(typ, name, gv, "f.bin", h, "g/app", testHost, 42)
			f.Add(typ, name, gv, "f.bin", "stable", h+"/app", testHost, 42)
			f.Add(typ, name, gv, "f.bin", "stable", "g/app", h, 42)
		}
	}
	f.Fuzz(func(t *testing.T, typ, name, version, file, channel, projectPath, host string, id int) {
		p := model.Package{Type: typ, Name: name, Version: version, ProjectID: id, ProjectPath: projectPath}
		forms, err := Package(host, p, &model.PackageFile{Name: file, Channel: channel})
		if err != nil {
			if forms != nil {
				t.Fatalf("error with forms: %v", forms)
			}
			return
		}
		for _, fm := range forms {
			re := oracles[typ+"/"+fm.Label]
			if re == nil || strings.Contains(fm.Text, "..") || !re.MatchString(fm.Text) {
				t.Fatalf("%s/%s accepted outside its template: %q", typ, fm.Label, fm.Text)
			}
			assertContext(t, typ, fm.Text, name, version, host, projectPath)
		}
	})
}

var archiveRe = regexp.MustCompile(`\.(zip|whl|tar|tgz|tbz|txz|tlz|tar\.(gz|bz2|xz|lz|lzma))$`)

// assertContext holds what a regexp cannot: the Go module lives on the
// context host, pip never reads an archive name, maven never floats.
func assertContext(t *testing.T, typ, text, name, version, host, projectPath string) {
	t.Helper()
	l := strings.ToLower(version)
	switch {
	case typ == "maven" && (strings.HasSuffix(version, "+") || l == "latest" || l == "release" || strings.HasPrefix(l, "latest.")):
		t.Fatalf("maven version %q accepted", version)
	case (typ == "pypi" || typ == "npm") && archiveRe.MatchString(l), typ == "npm" && archiveRe.MatchString(strings.ToLower(name)):
		t.Fatalf("%s reads %q@%q as a file", typ, name, version)
	case len(text) > 2000:
		t.Fatalf("%d bytes accepted", len(text))
	case typ == "terraform_module" && !strings.Contains(projectPath, "/"):
		t.Fatalf("terraform without a group: %q", text)
	case typ == "golang" && !strings.HasPrefix(name, strings.SplitN(host, ":", 2)[0]+"/"):
		t.Fatalf("go module %q is not on host %q: %q", name, host, text)
	}
}

var imageOracle = regexp.MustCompile(`^docker pull [a-z0-9](?:[a-z0-9.-]*[a-z0-9])?(?::[0-9]{1,5})?(?:/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)+(?::[A-Za-z0-9_][A-Za-z0-9._-]{0,127}|@sha256:[a-f0-9]{64})$`)

func FuzzImage(f *testing.F) {
	for _, a := range append([]string{"registry.corp/acme/app", "/acme/app", "[::1]/a/b", "a/b", "localhost:5000/a"}, hostile...) {
		f.Add(a, "v1", digest)
		f.Add("registry.corp/acme/app", a, digest)
		f.Add("registry.corp/acme/app", "v1", a)
	}
	f.Fuzz(func(t *testing.T, address, tag, dg string) {
		byTag, byDigest, err := Image(address, model.ImageTag{Name: tag, Digest: dg})
		if err != nil {
			if byTag != "" || byDigest != "" {
				t.Fatalf("error with output: %q %q", byTag, byDigest)
			}
			return
		}
		cmds := []string{byTag}
		if byDigest != "" {
			cmds = append(cmds, byDigest)
		}
		for _, c := range cmds {
			if !imageOracle.MatchString(c) {
				t.Fatalf("outside the template: %q", c)
			}
		}
	})
}
