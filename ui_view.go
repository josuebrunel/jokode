package main

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func (m *model) prompt() string {
	on := lipgloss.NewStyle().Background(field)
	modeLabel, modeColor := m.modeLabelColor()
	meta := on.Foreground(modeColor).Bold(true).Render(modeLabel) + on.Foreground(dim).Render(" · ") +
		on.Foreground(fg).Render(short(m.agent.model, m.mainW()-30))
	if m.agent.effort != "" {
		meta += on.Foreground(dim).Render(" · ") + on.Foreground(orange).Bold(true).Render(m.agent.effort)
	}
	return leftBar("#1f1f1f", m.mainW(), modeColor).Padding(1, 2, 0, 2).Render(m.input.View() + "\n" + meta)
}

func (m *model) status() string {
	left := muted.Render("ready")
	if m.cancel != nil {
		// A three cell block bouncing along a short track.
		pos := m.frame % 10
		if pos > 5 {
			pos = 10 - pos
		}
		left = lipgloss.NewStyle().Foreground(blue).Render(
			strings.Repeat("·", pos)+"■■■"+strings.Repeat("·", 5-pos)) +
			text.Render("  esc") + muted.Render(" interrupt")
	}
	// Show turn tokens, session tokens, context usage and cache hits.
	turn := fmt.Sprintf("turn: %s/%s", kilo(m.usage.prompt), kilo(m.usage.output))
	sess := fmt.Sprintf("session: %s/%s", kilo(m.sessionUsage.prompt), kilo(m.sessionUsage.output))
	ctx := fmt.Sprintf("ctx: %d%%", pct(m.contextUsedTokens(), m.limit))
	cache := fmt.Sprintf("%d%% cached", pct(m.sessionUsage.cached, m.sessionUsage.prompt))
	right := muted.Render(fmt.Sprintf("%s · %s · %s · %s  ", turn, sess, ctx, cache)) +
		text.Render("ctrl+o") + muted.Render(" details")
	gap := max(m.mainW()-lipgloss.Width(left)-lipgloss.Width(right), 1)
	return left + strings.Repeat(" ", gap) + right
}

func (m *model) sidebar() string {
	on := lipgloss.NewStyle().Background(panel)
	head, body := on.Foreground(fg).Bold(true), on.Foreground(dim)
	w := sideWidth - 4
	contextUsed := m.contextUsedTokens()
	lines := []string{
		head.Render(short(m.title, w)), "",
		head.Render("Context"),
		body.Render(fmt.Sprintf("Turn: %s/%s · %s", kilo(m.usage.prompt), kilo(m.usage.output), formatCost(m.turnCost()))),
		body.Render(fmt.Sprintf("Session: %s/%s · %s", kilo(m.sessionUsage.prompt), kilo(m.sessionUsage.output), formatCost(m.sessionCost()))),
		body.Render(fmt.Sprintf("Context: %d%% used (%s)", pct(contextUsed, m.limit), formatContextUsage(contextUsed, m.limit))),
		body.Render(fmt.Sprintf("Cache: %d%% hit", pct(m.sessionUsage.cached, m.sessionUsage.prompt))),
	}
	if caps := m.budgetCaps(); caps.Enabled() {
		lines = append(lines, body.Render("Budget: "+budgetCapLabel(caps)))
	}
	lines = append(lines, "", head.Render("Tools"))
	for _, t := range []struct{ name, note string }{
		{"read", "auto"}, {"write", "asks"}, {"edit", "asks"}, {"bash", "asks"},
	} {
		lines = append(lines, on.Foreground(green).Render("• ")+head.Render(t.name)+body.Render(" "+t.note))
	}
	// Pin the directory and branch to the bottom.
	for len(lines) < m.height-4 {
		lines = append(lines, "")
	}
	lines = append(lines, body.Render(short(m.where, w)))
	return on.Width(sideWidth).Height(m.height-1).MaxHeight(m.height-1).Padding(1, 2).
		Render(strings.Join(lines, "\n"))
}

func (m *model) View() tea.View {
	var screen string
	if m.width > 0 {
		mainView := m.view.View()
		if m.sel.active {
			mainView = m.highlightSelection(mainView)
		}
		pickerOpen := m.picker != nil && m.picker.open
		variantOpen := m.variantPicker != nil
		listPickerOpen := m.listPicker != nil
		keyPromptOpen := m.keyPrompt != nil
		switch {
		case keyPromptOpen:
			mainView = lipgloss.Place(m.mainW(), max(m.height-9, 1), lipgloss.Center, lipgloss.Center, m.keyPromptView())
		case variantOpen:
			mainView = lipgloss.Place(m.mainW(), max(m.height-9, 1), lipgloss.Center, lipgloss.Center, m.variantPickerView())
		case pickerOpen:
			mainView = lipgloss.Place(m.mainW(), max(m.height-9, 1), lipgloss.Center, lipgloss.Center, m.pickerView())
		case listPickerOpen:
			mainView = lipgloss.Place(m.mainW(), max(m.height-9, 1), lipgloss.Center, lipgloss.Center, m.listPickerView())
		}
		parts := []string{mainView, "", m.waiting()}
		if !pickerOpen && !variantOpen && !listPickerOpen && !keyPromptOpen {
			if c := m.completionView(); c != "" {
				parts = append(parts, "", c)
			}
		}
		parts = append(parts, "", m.prompt(), m.status())
		screen = lipgloss.NewStyle().Width(m.width - m.sideW()).PaddingLeft(2).Render(strings.Join(parts, "\n"))
		if m.sideW() > 0 {
			screen = lipgloss.JoinHorizontal(lipgloss.Top, screen, m.sidebar())
		}
	}
	v := tea.NewView(screen)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
