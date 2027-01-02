package main

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var variantOptions = []string{"", "low", "medium", "high"}

type variantPicker struct {
	open            bool
	selected        int
	fromModelPicker bool
}

func variantLabel(value string) string {
	if value == "" {
		return "default"
	}
	return value
}

func variantDescription(value string) string {
	switch value {
	case "":
		return "provider default"
	case "low":
		return "low reasoning effort"
	case "medium":
		return "medium reasoning effort"
	case "high":
		return "high reasoning effort"
	default:
		return "custom reasoning effort"
	}
}

func variantIndex(value string) int {
	for i, opt := range variantOptions {
		if opt == value {
			return i
		}
	}
	return 0
}

func (v *variantPicker) move(delta int) {
	if len(variantOptions) == 0 {
		return
	}
	v.selected = (v.selected + delta + len(variantOptions)) % len(variantOptions)
}

func (v *variantPicker) current() string {
	if v.selected < 0 || v.selected >= len(variantOptions) {
		return ""
	}
	return variantOptions[v.selected]
}

func (m *model) openVariantPicker(fromModelPicker bool) tea.Cmd {
	current := ""
	if m.agent != nil {
		current = m.agent.effort
	}
	if fromModelPicker && m.picker != nil {
		current = m.picker.variant
	}
	m.variantPicker = &variantPicker{
		open:            true,
		selected:        variantIndex(current),
		fromModelPicker: fromModelPicker,
	}
	return nil
}

func (m *model) handleVariantPickerKey(key string) tea.Cmd {
	p := m.variantPicker
	if p == nil {
		return nil
	}
	switch key {
	case "esc":
		m.variantPicker = nil
	case "up", "k":
		p.move(-1)
	case "down", "j", "tab":
		p.move(1)
	case "enter":
		m.confirmVariantPicker()
	case "1", "2", "3", "4":
		idx := int(key[0] - '1')
		if idx < len(variantOptions) {
			p.selected = idx
			m.confirmVariantPicker()
		}
	}
	return nil
}

func (m *model) confirmVariantPicker() {
	p := m.variantPicker
	if p == nil {
		return
	}
	value := p.current()
	fromModelPicker := p.fromModelPicker
	m.variantPicker = nil
	if fromModelPicker && m.picker != nil {
		m.picker.variant = value
		return
	}
	prev := ""
	if m.agent != nil {
		prev = m.agent.effort
		m.agent.effort = value
	}
	if m.store != nil {
		if err := m.store.SetVariant(value); err != nil {
			if m.agent != nil {
				m.agent.effort = prev
			}
			m.add("warn", fmt.Sprintf("Failed to save variant: %v", err))
			return
		}
	}
	m.add("meta", fmt.Sprintf("Variant changed to %s", variantLabel(value)))
}

func (m *model) variantPickerView() string {
	p := m.variantPicker
	if p == nil {
		return ""
	}
	contentW := min(max(m.mainW()-20, 26), 60)
	panelW := contentW + 6
	on := lipgloss.NewStyle().Background(panel)
	textOn := on.Foreground(fg)
	mutedOn := on.Foreground(dim)
	strongOn := on.Foreground(fg).Bold(true)
	selected := lipgloss.NewStyle().
		Background(selectBg).
		Foreground(fg).
		Bold(true).
		Width(contentW)

	lines := []string{
		strongOn.Render("Reasoning variant"),
		mutedOn.Render("Choose the reasoning effort for the active model"),
		"",
	}
	for i, opt := range variantOptions {
		label := variantLabel(opt)
		desc := variantDescription(opt)
		row := " " + label + "  " + desc
		if i == p.selected {
			lines = append(lines, selected.Render(row))
		} else {
			lines = append(lines, textOn.Render(" "+label)+mutedOn.Render("  "+desc))
		}
	}
	lines = append(lines,
		"",
		mutedOn.Render(" ↑/↓ select  ·  enter confirm  ·  esc cancel"),
	)
	if p.fromModelPicker {
		lines = append(lines, mutedOn.Render(" Applied when you select a model"))
	}
	box := lipgloss.NewStyle().
		Background(panel).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#3a3a3a")).
		Padding(1, 2).
		Width(panelW)
	return box.Render(strings.Join(lines, "\n"))
}
