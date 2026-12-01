package about

import (
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

var testBanner = []string{"██   ██", "██", "██", "██", "██", "██", "██"}

func bannerView(t *testing.T) *View {
	t.Helper()
	h := newHarness(t).open()
	h.v.banner = testBanner
	return h.v
}

func TestAboutBannerReplacesBadge(t *testing.T) {
	v := bannerView(t)
	for _, tc := range []struct {
		w, h int
		want bool
	}{{118, 25, true}, {118, 24, false}, {118, 40, true}, {80, 19, false}, {80, 37, true}, {80, 36, false}, {40, 60, false}} {
		out := uitest.Strip(v.View(tc.w, tc.h))
		if got := strings.Contains(out, "██   ██"); got != tc.want {
			t.Errorf("%dx%d: banner = %v, want %v", tc.w, tc.h, got, tc.want)
		}
		heading, _, _ := strings.Cut(out, "┌")
		if got := strings.Contains(heading, app.Name); got == tc.want {
			t.Errorf("%dx%d: badge = %v, want %v", tc.w, tc.h, got, !tc.want)
		}
	}
}

func TestAboutBannerKeepsEveryBox(t *testing.T) {
	out := uitest.Strip(bannerView(t).View(118, 25))
	for _, want := range []string{"application", "session", "files", "links", "diagnostics", app.Tagline} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q with the banner", want)
		}
	}
}

func TestAboutBannerFits(t *testing.T) {
	v := bannerView(t)
	uitest.CheckScreen(t, v.View)
}

func TestAboutBannerGolden(t *testing.T) {
	h := newHarness(t).open()
	h.v.banner = app.Banner()
	uitest.Golden(t, "testdata/about_118x25_banner.golden", h.Screen(118, 25))
}
