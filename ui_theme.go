package main

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"unicode"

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

// clean strips control characters so model text cannot send escape
// sequences to your terminal or hide part of a command you approve.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.In(r, unicode.Cc, unicode.Cf) {
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\t", "    "))
}

func short(s string, n int) string {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	if len(r) <= n || n < 1 {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}

func kilo(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%.1fK", float64(n)/1000)
}

func pct(n, of int) int {
	if of <= 0 {
		return 0
	}
	return n * 100 / of
}
