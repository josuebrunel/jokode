package ui

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// ---------------------------------------------------------------- theme

var (
	panel    = lipgloss.Color("#161616")
	field    = lipgloss.Color("#1f1f1f")
	fg       = lipgloss.Color("#e6e6e6")
	dim      = lipgloss.Color("#808080")
	blue     = lipgloss.Color("#7aa2f7")
	green    = lipgloss.Color("#9ece6a")
	red      = lipgloss.Color("#f7768e")
	orange   = lipgloss.Color("#ffaa44")
	selectBg = lipgloss.Color("#2b4a7a")

	text           = lipgloss.NewStyle().Foreground(fg)
	muted          = lipgloss.NewStyle().Foreground(dim)
	strong         = lipgloss.NewStyle().Foreground(fg).Bold(true)
	warn           = lipgloss.NewStyle().Foreground(orange).Bold(true)
	selectionStyle = lipgloss.NewStyle().Background(selectBg).Foreground(fg)
)

const sideWidth = 40

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// leftBar is the opencode look: a thick coloured bar on a filled panel.
func leftBar(bg string, width int, accent color.Color) lipgloss.Style {
	c := lipgloss.Color(bg)
	return lipgloss.NewStyle().
		Border(lipgloss.ThickBorder(), false, false, false, true).
		BorderForeground(accent).
		Background(c).
		Width(width)
}
