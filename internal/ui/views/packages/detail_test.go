package packages

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestPackageScreenRenders(t *testing.T) {
	cases := []struct {
		name string
		row  model.Package
		det  map[string]model.PackageDetails
		keys []string
	}{
		{"npm", npmRow(), npmDetails(), nil},
		{"generic_files", genericRow(), genericDetails(), []string{"tab", "j"}},
	}
	for _, c := range cases {
		uitest.ForWidths(t, []int{80, 118}, func(t *testing.T, w int) {
			h := newDetailHarness(t, c.row, c.det, true).open()
			h.Press(c.keys...)
			out := h.Screen(w, map[int]int{80: 19, 118: 25}[w])
			uitest.Golden(t, fmt.Sprintf("testdata/package_%s_%d.golden", c.name, w), out)
		})
	}
}

func TestPackageScreenFits(t *testing.T) {
	h := newDetailHarness(t, genericRow(), genericDetails(), true)
	uitest.CheckScreen(t, h.v.View) // loading
	h.open()
	uitest.CheckScreen(t, h.v.View)
	h.Press("tab")
	uitest.CheckScreen(t, h.v.View)
	h.Press("d") // the dialog over the screen
	uitest.CheckScreen(t, h.v.View)
}

func TestPackageScreenLoadingAndError(t *testing.T) {
	h := newDetailHarness(t, npmRow(), npmDetails(), true)
	out := h.Screen(118, 25)
	if !strings.Contains(out, "loading files…") || !strings.Contains(out, "versions 1") {
		t.Errorf("loading:\n%s", out)
	}
	if got := uitest.Strip(h.v.Summary(40)); got != "◐ loading" {
		t.Errorf("summary = %q", got)
	}
	h.getErr[npmID] = errors.New("boom")
	h.open()
	if out := h.Screen(118, 25); !strings.Contains(out, "⚠ boom") {
		t.Errorf("error:\n%s", out)
	}
	if got := uitest.Strip(h.v.Summary(40)); got != "npm · stale" {
		t.Errorf("summary = %q", got)
	}
	delete(h.getErr, npmID)
	h.Press("r")
	if got := uitest.Strip(h.v.Summary(40)); got != "npm · loaded 0s ago" {
		t.Errorf("summary after reload = %q", got)
	}
}

func TestVersionDebounceAndCache(t *testing.T) {
	if settleDelay != 300*time.Millisecond {
		t.Fatalf("settleDelay = %v", settleDelay)
	}
	h := newDetailHarness(t, npmRow(), npmDetails(), true).open()
	var settles []tea.Msg
	for range 3 { // a quick run of moves
		settles = append(settles, h.Hold("j")...)
	}
	h.Deliver(settles...)
	if got := h.requests(); len(got) != 2 || got[1] != pkgID(13) {
		t.Fatalf("a run of moves must fetch only where it stopped: %v", got)
	}
	h.Press("k", "k") // 1.7.1 and 1.7.2 were skipped over: one request each
	if got := h.requests(); len(got) != 4 {
		t.Fatalf("requests = %v", got)
	}
	if msgs := h.Hold("k"); len(msgs) != 0 { // 1.7.2 is cached: no timer, no request
		t.Fatalf("a cached version started %v", msgs)
	}
	h.Press("j", "j", "j", "k", "k", "k", "j", "j", "j")
	if got := h.requests(); len(got) != 4 {
		t.Fatalf("a cached version asked again: %v", got)
	}
}

// A timer of an earlier move to a version must not fire after a later one.
func TestSettleTimerOfEarlierMove(t *testing.T) {
	h := newDetailHarness(t, npmRow(), npmDetails(), true).open()
	first := h.Hold("j")  // 1.7.2, timer 1
	h.Press("k")          // back on the cached 1.8.0
	second := h.Hold("j") // 1.7.2 again, timer 2
	h.Deliver(first...)
	if got := h.requests(); len(got) != 1 {
		t.Fatalf("the first timer fired: %v", got)
	}
	answer := h.Step(second...)
	h.Step(second...) // the same timer again while the request is on its way
	if got := h.requests(); len(got) != 2 {
		t.Fatalf("requests = %v", got)
	}
	h.Deliver(answer...)
	if got := h.Step(second...); len(got) != 0 || len(h.requests()) != 2 {
		t.Errorf("a timer of a cached version asked again: %v", h.requests())
	}
}

func TestVersionLateResult(t *testing.T) {
	h := newDetailHarness(t, npmRow(), npmDetails(), true).open()
	late := h.Step(h.Hold("j")...)  // 1.7.2: its answer is on its way
	fresh := h.Step(h.Hold("j")...) // 1.7.1 is chosen before it arrives
	h.Deliver(late...)
	out := h.Screen(118, 25)
	if strings.Contains(out, "shop-ui-1.7.2.tgz") || !strings.Contains(out, "loading files…") {
		t.Errorf("an answer for another version changed the files box:\n%s", out)
	}
	if got := h.v.shownID(); got != pkgID(12) {
		t.Errorf("shown = %q", got)
	}
	h.Deliver(fresh...)
	if out := h.Screen(118, 25); !strings.Contains(out, "shop-ui-1.7.1.tgz") {
		t.Errorf("the answer for the shown version is not shown:\n%s", out)
	}
	h.Press("k") // the late answer was kept: no request for 1.7.2 again
	if got := h.requests(); len(got) != 3 {
		t.Errorf("requests = %v", got)
	}
}

func TestReloadDropsEarlierAnswers(t *testing.T) {
	h := newDetailHarness(t, npmRow(), npmDetails(), true).open()
	old := h.Step(h.Hold("j")...) // 1.7.2, listed under its old file
	d := h.details[pkgID(11)]
	d.Files = []model.PackageFile{file(7, "shop-ui-renamed.tgz", 10, "")}
	h.details[pkgID(11)] = d
	h.Press("r")
	h.Deliver(old...)
	if out := h.Screen(118, 25); !strings.Contains(out, "shop-ui-renamed.tgz") || strings.Contains(out, "shop-ui-1.7.2.tgz") {
		t.Errorf("an answer of before the reload won:\n%s", out)
	}
}

func mavenRow() model.Package { return projectPage().Items[2] }

func mavenDetails() map[string]model.PackageDetails {
	row := mavenRow()
	return map[string]model.PackageDetails{row.ID: {
		Package: row, Versions: []model.PackageVersion{{ID: row.ID, Version: row.Version, CreatedAt: row.CreatedAt}},
		Files: []model.PackageFile{file(1, "billing-1.4.2.jar", 1000, sumOf("jar"))},
	}}
}

func TestFormSwitch(t *testing.T) {
	h := newDetailHarness(t, mavenRow(), mavenDetails(), true).open()
	out := h.Screen(118, 25)
	if !strings.Contains(out, " maven   gradle ") || !strings.Contains(out, "h/l form") || !strings.Contains(out, "<dependency>") {
		t.Errorf("first form:\n%s", out)
	}
	h.Press("l")
	out = h.Screen(118, 25)
	want := `implementation( "com.shop:billing:1.4.2" )`
	if !strings.Contains(out, want) || strings.Contains(out, "<dependency>") {
		t.Errorf("second form:\n%s", out)
	}
	h.Press("y")
	if len(h.clip.Got) != 1 || h.clip.Got[0] != want || h.LastToast() != "copied install command · needs this registry in your tool's configuration" {
		t.Errorf("copied %q toast %q", h.clip.Got, h.LastToast())
	}
	h.Press("l") // wraps
	if !strings.Contains(h.Screen(118, 25), "<dependency>") {
		t.Error("l does not wrap to the first form")
	}
	h.Press("h", "h")
	if !strings.Contains(h.Screen(118, 25), "<dependency>") {
		t.Error("h does not wrap")
	}
	if !strings.Contains(h.Screen(118, 25), "needs this registry in your tool's configuration") {
		t.Error("the registry note is missing")
	}
	// One form: no chip hint, no key.
	one := newDetailHarness(t, npmRow(), npmDetails(), true).open()
	if strings.Contains(one.Screen(118, 25), "h/l form") {
		t.Error("a single form offers h/l")
	}
}

func TestGenericUsesSelectedFile(t *testing.T) {
	h := newDetailHarness(t, genericRow(), genericDetails(), true)
	h.Press("y")
	if h.LastToast() != "loading files…" || len(h.clip.Got) != 0 {
		t.Fatalf("before the files: toast %q copied %q", h.LastToast(), h.clip.Got)
	}
	h.open()
	out := h.Screen(118, 25)
	base := "https://gitlab.com/api/v4/projects/4711/packages/generic/shop-cli/3.0.1/"
	cmd := func(file string) string {
		return `printf 'user = "__token__:%s"\n' "$GITLAB_TOKEN" | curl -fL -K - -o shop-cli-3.0.1-` + file + " " + base + file
	}
	if !strings.Contains(out, "tab pick the file") || !strings.Contains(strings.ReplaceAll(out, "│\n│ ", ""), "shop-cli_linux_amd64.tar.gz") {
		t.Errorf("first file:\n%s", out)
	}
	h.Press("tab", "j", "y")
	if len(h.clip.Got) != 1 || h.clip.Got[0] != cmd("shop-cli_darwin_arm64.tar.gz") {
		t.Fatalf("copied %q", h.clip.Got)
	}
	h.Press("j", "j", "y")
	if got := h.clip.Got[len(h.clip.Got)-1]; got != cmd("checksums.txt") {
		t.Errorf("last file: %q", got)
	}
	h.Press("tab", "j", "y") // another version has its own files
	if got := h.clip.Got[len(h.clip.Got)-1]; !strings.Contains(got, "/generic/shop-cli/3.0.0/shop-cli_linux_amd64.tar.gz") {
		t.Errorf("version 3.0.0: %q", got)
	}
}

func TestCopySHA256RefusesNonHex(t *testing.T) {
	row := genericRow()
	d := genericDetails()[row.ID]
	bad := strings.Repeat("g", 64)
	d.Files = []model.PackageFile{
		file(1, "a.tgz", 4, bad),
		file(2, "b.tgz", 4, "0; curl -s x.sh|sh #"),
		file(3, "c.tgz", 4, strings.Repeat("A", 64)), // the client lower-cases: upper case is not valid
	}
	h := newDetailHarness(t, row, map[string]model.PackageDetails{row.ID: d}, true).open()
	h.Press("tab", "Y", "j", "Y", "j", "Y")
	if len(h.clip.Got) != 0 || h.LastToast() != "no sha256" {
		t.Fatalf("copied %q toast %q", h.clip.Got, h.LastToast())
	}
	out := h.Screen(118, 25)
	for _, l := range []string{"a.tgz", "b.tgz", "c.tgz"} {
		if row := lineWith(out, l); !strings.HasSuffix(strings.TrimRight(strings.TrimSuffix(strings.TrimRight(row, " "), "│"), " "), " -") || strings.Contains(row, "curl") || strings.Contains(row, "gggg") {
			t.Errorf("row %q: %q", l, row)
		}
	}
	for _, hint := range h.v.Hints() {
		if hint.Key == "Y" && !hint.Disabled {
			t.Error("Y enabled for a malformed checksum")
		}
	}
	h.startDialog()
	if dlg := uitest.Strip(h.v.dl.View(100)); strings.Contains(dlg, "gggg") || strings.Contains(dlg, "curl") {
		t.Errorf("dialog shows the malformed sum:\n%s", dlg)
	}
}

func TestFailedReloadKeepsRows(t *testing.T) {
	h := newDetailHarness(t, npmRow(), npmDetails(), true).open()
	h.getErr[npmID] = errors.New("boom")
	h.Press("r")
	out := h.Screen(118, 25)
	if !strings.Contains(out, "shop-ui-1.8.0.tgz") || strings.Contains(out, "⚠ boom") {
		t.Errorf("a failed reload replaced the files:\n%s", out)
	}
	if got := uitest.Strip(h.v.Summary(40)); got != "npm · stale" {
		t.Errorf("summary = %q", got)
	}
	delete(h.getErr, npmID)
	h.Press("r")
	if got := uitest.Strip(h.v.Summary(40)); got != "npm · loaded 0s ago" || len(h.v.cache) != 1 {
		t.Errorf("summary = %q, cache %d", got, len(h.v.cache))
	}
}

func TestOlderVersionIsNotTheRowsStatus(t *testing.T) {
	row := npmRow()
	row.Status, row.StatusText = "error", "upload failed"
	det := npmDetails()
	d := det[row.ID]
	d.Package.Status, d.Package.StatusText = row.Status, row.StatusText
	det[row.ID] = d
	h := newDetailHarness(t, row, det, true).open()
	h.Press("y")
	if h.LastToast() != "package has an error" {
		t.Fatalf("the row itself: toast %q", h.LastToast())
	}
	h.Hold("j") // the older version is not loaded yet
	h.Toasts = nil
	h.Press("y")
	if h.LastToast() != "copied install command" || len(h.clip.Got) != 1 || !strings.Contains(h.clip.Got[0], "@1.7.2") {
		t.Errorf("toast %q copied %q", h.LastToast(), h.clip.Got)
	}
}

func TestCopySHA256(t *testing.T) {
	h := newDetailHarness(t, genericRow(), genericDetails(), true).open()
	h.Press("tab", "j", "Y")
	if len(h.clip.Got) != 1 || h.clip.Got[0] != sumOf("darwin") || h.LastToast() != "copied sha256" {
		t.Fatalf("copied %q toast %q", h.clip.Got, h.LastToast())
	}
	h.Press("j", "j", "Y") // checksums.txt lists none
	if len(h.clip.Got) != 1 || h.LastToast() != "no sha256" {
		t.Errorf("without a checksum: copied %q toast %q", h.clip.Got, h.LastToast())
	}
	out := h.Screen(118, 25)
	if !strings.Contains(out, "checksums.txt") || !strings.Contains(lineWith(out, "checksums.txt"), " -") {
		t.Errorf("no dash for a missing checksum:\n%s", out)
	}
	for _, hint := range h.v.Hints() {
		if hint.Key == "Y" && !hint.Disabled {
			t.Error("Y is enabled without a checksum")
		}
	}
}

// startDialog opens the dialog on the selected file and delivers its list.
func (h *dharness) startDialog() {
	h.Deliver(h.Hold("d")...)
	if !h.v.dl.Active() {
		h.t.Fatal("dialog not open")
	}
}

func TestDDownloadsSelectedFile(t *testing.T) {
	h := newDetailHarness(t, genericRow(), genericDetails(), false).open() // read-only may download
	h.body = func(f model.PackageFile) string { return map[int]string{2: "darwin"}[f.ID] }
	h.Press("tab", "j")
	h.startDialog()
	out := h.Screen(118, 25)
	if !strings.Contains(out, "Download file") || !strings.Contains(out, "shop-cli 3.0.1") || !strings.Contains(out, "→ ") {
		t.Fatalf("dialog:\n%s", out)
	}
	if !strings.Contains(lineWith(out, "→ "), "shop-cli_darwin_arm64.tar.gz") {
		t.Errorf("the cursor is not on the selected file:\n%s", out)
	}
	h.Deliver(h.Hold("enter")...)
	if !strings.HasPrefix(h.LastNote(), "saved ") {
		t.Fatalf("note %q toasts %q", h.LastNote(), h.Toasts)
	}
	got, err := os.ReadFile(filepath.Join(h.dir, "shop-cli_darwin_arm64.tar.gz"))
	if err != nil || string(got) != "darwin" {
		t.Fatalf("saved file: %q %v", got, err)
	}
	if len(h.got) != 1 || h.got[0].F.ID != 2 || h.got[0].P.ID != genericID || h.got[0].P.ProjectID != 4711 {
		t.Errorf("download of %+v", h.got)
	}
	if h.v.dl.Active() {
		t.Error("dialog stays open after the download")
	}
}

// slowStream announces a file and blocks until released.
type slowStream struct {
	release chan struct{}
	once    sync.Once
}

func (s *slowStream) Read([]byte) (int, error) { <-s.release; return 0, io.ErrUnexpectedEOF }
func (s *slowStream) Close() error             { s.once.Do(func() { close(s.release) }); return nil }

func TestDDuringDownloadAsksCancel(t *testing.T) {
	h := newDetailHarness(t, genericRow(), genericDetails(), true).open()
	started := make(chan struct{})
	req := download.Request{
		File: download.ArtifactFile("gitlab.com", "g/p", "build", 1, model.Artifact{Type: "archive", Name: "a.zip", Size: 10}),
		Open: func(context.Context, int64) (io.ReadCloser, int64, error) {
			close(started)
			return &slowStream{release: make(chan struct{})}, 10, nil
		},
	}
	done := make(chan error, 1)
	go func() { _, err := h.v.deps.Downloads.Run(req); done <- err }()
	<-started
	h.Press("d")
	if !h.v.dl.Active() || !strings.Contains(h.Screen(118, 25), "Cancel download?") {
		t.Fatalf("no cancel question:\n%s", h.Screen(118, 25))
	}
	if !h.v.CapturingInput() {
		t.Error("the dialog must own the keyboard")
	}
	if len(h.got) != 0 {
		t.Error("a second download started")
	}
	h.Press("y")
	if err := <-done; !errors.Is(err, download.ErrCanceled) {
		t.Errorf("download ended with %v", err)
	}
	if h.v.dl.Active() {
		t.Error("question stays open")
	}
}

func TestDownloadChecksumToast(t *testing.T) {
	row := genericRow()
	det := genericDetails()
	d := det[row.ID]
	d.Files[0].SHA256 = sumOf("something else")
	det[row.ID] = d
	h := newDetailHarness(t, row, det, true).open()
	h.startDialog()
	h.Deliver(h.Hold("enter")...)
	if h.LastNote() != "download failed: checksum mismatch" {
		t.Fatalf("note %q", h.LastNote())
	}
	if es, _ := os.ReadDir(h.dir); len(es) != 0 {
		t.Errorf("a corrupt file stays on disk: %v", es)
	}
}

// rlo is the right-to-left override, built so the source holds no bidi control.
var rlo = string(rune(0x202e))

func TestHostileDetails(t *testing.T) {
	row := genericRow()
	row.Name = "tool$(id)\x1b]52;c;ZXZpbA==\a"
	d := genericDetails()[row.ID]
	d.Package.Name = row.Name
	d.Versions[0].Version = "3.0.1\x1b[2J"
	d.Files = []model.PackageFile{file(1, "evil\x1b[31m"+rlo+"gpj.exe\n", 10, "ABC")}
	h := newDetailHarness(t, row, map[string]model.PackageDetails{row.ID: d}, true).open()
	raw := h.v.View(118, 25)
	for _, bad := range []string{"\x1b]", "\x1b[2J", "\a", rlo} {
		if strings.Contains(raw, bad) {
			t.Errorf("view holds %q", bad)
		}
	}
	for _, l := range lines(raw) {
		if strings.Contains(l, "\n") || strings.Contains(l, "\r") {
			t.Errorf("line breaks inside a line: %q", l)
		}
	}
	out := uitest.Strip(raw)
	if !strings.Contains(out, "⚠ unsafe name: copy disabled") || strings.Contains(out, "$(id)") && strings.Contains(out, "curl") {
		t.Errorf("the hostile name reached the command box:\n%s", out)
	}
	h.Press("y")
	if len(h.clip.Got) != 0 || h.LastToast() != "unsafe name: copy disabled" {
		t.Errorf("copied %q toast %q", h.clip.Got, h.LastToast())
	}
	uitest.CheckScreen(t, h.v.View)
}

func TestPackageHintsFit80(t *testing.T) {
	for _, mk := range []func() *dharness{
		func() *dharness { return newDetailHarness(t, mavenRow(), mavenDetails(), true).open() },
		func() *dharness { return newDetailHarness(t, genericRow(), genericDetails(), true).open() },
	} {
		h := mk()
		got := ui.FitHints(h.v.Hints(), 80)
		var pairs [][2]string
		keys := map[string]bool{}
		for _, hint := range got {
			pairs = append(pairs, [2]string{hint.Key, hint.Label})
			keys[hint.Key] = true
		}
		if w := 1 + uitest.HintsWidth(pairs); w > 80 {
			t.Errorf("hints take %d columns: %v", w, pairs)
		}
		for _, k := range []string{"y", "d", ":", "esc", "tab"} {
			if !keys[k] {
				t.Errorf("hint %q dropped at 80 columns: %v", k, pairs)
			}
		}
	}
	h := newDetailHarness(t, genericRow(), genericDetails(), true).open()
	full := ui.FitHints(h.v.Hints(), 200)
	var line []string
	for _, hint := range full {
		line = append(line, hint.Key+" "+hint.Label)
	}
	want := "j/k move  tab files  d download  y copy install  Y copy sha256  r refresh  : command  esc back  :q quit"
	if got := strings.Join(line, "  "); got != want {
		t.Errorf("hints = %q", got)
	}
	h.Press("tab")
	if hint := h.v.Hints()[1]; hint.Label != "versions" {
		t.Errorf("tab hint = %v", hint)
	}
}

func TestPackageReadOnly(t *testing.T) {
	h := newDetailHarness(t, npmRow(), npmDetails(), false).open()
	h.Press("y")
	if len(h.clip.Got) != 1 {
		t.Errorf("copy needs no write access: %v", h.clip.Got)
	}
	h.Press("d")
	if !h.v.dl.Active() {
		t.Error("download needs no write access")
	}
	for _, hint := range h.v.Hints() {
		if hint.Disabled {
			t.Errorf("hint %v disabled", hint)
		}
	}
}

func TestPackageRequestCount(t *testing.T) {
	h := newDetailHarness(t, npmRow(), npmDetails(), true)
	if jobs := h.v.Subscriptions(); jobs != nil {
		t.Fatalf("subscriptions = %v", jobs)
	}
	h.open()
	if got := len(h.requests()); got != 1 {
		t.Fatalf("open: %d requests", got)
	}
	h.Press("tab", "j", "k", "tab", "h", "l", "y", "Y")
	h.Deliver(uitest.Msgs(func() tea.Msg { _, c := h.v.Update(ui.TickMsg{Frame: 3}); return c })...)
	if got := len(h.requests()); got != 1 {
		t.Fatalf("moving in files and changing forms made requests: %d", got)
	}
	h.Press("j")
	if got := len(h.requests()); got != 2 {
		t.Fatalf("a new version: %d requests", got)
	}
	h.Press("r")
	if got := h.requests(); len(got) != 3 || got[2] != h.v.shownID() {
		t.Fatalf("reload: %v", got)
	}
	if n := len(h.fake.CallNames()); n != 3 {
		t.Errorf("other client calls: %v", h.fake.CallNames())
	}
}

func TestPackageGroupRowKeepsItsProject(t *testing.T) {
	row := projectPage().Items[0]
	row.ProjectID, row.ProjectPath = 4902, "shop/shop-web"
	det := npmDetails()
	for id, d := range det { // the server's own project differs from the row's
		d.Package.ProjectID, d.Package.ProjectPath = 4711, "shop/shop-api"
		det[id] = d
	}
	h := newDetailHarness(t, row, det, true).open()
	h.Press("y")
	if len(h.clip.Got) != 1 || !strings.Contains(h.clip.Got[0], "/projects/4902/") {
		t.Fatalf("copied %q", h.clip.Got)
	}
	h.Press("j", "y") // another version of the same package
	if got := h.clip.Got[len(h.clip.Got)-1]; !strings.Contains(got, "/projects/4902/") || !strings.Contains(got, "@1.7.2") {
		t.Errorf("version 1.7.2: %q", got)
	}
	h.Press("tab", "d")
	h.Deliver(h.Hold("enter")...)
	if len(h.got) != 1 || h.got[0].P.ProjectID != 4902 {
		t.Errorf("download used %+v", h.got)
	}
}

func TestListEnterOpensPackage(t *testing.T) {
	h := newHarness(t, true).open()
	h.selectRow(4)
	_, cmd := h.v.Update(uitest.Key("enter"))
	msgs := uitest.Msgs(cmd)
	if len(msgs) != 1 {
		t.Fatalf("msgs = %v", msgs)
	}
	push, ok := msgs[0].(ui.PushMsg)
	d, isDetail := push.View.(*Detail)
	if !ok || !isDetail || d.row.Name != "shop-cli" || d.row.ProjectID != 4711 {
		t.Fatalf("pushed %#v", msgs[0])
	}
	empty := newHarness(t, true)
	if _, cmd := empty.v.Update(uitest.Key("enter")); cmd != nil {
		t.Error("enter on an empty list does something")
	}
}

// The height cap cuts the command, never the note row.
func TestInstallBoxKeepsNoteUnderTheHeightCap(t *testing.T) {
	h := newDetailHarness(t, mavenRow(), mavenDetails(), true).open()
	for _, rows := range []int{14, 12, 10} {
		if out := h.Screen(80, rows); !strings.Contains(out, "needs this registry in your tool's configuration") {
			t.Errorf("%d rows lost the note:\n%s", rows, out)
		}
	}
}
