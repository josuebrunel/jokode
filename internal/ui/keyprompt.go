package ui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/josuebrunel/jokod/internal/format"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type apiKeyPrompt struct {
	choice  modelChoice
	variant string
	input   string
	err     string
}

func (m *model) handleKeyPromptKey(key string, text string) tea.Cmd {
	p := m.keyPrompt
	if p == nil {
		return nil
	}
	switch key {
	case "esc":
		m.keyPrompt = nil
		m.Add("meta", "API key entry cancelled")
	case "ctrl+u":
		p.input = ""
		p.err = ""
	case "ctrl+v":
		return pasteFromClipboard()
	case "backspace":
		r := []rune(p.input)
		if len(r) > 0 {
			p.input = string(r[:len(r)-1])
			p.err = ""
		}
	case "enter":
		m.submitAPIKeyPrompt()
	default:
		if text != "" {
			cleaned := format.Clean(text)
			if cleaned != "" {
				p.input += cleaned
				p.err = ""
			}
		}
	}
	return nil
}

func (m *model) pasteAPIKey(content string) {
	p := m.keyPrompt
	if p == nil {
		return
	}
	var b strings.Builder
	for _, r := range content {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	if b.Len() == 0 {
		return
	}
	p.input += b.String()
	p.err = ""
}

func (m *model) submitAPIKeyPrompt() {
	p := m.keyPrompt
	if p == nil {
		return
	}
	key := strings.TrimSpace(p.input)
	if key == "" {
		p.err = "API key cannot be empty"
		return
	}
	if m.store == nil {
		p.err = "domain.Session store not available"
		return
	}
	if err := m.store.SetProviderAPIKey(p.choice.Provider, key); err != nil {
		p.err = err.Error()
		return
	}
	if err := applyModelChoice(m.store, m.agent, p.choice, p.variant); err != nil {
		p.err = err.Error()
		return
	}
	m.refreshModelName()
	m.keyPrompt = nil
	m.completeDismissed = false
	meta := fmt.Sprintf("Model changed to %s (%s)", p.choice.Model, p.choice.ProviderLabel)
	if p.variant != "" {
		meta += fmt.Sprintf(" · %s", p.variant)
	}
	m.Add("meta", meta)
}

func (m *model) keyPromptView() string {
	p := m.keyPrompt
	if p == nil {
		return ""
	}
	contentW := min(max(m.mainW()-20, 26), 60)
	panelW := contentW + 6
	on := lipgloss.NewStyle().Background(panel)
	textOn := on.Foreground(fg)
	mutedOn := on.Foreground(dim)
	strongOn := on.Foreground(fg).Bold(true)
	fieldOn := lipgloss.NewStyle().Background(field)

	inputText := "Paste or type API key"
	inputStyle := mutedOn
	if p.input != "" {
		r := []rune(p.input)
		if maxLen := max(contentW-2, 1); len(r) > maxLen {
			r = r[len(r)-maxLen:]
		}
		inputText = strings.Repeat("•", len(r)) + "▌"
		inputStyle = textOn
	}
	gap := max(contentW-lipgloss.Width(inputText)-1, 1)
	fieldLine := fieldOn.Render(" " + inputStyle.Render(inputText) + strings.Repeat(" ", gap))

	lines := []string{
		strongOn.Render("API key required"),
		"",
		textOn.Render(fmt.Sprintf("%s / %s", p.choice.ProviderLabel, p.choice.Model)),
		mutedOn.Render(fmt.Sprintf("Saved to providers.%s.api_key in %s", p.choice.Provider, m.store.ConfigPath())),
		"",
		fieldLine,
		"",
		mutedOn.Render(" enter save  ·  ctrl+v paste  ·  esc cancel"),
	}
	if p.err != "" {
		lines = append(lines, warn.Render(" "+p.err))
	}

	box := lipgloss.NewStyle().
		Background(panel).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#3a3a3a")).
		Padding(1, 2).
		Width(panelW)
	return box.Render(strings.Join(lines, "\n"))
}
