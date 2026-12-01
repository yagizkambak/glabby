package install

import (
	"errors"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

var hostile = []string{
	"$(id)", "`id`", "a;b", `a"b`, "a'b", "a b", "a\nb", "-x", "~x", "a/../b", "..", "a..b",
	"", "@x", "a@b", "é", "a\x00b", "a|b", "a&b", "a>b", "a<b", "$HOME", "a\\b", "/abs", "a//b", "a/", "./a",
}

// field mutates one input of a valid fixture.
type field struct {
	name string
	typ  string
	set  func(p *model.Package, f *model.PackageFile, host *string, v string)
	skip func(v string) bool // values that are legal for this field
}

var fields = append(perType(), []field{
	{"host", "pypi", func(_ *model.Package, _ *model.PackageFile, h *string, v string) { *h = v }, nil},
	{"file", "generic", func(_ *model.Package, f *model.PackageFile, _ *string, v string) { f.Name = v }, nil},
	{"channel", "helm", func(_ *model.Package, f *model.PackageFile, _ *string, v string) { f.Channel = v }, nil},
	{"root group", "terraform_module", func(p *model.Package, _ *model.PackageFile, _ *string, v string) { p.ProjectPath = v + "/app" }, skipSlash},
	{"maven group", "maven", func(p *model.Package, _ *model.PackageFile, _ *string, v string) { p.Name = v + "/app" }, nil},
	{"maven artifact", "maven", func(p *model.Package, _ *model.PackageFile, _ *string, v string) { p.Name = "com/acme/" + v }, nil},
	{"npm scope", "npm", func(p *model.Package, _ *model.PackageFile, _ *string, v string) { p.Name = "@" + v + "/x" }, nil},
	{"npm name", "npm", func(p *model.Package, _ *model.PackageFile, _ *string, v string) { p.Name = "@acme/" + v }, nil},
	{"golang name", "golang", func(p *model.Package, _ *model.PackageFile, _ *string, v string) { p.Name = v }, nil},
	{"composer name", "composer", func(p *model.Package, _ *model.PackageFile, _ *string, v string) { p.Name = v }, nil},
}...)

func TestPackageRefusesUnsafe(t *testing.T) {
	for _, fl := range fields {
		for _, v := range hostile {
			if fl.skip != nil && fl.skip(v) {
				continue
			}
			p := pkg(fl.typ, validName(fl.typ), "1.0.0")
			f := &model.PackageFile{Name: "a.bin", Channel: "stable"}
			host := testHost
			fl.set(&p, f, &host, v)
			if fl.name == "host" {
				host = v
			}
			if got, err := Package(host, p, f); !errors.Is(err, ErrUnsafe) || got != nil {
				t.Errorf("%s=%q: got %v, %v", fl.name, v, got, err)
			}
		}
	}
}

func TestPackageRefusesShapes(t *testing.T) {
	tests := []struct {
		name string
		host string
		p    model.Package
	}{
		{"maven without slash", testHost, pkg("maven", "app", "1.0.0")},
		{"npm scope without name", testHost, pkg("npm", "@acme", "1.0.0")},
		{"npm scope with empty name", testHost, pkg("npm", "@acme/", "1.0.0")},
		{"npm second slash", testHost, pkg("npm", "@acme/a/b", "1.0.0")},
		{"npm slash without scope", testHost, pkg("npm", "a/b", "1.0.0")},
		{"project id zero", testHost, func() model.Package { p := pkg("npm", "a", "1.0.0"); p.ProjectID = 0; return p }()},
		{"project id negative", testHost, func() model.Package { p := pkg("npm", "a", "1.0.0"); p.ProjectID = -3; return p }()},
		{"host with path", "gitlab.com/x", pkg("npm", "a", "1.0.0")},
		{"host port zero", "gitlab.com:0", pkg("npm", "a", "1.0.0")},
		{"host port too big", "gitlab.com:99999", pkg("npm", "a", "1.0.0")},
		{"host leading dash", "-gitlab.com", pkg("npm", "a", "1.0.0")},
		{"host empty", "", pkg("npm", "a", "1.0.0")},
		{"terraform without group", testHost, func() model.Package { p := pkg("terraform_module", "a/b", "1.0.0"); p.ProjectPath = "app"; return p }()},
		{"terraform bad host", "x y", pkg("terraform_module", "a/b", "1.0.0")},
	}
	for _, tc := range tests {
		if got, err := Package(tc.host, tc.p, testFile); !errors.Is(err, ErrUnsafe) || got != nil {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
}

// skipSlash: only the first path segment is the root group.
func skipSlash(v string) bool { return strings.Contains(v, "/") }

// validName is a name that is safe for the type, so that only the version or
// the plain name under test decides.
func validName(typ string) string {
	switch typ {
	case "maven":
		return "com/acme/app"
	case "terraform_module":
		return "vpc/aws"
	case "golang":
		return "gitlab.corp/a"
	case "composer":
		return "v/a"
	}
	return "a"
}

// perType makes a name row (not maven: its parts have their own rows) and a
// version row for every type with a command.
func perType() []field {
	var out []field
	for _, typ := range fuzzTypes {

		out = append(out, field{"version of " + typ, typ, func(p *model.Package, _ *model.PackageFile, _ *string, v string) {
			p.Name, p.Version = validName(typ), v
		}, nil})
		prefix := map[string]string{"golang": "gitlab.corp/"}[typ]
		if typ != "maven" {
			out = append(out, field{"name of " + typ, typ, func(p *model.Package, _ *model.PackageFile, _ *string, v string) { p.Name = prefix + v }, nil})
		}
	}
	return out
}

func TestPackageRefusesLong(t *testing.T) {
	long := strings.Repeat("a", 256)
	for _, tc := range []struct{ typ, name, host string }{
		{"cargo", long, testHost}, {"golang", strings.Repeat(strings.Repeat("a", 100)+"/", 3) + "a", testHost}, {"golang", "a/" + long, testHost}, {"npm", "a", long + ".com"},
	} {
		if _, err := Package(tc.host, pkg(tc.typ, tc.name, "1.0.0"), nil); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s: %v", tc.typ, err)
		}
	}
	if _, err := Package(testHost, pkg("cargo", strings.Repeat("a", 255), "1.0.0"), nil); err != nil {
		t.Errorf("255 bytes are fine: %v", err)
	}
	if _, _, err := Image("registry.corp/"+strings.Repeat("a", 250), model.ImageTag{Name: "v"}); !errors.Is(err, ErrUnsafe) {
		t.Errorf("long image address: %v", err)
	}
}

// npm and pip read these as local files; npm reads the last ones as dist-tags.
func TestPackageRefusesFileLikeVersions(t *testing.T) {
	for typ, versions := range map[string][]string{
		"npm":  {"1.0.0-x.tgz", "1.0.0-x.TAR", "1.0.0+x.tar.gz", "1.0.0-.", "1.0.0-a..b", strings.Repeat("9", 20) + ".0.0"},
		"pypi": {"1.0+x.tar", "1.0+x.tbz", "1.0+x.txz", "1.0+x.tlz", "1.0+x.tar.lz", "1.0+x.tar.lzma"},
	} {
		for _, v := range versions {
			if _, err := Package(testHost, model.Package{Type: typ, Name: "foo", Version: v, ProjectID: 42, ProjectPath: "g/app"}, nil); !errors.Is(err, ErrUnsafe) {
				t.Errorf("%s %q: %v", typ, v, err)
			}
		}
	}
	if _, err := Package(testHost, model.Package{Type: "npm", Name: "evil.tgz", Version: "1.0.0", ProjectID: 42, ProjectPath: "g/app"}, nil); !errors.Is(err, ErrUnsafe) {
		t.Errorf("npm name: %v", err)
	}
	long := model.Package{Type: "terraform_module", Name: strings.Repeat("a", 3000) + "/b", Version: "1.0.0", ProjectID: 42, ProjectPath: "g/app"}
	if _, err := Package("gitlab.corp", long, nil); !errors.Is(err, ErrUnsafe) {
		t.Errorf("long terraform name: %v", err)
	}
}

func TestPackageRefusesMavenDots(t *testing.T) {
	for _, n := range []string{"0./0/0", "com./app", "a/b./c"} {
		if _, err := Package(testHost, model.Package{Type: "maven", Name: n, Version: "1.0", ProjectID: 42, ProjectPath: "g/app"}, nil); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%q: %v", n, err)
		}
	}
}
