package download

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

const fuzzMaxTime = 2 * time.Second

// The oracle lists are written out here, not read from the package, so a
// widened allow-list shows up as a failure.
var (
	oracleArchive  = strings.Fields("zip tar gz tgz bz2 tbz2 xz txz zst 7z lz4")
	oracleArtifact = append(strings.Fields("xml json txt csv log sarif yaml yml md"), oracleArchive...)
	oraclePackage  = append(strings.Fields("html jar pom war aar whl egg nupkg snupkg gem crate rpm deb apk tf asc sha1 sha256 sha512 md5 sig"), oracleArtifact...)
	oracleReserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9\x{b9}\x{b2}\x{b3}]|lpt[1-9\x{b9}\x{b2}\x{b3}]|conin\$|conout\$|clock\$)$`)
	oracleBase     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+-]*$`)
)

var nameSeeds = []string{
	"", ".", "..", "../../etc/passwd", "..\\..\\x", "/etc/passwd", "C:\\Windows\\x", "a/b/c.zip", "a\\b.zip", "report.xml", "coverage.json.gz", "archive.tar.gz",
	"artifacts.zip", "x.ZIP", "x.Tar.Gz", "x.exe", "x.zip.exe", "x.html", "x.jar", "x.sh", "x.bat", ".zip", "..zip", "x..zip", "x.zip.", "x.zip ", "x. zip",
	"con.zip", "NUL", "com1.log", "COM\u00b9.txt", "lpt9", "aux.tar.gz", "conin$", "x.\u202ezip", "x\u202e.zip", "x\x00.zip", "x\x1b]52;c;x\x07.zip", "x\u009b2J.zip",
	"x.z\u0131p", "x.\uff5aip", "\u00e9\u00e8.zip", "-rf.zip", "--help", "~root.zip", "$(id).zip", "`id`.zip", "a;b|c&d.zip", "a b  c.zip", "a\tb\nc.zip", "\xff\xfe.zip",
	"x.whl", "pkg-1.0+local-py3-none-any.whl", "name.tar.gz.sig", "a.b.c.d.e.zip", "x.123456789", "x.tar.gz.zip", "x.gz.tar", "x.tar.exe", "x.md5.sha1",
	strings.Repeat("a", 500) + ".zip", strings.Repeat("a.", 300) + "zip", strings.Repeat(".zip", 100), strings.Repeat("-", 300), strings.Repeat("\u0301", 100) + "x", strings.Repeat("/", 300),
	"a_.zip", "_.zip", "+x.whl", "x+.whl", "x-.zip", ".hidden", "...", "-", "_", "\u202e", "\ufeff", "x\u200d.zip",
}

var typeSeeds = []string{"archive", "junit", "metadata", "trace", "", "../x", "ARCHIVE", "a b", "x\x1b[2J", strings.Repeat("t", 100), "\u202e", "-", ".", "a/b", "a\\b", "sast", "dotenv"}

// checkName holds, for every name the package would create, what a file
// manager relies on: it stays inside one directory, is neither empty nor dot
// nor dotdot, has no separator or control byte, is not a Windows device name,
// ends in an allow-listed extension, and fits in 255 bytes with its "-99"
// suffix and ".part".
func checkName(t *testing.T, f File, baseMax int, allowed []string) {
	t.Helper()
	name := f.Base + f.Ext
	if err := f.valid(); err != nil {
		t.Fatalf("%+v is not valid: %v", f, err)
	}
	if f.Base == "" || len(f.Base) > baseMax || !oracleBase.MatchString(f.Base) {
		t.Fatalf("base %q (max %d)", f.Base, baseMax)
	}
	if strings.ContainsAny(name, "/\\:*?\"<>|\x00 \t\r\n") || strings.ContainsFunc(name, func(r rune) bool { return r < 0x21 || r > 0x7e }) {
		t.Fatalf("name %q holds a separator, a reserved or a non-ASCII character", name)
	}
	if name == "." || name == ".." || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, "-") {
		t.Fatalf("name %q", name)
	}
	if first, _, _ := strings.Cut(name, "."); oracleReserved.MatchString(first) {
		t.Fatalf("name %q is a Windows device name", name)
	}
	if got := suffixed(f.Base, f.Ext, maxSuffix) + partExt; len(got) > 255 {
		t.Fatalf("%q is %d bytes", got, len(got))
	}
	if filepath.Base(name) != name || filepath.Clean(name) != name || filepath.IsAbs(name) {
		t.Fatalf("name %q is not one clean element", name)
	}
	checkExt(t, f.Ext, allowed)
}

func checkExt(t *testing.T, ext string, allowed []string) {
	t.Helper()
	if ext == ".bin" {
		return
	}
	if !regexp.MustCompile(`^(\.[A-Za-z0-9]{1,8}){1,2}$`).MatchString(ext) {
		t.Fatalf("extension %q", ext)
	}
	for _, part := range strings.Split(strings.ToLower(ext[1:]), ".") {
		found := false
		for _, a := range allowed {
			found = found || a == part
		}
		if !found {
			t.Fatalf("extension %q has %q, which is not allowed here", ext, part)
		}
	}
}

func FuzzArtifactFile(f *testing.F) {
	for _, n := range nameSeeds {
		f.Add("gitlab.com", "acme/shop/shop-api", n, 42, "archive", n)
		f.Add("gitlab.com", "acme/shop/shop-api", "build", 43, "junit", n)
		f.Add("gitlab.com", n, "build", 7, "junit", "report.xml")
		f.Add("gitlab.com", "acme/p", "job", -5, n, "a.zip")
	}
	for _, ty := range typeSeeds {
		f.Add("h", "g/p", "job", 1<<62, ty, "x.json")
	}
	dir := f.TempDir()
	m := New(dir, true, 0)
	f.Fuzz(func(t *testing.T, host, project, job string, id int, typ, name string) {
		start := time.Now()
		file := ArtifactFile(host, project, job, id, model.Artifact{Name: name, Type: typ})
		if el := time.Since(start); el > fuzzMaxTime {
			t.Fatalf("took %v", el)
		}
		allowed := oracleArtifact
		if typ == "archive" {
			allowed = oracleArchive
		}
		checkName(t, file, 120, allowed)
		if strings.Contains(file.Base, "+") {
			t.Fatalf("artifact base %q holds +", file.Base)
		}
		got, err := m.Target(Request{File: file})
		if err != nil || filepath.Dir(got) != dir || filepath.Base(got) != file.Base+file.Ext {
			t.Fatalf("Target(%+v) = %q, %v: outside %q", file, got, err, dir)
		}
	})
}

func FuzzPackageFile(f *testing.F) {
	for _, n := range nameSeeds {
		f.Add("gitlab.com", n, 9, "1")
		f.Add("gitlab.com", "pkg-"+n, 0, "1")
	}
	f.Add("h", "x.whl", -1<<62, "")
	dir := f.TempDir()
	m := New(dir, true, 0)
	f.Fuzz(func(t *testing.T, host, name string, id int, sha string) {
		start := time.Now()
		file := PackageFile(host, model.Package{ID: "gid://x/1", ProjectID: 3}, model.PackageFile{ID: id, Name: name, SHA256: sha})
		if el := time.Since(start); el > fuzzMaxTime {
			t.Fatalf("took %v", el)
		}
		checkName(t, file, 200, oraclePackage)
		if n := strings.TrimSuffix(name, file.Ext); oracleBase.MatchString(n) && len(n) < 190 && strings.Trim(n[len(n)-1:], ".-") != "" && file.Ext != ".bin" && strings.TrimPrefix(file.Base, "_") != n && file.Base != n {
			t.Fatalf("clean name %q became %q", name, file.Base+file.Ext)
		}
		got, err := m.Target(Request{File: file})
		if err != nil || filepath.Dir(got) != dir || filepath.Base(got) != file.Base+file.Ext {
			t.Fatalf("Target(%+v) = %q, %v: outside %q", file, got, err, dir)
		}
	})
}
