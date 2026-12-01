package app

import (
	_ "embed" // the banner text
	"strings"
)

// bannerName is the name the banner spells.
const bannerName = "glabby"

//go:embed banner.txt
var bannerText string

// Banner is the app name in block characters, one string per line, or nil
// when no banner spells the current Name.
func Banner() []string { return banner(Name) }

func banner(name string) []string {
	if name != bannerName {
		return nil
	}
	return strings.Split(strings.TrimRight(bannerText, "\n"), "\n")
}
