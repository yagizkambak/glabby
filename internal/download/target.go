package download

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

const (
	maxBase    = 120 // artifact base names
	maxPkgBase = 200 // package base names: with ext, "-99" and ".part" still below 255
	maxSuffix  = 99
	maxType    = 32
	fallbackEx = ".bin"
)

var errNoFree = errors.New("no free file name")

var errRelative = errors.New("download_dir must be an absolute path or start with ~/")

var extRe = regexp.MustCompile(`(\.[A-Za-z0-9]{1,8}){1,2}$`)

// DefaultDir is XDG_DOWNLOAD_DIR, else home/Downloads, "" when neither is known.
func DefaultDir(getenv func(string) string, home string) string {
	if d := getenv("XDG_DOWNLOAD_DIR"); d != "" {
		return d
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, "Downloads")
}

// clean keeps [A-Za-z0-9._-], squeezes every other run to one "-" and trims
// leading "." and "-" and trailing "-".
func clean(s string) string {
	var b strings.Builder
	dash := false
	for _, c := range []byte(s) {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_'
		switch {
		case ok:
			b.WriteByte(c)
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(strings.TrimLeft(b.String(), ".-"), ".-")
}

var (
	archiveExts = set("zip tar gz tgz bz2 tbz2 xz txz zst 7z lz4")
	// artifactExts are the suffixes a job artifact keeps; formats a desktop
	// opens actively (html, jar, deb ...) are for packages only (packageExts).
	artifactExts = set("zip tar gz tgz bz2 tbz2 xz txz zst 7z lz4 xml json txt csv log sarif yaml yml md")
	packageExts  = set("html jar pom war aar whl egg nupkg snupkg gem crate rpm deb apk tf asc sha1 sha256 sha512 md5 sig")
	// packageAllowed is what a package file may end in: both sets.
	packageAllowed = merge(artifactExts, packageExts)
)

func merge(sets ...map[string]bool) map[string]bool {
	m := map[string]bool{}
	for _, s := range sets {
		for k := range s {
			m[k] = true
		}
	}
	return m
}

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// extension is the server name's suffix such as ".zip" or ".xml.gz" when
// every part is on the allow-list (the archive type accepts only archive
// formats), else ".bin". A two-part suffix with an unlisted part falls back
// to its last part alone.
func extension(name, typ string) string {
	if typ == "archive" {
		return extensionIn(name, archiveExts)
	}
	return extensionIn(name, artifactExts)
}

// extensionIn is extension for an explicit allow-list.
func extensionIn(name string, allowed map[string]bool) string {
	e := extRe.FindString(name)
	parts := strings.Split(strings.ToLower(strings.TrimPrefix(e, ".")), ".")
	for len(parts) > 0 && e != "" {
		ok := true
		for _, p := range parts {
			ok = ok && allowed[p]
		}
		if ok {
			return e
		}
		if len(parts) == 1 {
			break
		}
		parts = parts[1:]
		e = e[strings.IndexByte(e[1:], '.')+1:]
	}
	return fallbackEx
}

// artifactBase builds <project>-<job>-<id>[-<type>] within maxBase bytes; the job
// part gives way so that the id and type always survive.
func artifactBase(project, job string, jobID int, typ string) string {
	proj := project
	if i := strings.LastIndexByte(proj, '/'); i >= 0 {
		proj = proj[i+1:]
	}
	tail := "-" + strconv.Itoa(jobID)
	if t := clean(typ); t != "" && t != "archive" {
		tail += "-" + t[:min(len(t), maxType)]
	}
	head := clean(proj)
	if j := clean(job); j != "" {
		head += "-" + j
	}
	base := joinBase(head, tail, maxBase)
	if safeBase(base) != base { // the "_" prefix must fit too
		return safeBase(joinBase(head, tail, maxBase-1))
	}
	return base
}

// cleanPackage keeps [A-Za-z0-9._+-] (a package name such as a wheel
// needs "+" and keeps its own runs of "-"), turns every other run into one
// "-", and trims what must not start or end a name.
func cleanPackage(s string) string {
	var b strings.Builder
	dash := false
	for _, c := range []byte(s) {
		if strings.IndexByte(pkgSafe, c) >= 0 {
			b.WriteByte(c)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(strings.TrimLeftFunc(b.String(), func(r rune) bool { return r >= 0x80 || !isBaseStart(byte(r&0x7f)) }), ".-")
}

const pkgSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._+-"

func isBaseStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// fitBase cuts a cleaned name to maxPkgBase bytes, leaving room for the "_"
// that safeBase may add.
func fitBase(base string) string {
	cut := func(n int) string {
		if len(base) > n {
			return strings.TrimRight(base[:n], "-.")
		}
		return base
	}
	if b := cut(maxPkgBase); safeBase(b) == b {
		return b
	}
	return safeBase(cut(maxPkgBase - 1))
}

// joinBase cuts head so that head+tail fits in limit bytes (tail is short:
// an id of at most 20 digits and a type of at most maxType bytes).
func joinBase(head, tail string, limit int) string {
	if room := limit - len(tail); len(head) > room {
		head = strings.TrimRight(head[:room], "-.")
	}
	return strings.TrimLeft(head+tail, "-")
}

// dirPath resolves the download directory: "~/" is expanded, a default
// directory is created with 0700, a configured one must already exist.
// With create false a missing default directory is left missing.
func (m *Manager) dirPath(create bool) (string, error) {
	dir := m.dir
	if dir == "" {
		return "", ErrNoDir
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(dir, `~\`)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", ErrNoDir
		}
		dir = filepath.Join(home, dir[1:])
	}
	if !filepath.IsAbs(dir) {
		return "", errRelative
	}
	if !m.configured {
		if !create {
			return dir, nil
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("create download dir: %w", bare(err))
		}
		return dir, nil
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrNoDir, m.dir) // as the user wrote it
	}
	return dir, nil
}

// taken reports whether name or its .part exists in root.
func taken(root *os.Root, name string) (bool, error) {
	for _, n := range []string{name, name + partExt} {
		if t, err := exists(root, n); err != nil || t {
			return t, err
		}
	}
	return false, nil
}

// suffixed is base+ext for i 0, else base-i+ext.
func suffixed(base, ext string, i int) string {
	if i == 0 {
		return base + ext
	}
	return base + "-" + strconv.Itoa(i) + ext
}

// target is the planned file: base+ext, or base-i+ext from the start index on.
type target struct {
	base, ext string
	start     int
}

func (t target) name() string { return suffixed(t.base, t.ext, t.start) }

// freeName returns the first free of base+ext, base-1+ext ... base-99+ext and its index.
func freeName(root *os.Root, base, ext string) (string, int, error) {
	for i := 0; i <= maxSuffix; i++ {
		name := suffixed(base, ext, i)
		t, err := taken(root, name)
		if err != nil {
			return "", 0, err
		}
		if !t {
			return name, i, nil
		}
	}
	return "", 0, errNoFree
}

// plan opens the download directory and picks the file name.
func (m *Manager) plan(r Request) (root *os.Root, tg target, err error) {
	if err = r.File.valid(); err != nil {
		return nil, target{}, err
	}
	dir, err := m.dirPath(true)
	if err != nil {
		return nil, target{}, err
	}
	root, err = os.OpenRoot(dir)
	if err != nil {
		return nil, target{}, errors.New("open download dir")
	}
	tg = target{base: r.File.Base, ext: r.File.Ext}
	_, tg.start, err = freeName(root, tg.base, tg.ext)
	if err != nil {
		_ = root.Close()
		return nil, target{}, err
	}
	return root, tg, nil
}

// Target is the path Run would write to now.
// It creates nothing: in a default directory that does not exist yet every
// name is free.
func (m *Manager) Target(r Request) (string, error) {
	if err := r.File.valid(); err != nil {
		return "", err
	}
	dir, err := m.dirPath(false)
	if err != nil {
		return "", err
	}
	if _, serr := os.Stat(dir); errors.Is(serr, fs.ErrNotExist) && !m.configured {
		return filepath.Join(dir, r.File.Base+r.File.Ext), nil
	}
	root, tg, err := m.plan(r)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	return filepath.Join(root.Name(), tg.name()), nil
}

// bare drops the path from an *os.PathError so messages carry only the cause.
func bare(err error) error {
	var pe *os.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		return pe.Err
	case errors.As(err, &le):
		return le.Err
	}
	return err
}

var reservedRe = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)

// safeBase prefixes "_" to a name Windows reserves (the part before the first
// dot is con, nul, com1 ...), on every OS so a file can move between them.
func safeBase(s string) string {
	first, _, _ := strings.Cut(s, ".")
	if reservedRe.MatchString(first) {
		return "_" + s
	}
	return s
}

// exists reports whether name is in root; only "does not exist" means free.
func exists(root *os.Root, name string) (bool, error) {
	_, err := root.Lstat(name)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, fmt.Errorf("check target: %w", bare(err))
}
