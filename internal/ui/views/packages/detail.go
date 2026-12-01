package packages

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/install"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/filedialog"
)

// settleDelay is how long the cursor rests on a version before its files are fetched.
const settleDelay = 300 * time.Millisecond

// nextGen hands every Detail and every reload its own number, so an answer
// of an earlier instance or an earlier reload is never taken for the current.
var nextGen atomic.Int64

// entry is what one version's request returned.
type entry struct {
	pkg       model.Package
	files     []model.PackageFile
	moreFiles bool
}

// detailMsg answers one GetPackage request. list tells that the request
// also asks for the version list (the opening and a reload).
type detailMsg struct {
	gen     int64
	id      string
	list    bool
	details model.PackageDetails
	err     error
}

// settleMsg fires settleDelay after a move; n is the move it belongs to, so
// only the last move of a quick run makes a request.
type settleMsg struct {
	gen int64
	id  string
	n   int
}

type focus int

const (
	focusVersions focus = iota
	focusFiles
)

// Detail is the package screen: the versions of one package name, the files
// of the selected version and its install commands.
type Detail struct {
	deps  ui.Deps
	now   func() time.Time
	host  string
	row   model.Package // as listed: its project id is the one every command and download uses
	delay time.Duration
	gen   int64

	versions     []model.PackageVersion
	moreVersions bool
	cache        map[string]entry
	inflight     map[string]bool
	failed       map[string]error
	loaded       bool // the version list arrived
	loading      bool // a version list request is in flight
	reloading    bool // the cache is replaced when the list answer succeeds
	loadedAt     time.Time
	err          error // the version list could not be loaded

	curV, curF listview.Cursor
	focus      focus
	form       int
	moves      int
	frame      int
	dl         filedialog.Dialog
}

var (
	_ ui.View          = (*Detail)(nil)
	_ ui.InputCapturer = (*Detail)(nil)
	_ ui.Summarizer    = (*Detail)(nil)
)

func newDetail(d ui.Deps, row model.Package, now func() time.Time) *Detail {
	return &Detail{
		deps: d, now: now, host: config.NormalizeHost(d.Context.Host), row: row, delay: settleDelay,
		gen:      nextGen.Add(1),
		versions: []model.PackageVersion{{ID: row.ID, Version: row.Version, CreatedAt: row.CreatedAt}},
		cache:    map[string]entry{}, inflight: map[string]bool{}, failed: map[string]error{},
	}
}

// Init requests the package with its versions and files.
func (v *Detail) Init() tea.Cmd { return v.fetch(v.row.ID, true) }

// Title is the crumb label.
func (v *Detail) Title() string { return textsafe.Ident(v.row.Name) }

// Subscriptions is nil: nothing on this screen is polled.
func (v *Detail) Subscriptions() []poller.Job { return nil }

// CapturingInput reports whether the download dialog has the keyboard.
func (v *Detail) CapturingInput() bool { return v.dl.Active() }

// Hints lists the keys for the hints bar.
func (v *Detail) Hints() []ui.Hint {
	if v.dl.Shown() {
		return v.dl.Hints()
	}
	other := "files"
	if v.focus == focusFiles {
		other = "versions"
	}
	hints := []ui.Hint{
		{Key: "j/k", Label: "move", Prio: 6},
		{Key: "tab", Label: other, Prio: 5},
	}
	if forms, _ := v.forms(); len(forms) > 1 {
		hints = append(hints, ui.Hint{Key: "h/l", Label: "form", Prio: 4})
	}
	d := filedialog.Hint(v.deps)
	d.Prio = 5
	_, hasSum := v.selectedSum()
	return append(hints, d,
		ui.Hint{Key: "y", Label: "copy install", Prio: 7},
		ui.Hint{Key: "Y", Label: "copy sha256", Prio: 3, Disabled: !hasSum},
		ui.Hint{Key: "r", Label: "refresh", Prio: 2})
}

// fetch asks for the package id; the answer carries gen and id.
func (v *Detail) fetch(id string, list bool) tea.Cmd {
	client, gen := v.deps.Client, v.gen
	v.inflight[id] = true
	if list {
		v.loading = true
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), listview.FetchTimeout)
		defer cancel()
		d, err := client.GetPackage(ctx, id)
		return detailMsg{gen: gen, id: id, list: list, details: d, err: err}
	}
}

// Update handles answers, ticks and keys.
func (v *Detail) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	if v.dl.Update(msg) {
		return v, nil
	}
	switch m := msg.(type) {
	case detailMsg:
		return v, v.onDetail(m)
	case settleMsg:
		return v, v.onSettle(m)
	case ui.TickMsg:
		v.frame = m.Frame
	case tea.KeyMsg:
		if v.dl.Active() {
			return v, v.dl.Key(m)
		}
		return v, v.onKey(m)
	}
	return v, nil
}

// onDetail stores an answer. The screen shows what the cursor is on, so a
// late answer for another version only fills the cache.
func (v *Detail) onDetail(m detailMsg) tea.Cmd {
	if m.gen != v.gen {
		return nil
	}
	delete(v.inflight, m.id)
	if m.list {
		v.loading = false
	}
	if m.err != nil {
		if m.list {
			v.err = m.err
		}
		v.failed[m.id] = m.err
		return nil
	}
	delete(v.failed, m.id)
	p := m.details.Package
	p.ProjectID, p.ProjectPath = v.row.ProjectID, v.row.ProjectPath // a group row keeps its own project
	if p.Name == "" {
		p.Name, p.Type = v.row.Name, v.row.Type
	}
	if m.list && v.reloading {
		v.cache, v.reloading = map[string]entry{}, false
	}
	v.cache[m.id] = entry{pkg: p, files: m.details.Files, moreFiles: m.details.MoreFiles}
	if !m.list {
		return nil
	}
	v.err, v.loaded, v.loadedAt = nil, true, v.now()
	if len(m.details.Versions) > 0 {
		keep := v.shownID()
		v.versions, v.moreVersions = m.details.Versions, m.details.MoreVersions
		v.selectVersion(keep)
	}
	v.curF.Clamp(len(v.shownFiles()))
	return v.fetchShown()
}

// fetchShown asks for the selected version when nothing knows it yet: the
// cursor moved while the list was on its way.
func (v *Detail) fetchShown() tea.Cmd {
	id := v.shownID()
	if _, ok := v.cache[id]; ok || v.inflight[id] || v.failed[id] != nil {
		return nil
	}
	return v.fetch(id, false)
}

// selectVersion puts the cursor on version id, or inside the list.
func (v *Detail) selectVersion(id string) {
	for i, ver := range v.versions {
		if ver.ID == id {
			v.curV.Sel = i
			return
		}
	}
	v.curV.Clamp(len(v.versions))
}

// onSettle fetches the version the cursor rests on, unless it is known or on its way.
func (v *Detail) onSettle(m settleMsg) tea.Cmd {
	if m.gen != v.gen || m.n != v.moves || m.id != v.shownID() {
		return nil
	}
	if _, ok := v.cache[m.id]; ok || v.inflight[m.id] {
		return nil
	}
	return v.fetch(m.id, false)
}

func (v *Detail) shownID() string {
	if v.curV.Sel < 0 || v.curV.Sel >= len(v.versions) {
		return ""
	}
	return v.versions[v.curV.Sel].ID
}

// shown is the loaded entry of the selected version.
func (v *Detail) shown() (entry, bool) {
	e, ok := v.cache[v.shownID()]
	return e, ok
}

func (v *Detail) shownFiles() []model.PackageFile {
	e, _ := v.shown()
	return e.files
}

// shownPackage is the package of the selected version: the loaded one, else
// the listed row under that version (enough for every command but the file ones).
func (v *Detail) shownPackage() model.Package {
	if e, ok := v.shown(); ok {
		return e.pkg
	}
	p := v.row
	if v.curV.Sel >= 0 && v.curV.Sel < len(v.versions) {
		if ver := v.versions[v.curV.Sel]; ver.ID != v.row.ID {
			// Another version: the row's status and tags are not its own.
			p.ID, p.Version, p.Status, p.StatusText, p.Tags = ver.ID, ver.Version, "", "", nil
		}
	}
	return p
}

// selectedFile is the file the cursor is on, nil when there is none.
func (v *Detail) selectedFile() *model.PackageFile {
	files := v.shownFiles()
	if v.curF.Sel < 0 || v.curF.Sel >= len(files) {
		return nil
	}
	return &files[v.curF.Sel]
}

func (v *Detail) selectedSum() (string, bool) {
	f := v.selectedFile()
	if f == nil || !filedialog.ValidSum(f.SHA256) {
		return "", false
	}
	return f.SHA256, true
}

// forms are the install forms of the selected version with the selected file.
func (v *Detail) forms() ([]install.Form, error) {
	return install.Package(v.host, v.shownPackage(), v.selectedFile())
}

func (v *Detail) onKey(m tea.KeyMsg) tea.Cmd {
	k := m.String()
	switch k {
	case "tab", "shift+tab":
		v.focus = 1 - v.focus
	case "h", "left":
		v.moveForm(-1)
	case "l", "right":
		v.moveForm(1)
	case "y":
		return v.copyInstall()
	case "Y":
		return v.copySum()
	case "d":
		return v.openDownload()
	case "r":
		return v.reload()
	default:
		return v.move(k)
	}
	return nil
}

// move applies a cursor key to the focused box; a new version starts the settle timer.
func (v *Detail) move(k string) tea.Cmd {
	if v.focus == focusFiles {
		v.curF.Move(k, len(v.shownFiles()), pageStep)
		return nil
	}
	before := v.shownID()
	if !v.curV.Move(k, len(v.versions), pageStep) || v.shownID() == before {
		return nil
	}
	v.curF = listview.Cursor{}
	delete(v.failed, v.shownID())
	if _, ok := v.shown(); ok {
		return nil
	}
	v.moves++
	gen, id, n := v.gen, v.shownID(), v.moves
	return tea.Tick(v.delay, func(time.Time) tea.Msg { return settleMsg{gen: gen, id: id, n: n} })
}

func (v *Detail) moveForm(d int) {
	if forms, _ := v.forms(); len(forms) > 1 {
		v.form = (v.formIndex(len(forms)) + d + len(forms)) % len(forms)
	}
}

// formIndex is the shown form, kept inside n forms.
func (v *Detail) formIndex(n int) int {
	if n <= 0 {
		return 0
	}
	return max(v.form, 0) % n
}

// reload forgets every answer and asks again for the selected version and the list.
func (v *Detail) reload() tea.Cmd {
	v.gen = nextGen.Add(1)
	v.inflight, v.failed, v.reloading = map[string]bool{}, map[string]error{}, true
	return v.fetch(v.shownID(), true)
}

// fileState is why a file command cannot be built yet: the files are loading or there are none.
func (v *Detail) fileState() string {
	if _, ok := v.shown(); !ok {
		return "loading files…"
	}
	return "no files"
}

func (v *Detail) copyInstall() tea.Cmd {
	if v.shownPackage().Status == statusError {
		return ui.Toast("package has an error")
	}
	forms, err := v.forms()
	switch {
	case errors.Is(err, install.ErrPickFile):
		return ui.Toast(v.fileState())
	case err != nil:
		return ui.Toast(ui.ErrText(err))
	}
	return ui.CopyAction(telemetry.ActionCopyText, v.deps.Clipboard, forms[v.formIndex(len(forms))].Text, copiedText(forms[v.formIndex(len(forms))]))
}

func (v *Detail) copySum() tea.Cmd {
	sum, ok := v.selectedSum()
	if !ok {
		return ui.Toast("no sha256")
	}
	return ui.CopyAction(telemetry.ActionCopyText, v.deps.Clipboard, sum, "copied sha256")
}

// openDownload opens the dialog on the selected file. It is a read, so
// read-only may use it; a running download is asked about first.
func (v *Detail) openDownload() tea.Cmd {
	e, ok := v.shown()
	if !ok && !filedialog.Busy(v.deps) {
		return ui.Toast("loading files…")
	}
	return v.dl.Open(v.deps, filedialog.Packages(v.deps, e.pkg, e.files, v.curF.Sel, v.opener(e.pkg)))
}

// opener streams a file of p through the client; p carries the row's project id.
func (v *Detail) opener(p model.Package) filedialog.Opener {
	client := v.deps.Client
	return func(f model.PackageFile) func(context.Context, int64) (io.ReadCloser, int64, error) {
		return func(ctx context.Context, limit int64) (io.ReadCloser, int64, error) {
			s, err := client.DownloadPackageFile(ctx, p, f, limit)
			return s.Body, s.Size, err
		}
	}
}
