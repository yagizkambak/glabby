package app

import (
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBannerOnlyForItsName(t *testing.T) {
	for _, name := range []string{"another-name", "", "Glabby", "glabby2"} {
		if b := banner(name); b != nil {
			t.Errorf("banner(%q) = %q", name, b)
		}
	}
	if got := len(banner("glabby")); got != 7 {
		t.Errorf("lines = %d, want 7", got)
	}
}

func TestBannerText(t *testing.T) {
	for i, l := range banner("glabby") {
		if w := utf8.RuneCountInString(l); w > 56 {
			t.Errorf("line %d is %d wide", i, w)
		}
		if rest := strings.Trim(strings.NewReplacer("▀", "", "▄", "", "█", "").Replace(l), " "); rest != "" {
			t.Errorf("line %d has %q", i, rest)
		}
	}
}

func TestBannerIsTheBrandFile(t *testing.T) {
	brand, err := os.ReadFile("../../assets/brand/terminal-banner.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(brand) != bannerText {
		t.Error("internal/app/banner.txt differs from assets/brand/terminal-banner.txt")
	}
}
