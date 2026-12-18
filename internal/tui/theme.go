package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// Colors are 24-bit; Bubble Tea downsamples them for terminals with fewer.
var (
	accent    = lipgloss.Color("#E5A44B") // amber, like the game's UI
	accentDim = lipgloss.Color("#8A6A3A")
	muted     = lipgloss.Color("#7C7C7C")
	faint     = lipgloss.Color("#4A4A4A")
	green     = lipgloss.Color("#8BC37A")
	red       = lipgloss.Color("#E06C6C")
	yellow    = lipgloss.Color("#E5C55B")
	cyan      = lipgloss.Color("#6CC3D0")

	// imageBG is what transparent image pixels are blended over, and the
	// fill of an image that isn't loaded.
	imageBG color.Color = lipgloss.Color("#1E1E1E")
)

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(accent)
	boldStyle   = lipgloss.NewStyle().Bold(true)
	dimStyle    = lipgloss.NewStyle().Foreground(muted)
	errStyle    = lipgloss.NewStyle().Foreground(red)
	okStyle     = lipgloss.NewStyle().Foreground(green)
	warnStyle   = lipgloss.NewStyle().Foreground(yellow)
	noticeStyle = lipgloss.NewStyle().Foreground(cyan)

	logoStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#1A1A1A")).Background(accent).Padding(0, 1)
	tabStyle  = lipgloss.NewStyle().Foreground(muted).Padding(0, 1)
	tabActive = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#1A1A1A")).Background(accent).Padding(0, 1)

	panelStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(faint).Padding(0, 1)
)

// badge is a small colored label, e.g. "explicit" or "update".
func badge(text string, fg color.Color) string {
	return lipgloss.NewStyle().Foreground(fg).Render("[" + text + "]")
}
