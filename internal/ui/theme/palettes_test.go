package theme

import (
	"math"
	"reflect"
	"regexp"
	"strconv"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

var hexRE = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func fields(p Palette) map[string]lipgloss.Color {
	return map[string]lipgloss.Color{
		"Accent": p.Accent, "Accent2": p.Accent2, "Dim": p.Dim, "Selected": p.Selected,
		"Border": p.Border, "OnAccent": p.OnAccent, "Ctx": p.Ctx, "Info": p.Info,
		"OK": p.OK, "Fail": p.Fail, "Running": p.Running, "Manual": p.Manual, "Pending": p.Pending,
	}
}

func lum(c lipgloss.Color) float64 {
	s := string(c)
	ch := func(i int) float64 {
		v, _ := strconv.ParseUint(s[i:i+2], 16, 8)
		f := float64(v) / 255
		if f <= 0.03928 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(1) + 0.7152*ch(3) + 0.0722*ch(5)
}

func contrast(a, b lipgloss.Color) float64 {
	la, lb := lum(a), lum(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func TestNames(t *testing.T) {
	n := Names()
	want := []string{"charcoal-orange", "classic", "ocean-depths", "sunset-boulevard", "forest-canopy", "modern-minimalist", "golden-hour", "arctic-frost", "desert-rose", "tech-innovation", "botanical-garden", "midnight-galaxy", "indigo-night", "deep-blue", "pine-green", "berry-red", "aqua-signal", "color-safe"}
	if !reflect.DeepEqual(n, want) || n[0] != Default {
		t.Fatalf("names = %v", n)
	}
	seen := map[string]bool{}
	for _, x := range n {
		if seen[x] {
			t.Fatalf("duplicate %q", x)
		}
		seen[x] = true
	}
}

func TestPalettes(t *testing.T) {
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			p, ok := Lookup(name)
			if !ok || p.Name != name {
				t.Fatalf("lookup %q", name)
			}
			checkHex(t, p)
			checkContrast(t, p)
			checkDistinctStatus(t, p)
		})
	}
}

func checkHex(t *testing.T, p Palette) {
	t.Helper()
	for role, c := range fields(p) {
		if !hexRE.MatchString(string(c)) {
			t.Errorf("%s.%s = %q not #rrggbb", p.Name, role, c)
		}
	}
}

func checkContrast(t *testing.T, p Palette) {
	t.Helper()
	const bg = lipgloss.Color("#1e1e1e")
	for _, role := range []string{"Accent", "Accent2", "Dim", "Info", "OK", "Fail", "Running", "Manual", "Pending"} {
		if c := contrast(fields(p)[role], bg); c < 3.0 {
			t.Errorf("%s.%s contrast %.2f < 3.0", p.Name, role, c)
		}
	}
	if c := contrast(p.OnAccent, p.Accent); c < 4.5 {
		t.Errorf("%s OnAccent/Accent %.2f < 4.5", p.Name, c)
	}
	if c := contrast(p.OnAccent, p.Ctx); c < 4.5 {
		t.Errorf("%s OnAccent/Ctx %.2f < 4.5", p.Name, c)
	}
}

func checkDistinctStatus(t *testing.T, p Palette) {
	t.Helper()
	st := []lipgloss.Color{p.OK, p.Fail, p.Running, p.Manual, p.Pending}
	for i := range st {
		for j := i + 1; j < len(st); j++ {
			if st[i] == st[j] {
				t.Errorf("%s status colours %d and %d equal", p.Name, i, j)
			}
		}
	}
}

func TestApply(t *testing.T) {
	t.Cleanup(func() { _ = Apply("") })
	if err := Apply("nope"); err == nil {
		t.Fatal("unknown theme accepted")
	}
	if Current() != Default {
		t.Fatalf("current = %q", Current())
	}
	before := ColorAccent
	if err := Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	if Current() != "tech-innovation" || ColorAccent != "#00ffff" || ColorAccent == before {
		t.Fatalf("apply failed: %q %q", Current(), ColorAccent)
	}
	if got := Key.GetForeground(); got != lipgloss.Color("#00ffff") {
		t.Errorf("Key fg = %v", got)
	}
	if got := Badge.GetBackground(); got != lipgloss.Color("#00ffff") {
		t.Errorf("Badge bg = %v", got)
	}
	if err := Apply(""); err != nil || Current() != Default || ColorAccent != "#fc6d26" {
		t.Fatalf("apply default: %v %q", err, ColorAccent)
	}
}

// TestStatusOnSelected checks that status colours stay readable on the
// selected-row background. "classic" is exempt: its values predate themes and
// must not change.
func TestStatusOnSelected(t *testing.T) {
	for _, name := range Names() {
		if name == "classic" {
			continue
		}
		p, _ := Lookup(name)
		for role, c := range map[string]lipgloss.Color{"OK": p.OK, "Fail": p.Fail, "Running": p.Running, "Manual": p.Manual, "Pending": p.Pending} {
			if r := contrast(c, p.Selected); r < 3.0 {
				t.Errorf("%s.%s on Selected: %.2f < 3.0 (%s on %s)", name, role, r, c, p.Selected)
			}
		}
	}
}

func TestAlias(t *testing.T) {
	t.Cleanup(func() { _ = Apply("") })
	for _, n := range Names() {
		if n == Alias {
			t.Fatal("alias listed in Names")
		}
	}
	a, ok := Lookup(Alias)
	if !ok || a.Name != Default {
		t.Fatalf("lookup alias = %q %v", a.Name, ok)
	}
	_ = Apply("ocean-depths")
	if err := Apply(Alias); err != nil || Current() != Default {
		t.Fatalf("apply alias: %v %q", err, Current())
	}
}

type mat [3][3]float64

var (
	deutan = mat{{.367322, .860646, -.227968}, {.280085, .672501, .047413}, {-.011820, .042940, .968881}}
	protan = mat{{.152286, 1.052583, -.204868}, {.114503, .786281, .099216}, {-.003882, -.048116, 1.051998}}
	tritan = mat{{1.255528, -.076749, -.178779}, {-.078411, .930809, .147602}, {.004733, .691367, .303900}}
	ident  = mat{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}
)

func lin(v uint64) float64 {
	f := float64(v) / 255
	if f <= 0.04045 {
		return f / 12.92
	}
	return math.Pow((f+0.055)/1.055, 2.4)
}

// lab simulates a colour vision type on c and returns CIE Lab (D65).
func lab(c lipgloss.Color, m mat) [3]float64 {
	s := string(c)
	var rgb [3]float64
	for i := range rgb {
		v, _ := strconv.ParseUint(s[1+2*i:3+2*i], 16, 8)
		rgb[i] = lin(v)
	}
	var o [3]float64
	for i := range o {
		o[i] = math.Min(1, math.Max(0, m[i][0]*rgb[0]+m[i][1]*rgb[1]+m[i][2]*rgb[2]))
	}
	x := 0.4124564*o[0] + 0.3575761*o[1] + 0.1804375*o[2]
	y := 0.2126729*o[0] + 0.7151522*o[1] + 0.0721750*o[2]
	z := 0.0193339*o[0] + 0.1191920*o[1] + 0.9503041*o[2]
	f := func(t float64) float64 {
		if t > 216.0/24389 {
			return math.Cbrt(t)
		}
		return (24389.0/27*t + 16) / 116
	}
	fx, fy, fz := f(x/0.95047), f(y), f(z/1.08883)
	return [3]float64{116*fy - 16, 500 * (fx - fy), 200 * (fy - fz)}
}

func minStatusDistance(p Palette) float64 {
	st := []lipgloss.Color{p.OK, p.Fail, p.Running, p.Manual, p.Pending}
	best := math.MaxFloat64
	for _, m := range []mat{ident, deutan, protan, tritan} {
		for i := range st {
			for j := i + 1; j < len(st); j++ {
				a, b := lab(st[i], m), lab(st[j], m)
				d := math.Sqrt((a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2]))
				best = math.Min(best, d)
			}
		}
	}
	return best
}

// TestStatusColoursColourBlind: in the seven Pajamas themes no two status
// colours may be closer than 20 (CIE76) under normal vision or simulated
// deuteranopia, protanopia and tritanopia.
func TestStatusColoursColourBlind(t *testing.T) {
	for _, name := range []string{"charcoal-orange", "indigo-night", "deep-blue", "pine-green", "berry-red", "aqua-signal", "color-safe"} {
		p, ok := Lookup(name)
		if !ok {
			t.Fatalf("no theme %q", name)
		}
		if d := minStatusDistance(p); d < 20 {
			t.Errorf("%s: min status distance %.1f < 20", name, d)
		}
	}
	p, _ := Lookup("color-safe")
	p.Running = p.OK // break one colour: the check must notice
	if d := minStatusDistance(p); d >= 20 {
		t.Errorf("broken palette passed with %.1f", d)
	}
}
