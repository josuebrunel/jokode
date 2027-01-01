package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestPromptGrowsToShowAllLines(t *testing.T) {
	m := newUITestModel(120, 40)
	baseHeight := m.input.Height()
	baseViewHeight := m.view.Height()

	content := "line one\nline two\nline three\nline four\nline five"
	m.Update(tea.PasteMsg{Content: content})
	if m.input.Height() != 5 {
		t.Fatalf("input height = %d, want 5", m.input.Height())
	}
	if baseViewHeight-m.view.Height() != 5-baseHeight {
		t.Errorf("view height = %d, want %d", m.view.Height(), baseViewHeight-(5-baseHeight))
	}
	prompt := ansi.Strip(m.prompt())
	for _, line := range strings.Split(content, "\n") {
		if !strings.Contains(prompt, line) {
			t.Errorf("prompt missing %q:\n%s", line, prompt)
		}
	}
}

func TestPromptHeightShrinksAndClamps(t *testing.T) {
	m := newUITestModel(120, 30)
	m.updateViewHeight()
	minView := m.view.Height()

	var many []string
	for range 40 {
		many = append(many, "a line of prompt text")
	}
	m.Update(tea.PasteMsg{Content: strings.Join(many, "\n")})
	if got, maxAllowed := m.input.Height(), m.maxPromptHeight(); got > maxAllowed {
		t.Fatalf("input height = %d, want <= %d", got, maxAllowed)
	}
	if m.view.Height() < 1 {
		t.Fatalf("view height = %d, want >= 1", m.view.Height())
	}

	m.input.Reset()
	m.updateViewHeight()
	if m.input.Height() != 2 {
		t.Errorf("input height after reset = %d, want 2", m.input.Height())
	}
	if m.view.Height() != minView {
		t.Errorf("view height after reset = %d, want %d", m.view.Height(), minView)
	}
}
