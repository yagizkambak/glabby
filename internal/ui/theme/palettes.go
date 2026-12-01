package theme

import "github.com/charmbracelet/lipgloss"

// techBlue is shared by the tech-innovation palette (accent2, ctx, running).
const techBlue = "#4d94ff"

// Shared Pajamas status colours of the new themes (color-safe has its own).
const (
	statusOK      = "#84d4b6"
	statusFail    = "#f15168"
	statusRunning = "#3f8edd"
	statusManual  = "#c9beef"
	statusPending = "#f7b951"
)

// pajamas builds a palette that uses the shared status colours.
func pajamas(name string, accent, accent2, dim, selected, border, onAccent, ctx, info lipgloss.Color) Palette {
	return Palette{
		Name: name, Accent: accent, Accent2: accent2, Dim: dim, Selected: selected, Border: border, OnAccent: onAccent, Ctx: ctx, Info: info,
		OK: statusOK, Fail: statusFail, Running: statusRunning, Manual: statusManual, Pending: statusPending,
	}
}

// palettes lists every theme, the default first.
var palettes = []Palette{
	pajamas("charcoal-orange", "#fc6d26", "#a989f5", "#89888b", "#2e2434", "#504955", "#171321", "#a989f5", "#5edee3"),
	{
		Name: "classic", Accent: "#f0a35e", Accent2: "#a3b6f0", Dim: "#6f7590", Selected: "#2a3252", Border: "#3b4160", OnAccent: "#1a1410", Ctx: "#b99af5", Info: "#56c8d8",
		OK: "#62d394", Fail: "#f2707a", Running: "#6cb2f5", Manual: "#b99af5", Pending: "#e6c36a",
	},
	{
		Name: "ocean-depths", Accent: "#4fb3b3", Accent2: "#a8dadc", Dim: "#6b8a99", Selected: "#1f3a4a", Border: "#2d5560", OnAccent: "#0f1a24", Ctx: "#a8dadc", Info: "#8fd3e0",
		OK: "#5fc9a0", Fail: "#e07a7a", Running: "#6fb7e0", Manual: "#9db4e0", Pending: "#e6c36a",
	},
	{
		Name: "sunset-boulevard", Accent: "#f4a261", Accent2: "#e9c46a", Dim: "#7a8a8f", Selected: "#264653", Border: "#3a5a66", OnAccent: "#1a1410", Ctx: "#e76f51", Info: "#5fb7a8",
		OK: "#6cc08b", Fail: "#e7636a", Running: "#6fb0d8", Manual: "#c9a0dc", Pending: "#e9c46a",
	},
	{
		Name: "forest-canopy", Accent: "#a4ac86", Accent2: "#c8cfa8", Dim: "#7d8471", Selected: "#2d4a2b", Border: "#3f5a3c", OnAccent: "#1a2418", Ctx: "#8fb07f", Info: "#9cc5a1",
		OK: "#7fc47a", Fail: "#e07a5f", Running: "#7fb2c9", Manual: "#b3a4cf", Pending: "#d9c27a",
	},
	{
		Name: "modern-minimalist", Accent: "#d3d3d3", Accent2: "#a9b6c2", Dim: "#708090", Selected: "#36454f", Border: "#4a5a66", OnAccent: "#1e1e1e", Ctx: "#a9b6c2", Info: "#b0c4d4",
		OK: "#8fc9a3", Fail: "#e08a8a", Running: "#8fb4d9", Manual: "#b8a8d9", Pending: "#d9c98f",
	},
	{
		Name: "golden-hour", Accent: "#f4a900", Accent2: "#d4b896", Dim: "#8a7d70", Selected: "#4a403a", Border: "#5e524a", OnAccent: "#1f1a14", Ctx: "#c9737a", Info: "#8fc1b5",
		OK: "#8fbf6a", Fail: "#e26972", Running: "#7fb0d0", Manual: "#c79ad0", Pending: "#e8cf7a",
	},
	{
		Name: "arctic-frost", Accent: "#d4e4f7", Accent2: "#7d9fd0", Dim: "#7a8699", Selected: "#2a3a52", Border: "#4a6fa5", OnAccent: "#14202f", Ctx: "#9db8de", Info: "#c0d8f0",
		OK: "#7fd1b0", Fail: "#ef8a95", Running: "#8ab8f0", Manual: "#b8a8e8", Pending: "#e8d48a",
	},
	{
		Name: "desert-rose", Accent: "#d4a5a5", Accent2: "#e8d5c4", Dim: "#8f7a80", Selected: "#5d2e46", Border: "#7a4a5f", OnAccent: "#2a1520", Ctx: "#b87d6d", Info: "#a8c8c8",
		OK: "#8fc49a", Fail: "#e8707a", Running: "#8fb0d8", Manual: "#c8a0d0", Pending: "#e0c080",
	},
	{
		Name: "tech-innovation", Accent: "#00ffff", Accent2: techBlue, Dim: "#6a7385", Selected: "#0a2a5c", Border: "#0066ff", OnAccent: "#001a33", Ctx: techBlue, Info: "#7fdcff",
		OK: "#3ee08f", Fail: "#ff5c7a", Running: techBlue, Manual: "#b07cff", Pending: "#ffd24d",
	},
	{
		Name: "botanical-garden", Accent: "#f9a620", Accent2: "#8fbf9a", Dim: "#7f8a7a", Selected: "#2f4a38", Border: "#4a7c59", OnAccent: "#1f1a10", Ctx: "#6fae82", Info: "#9fd1c0",
		OK: "#6fbf73", Fail: "#e36f51", Running: "#7fb3d9", Manual: "#c4a0d8", Pending: "#f2cf6a",
	},
	{
		Name: "midnight-galaxy", Accent: "#a490c2", Accent2: "#e6e6fa", Dim: "#7a7699", Selected: "#2b1e3e", Border: "#4a4e8f", OnAccent: "#1a1226", Ctx: "#8a8fd6", Info: "#9fc9f0",
		OK: "#7fd4a8", Fail: "#f08aa0", Running: "#8a9ff0", Manual: "#c8a8f0", Pending: "#e8d08a",
	},
	pajamas("indigo-night", "#a997e1", "#c9beef", "#89888b", "#2e2434", "#5b46b8", "#1d1424", "#f7b951", "#97acff"),
	pajamas("deep-blue", "#64a7e9", "#9dc8f2", "#88888a", "#222733", "#27599f", "#090d17", "#5edee3", "#32c5d2"),
	pajamas("pine-green", "#35b597", "#84d4b6", "#878988", "#1f2a26", "#0b645a", "#060f0c", "#b0d97b", "#5edee3"),
	pajamas("berry-red", "#f88aaf", "#fcacc5", "#8b8789", "#312428", "#9a2e5d", "#150a0e", "#f7b951", "#9dc8f2"),
	pajamas("aqua-signal", "#32c5d2", "#93f2ef", "#898889", "#222733", "#006381", "#060f0c", "#e99b60", "#b7c6ff"),
	{
		Name: "color-safe", Accent: "#5edee3", Accent2: "#b7c6ff", Dim: "#8a8888", Selected: "#28272d", Border: "#4d4b4e", OnAccent: "#18171d", Ctx: "#eebd8c", Info: "#93f2ef",
		OK: "#9dc8f2", Fail: "#fb8017", Running: "#dcdbd9", Manual: "#927cd7", Pending: "#eebd8c",
	},
}
