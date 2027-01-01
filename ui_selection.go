package main

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) clearSelection() {
	m.sel = textSelection{}
}

func (m *model) pointInViewport(x, y int) bool {
	if m.width == 0 || m.height == 0 || m.view.Height() == 0 {
		return false
	}
	return x >= 2 && x < 2+m.mainW() && y >= 0 && y < m.view.Height()
}

func (m *model) clampViewportPoint(x, y int) selectionPos {
	col := x - 2
	if col < 0 {
		col = 0
	}
	if w := m.mainW(); col >= w {
		col = max(w-1, 0)
	}
	row := y
	if row < 0 {
		row = 0
	}
	if h := m.view.Height(); h > 0 && row >= h {
		row = h - 1
	}
	return selectionPos{row: row, col: col}
}

func (m *model) selectionBounds() (selectionPos, selectionPos, bool) {
	if !m.sel.active {
		return selectionPos{}, selectionPos{}, false
	}
	start, end := m.sel.anchor, m.sel.cursor
	if start.row > end.row || (start.row == end.row && start.col > end.col) {
		start, end = end, start
	}
	return start, end, true
}

func (m *model) selectionText() string {
	start, end, ok := m.selectionBounds()
	if !ok || start == end {
		return ""
	}
	rows := strings.Split(ansi.Strip(m.view.View()), "\n")
	var parts []string
	for row := start.row; row <= end.row && row < len(rows); row++ {
		if row < 0 {
			continue
		}
		plain := strings.TrimRight(rows[row], " ")
		width := ansi.StringWidth(plain)
		startCol, endCol := 0, width
		if row == start.row {
			startCol = start.col
		}
		if row == end.row {
			endCol = end.col + 1
		}
		if startCol < 0 {
			startCol = 0
		}
		if endCol > width {
			endCol = width
		}
		if endCol <= startCol || startCol >= width {
			parts = append(parts, "")
			continue
		}
		parts = append(parts, strings.TrimRight(ansi.Cut(plain, startCol, endCol), " "))
	}
	return strings.TrimRight(strings.Join(parts, "\n"), "\n")
}

func (m *model) highlightSelection(content string) string {
	start, end, ok := m.selectionBounds()
	if !ok || start == end {
		return content
	}
	lines := strings.Split(content, "\n")
	for row := start.row; row <= end.row && row < len(lines); row++ {
		if row < 0 {
			continue
		}
		plain := strings.TrimRight(ansi.Strip(lines[row]), " ")
		width := ansi.StringWidth(plain)
		if width == 0 {
			continue
		}
		startCol, endCol := 0, width
		if row == start.row {
			startCol = start.col
		}
		if row == end.row {
			endCol = end.col + 1
		}
		if startCol < 0 {
			startCol = 0
		}
		if endCol > width {
			endCol = width
		}
		if endCol <= startCol || startCol >= width {
			continue
		}
		lines[row] = lipgloss.StyleRanges(lines[row], lipgloss.NewRange(startCol, endCol, selectionStyle))
	}
	return strings.Join(lines, "\n")
}

func (m *model) modeLabelColor() (string, color.Color) {
	if m.planMode {
		return "Plan", blue
	}
	return "Build", red
}
