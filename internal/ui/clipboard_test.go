package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/domain"
)

func newUITestModel(width, height int) *model {
	agent := &app.Agent{Model: "test-model", History: []domain.Message{{Role: "system"}}}
	m := NewModel(agent, nil)
	m.width, m.height = width, height
	m.input.SetWidth(m.mainW() - 5)
	m.view.SetWidth(m.mainW())
	m.view.SetHeight(max(height-9, 1))
	return m
}

func runClipboardStub(t *testing.T) *string {
	t.Helper()
	var copied string
	old := clipboardWrite
	clipboardWrite = func(s string) error {
		copied = s
		return nil
	}
	t.Cleanup(func() { clipboardWrite = old })
	return &copied
}

func TestPromptModeColors(t *testing.T) {
	m := newUITestModel(120, 35)
	label, col := m.modeLabelColor()
	if label != "Build" || col != red {
		t.Fatalf("build mode = %q %v, want Build red", label, col)
	}
	if !strings.Contains(m.prompt(), "Build") {
		t.Errorf("build prompt missing Build label")
	}

	m.planMode = true
	label, col = m.modeLabelColor()
	if label != "Plan" || col != blue {
		t.Fatalf("plan mode = %q %v, want Plan blue", label, col)
	}
	if !strings.Contains(m.prompt(), "Plan") {
		t.Errorf("plan prompt missing Plan label")
	}
}

func TestMouseSelectionCopiesText(t *testing.T) {
	copied := runClipboardStub(t)
	m := newUITestModel(120, 35)
	m.Add("assistant", "alpha beta")

	// Viewport starts at screen column 2. The assistant block is padded left
	// by 2 cells, so "alpha" occupies columns 2..6 in the viewport.
	if _, cmd := m.Update(tea.MouseClickMsg{X: 4, Y: 0, Button: tea.MouseLeft}); cmd != nil {
		t.Fatalf("unexpected click cmd")
	}
	if !m.sel.active || !m.sel.dragging {
		t.Fatal("click should start selection")
	}
	if _, cmd := m.Update(tea.MouseMotionMsg{X: 8, Y: 0, Button: tea.MouseLeft}); cmd != nil {
		t.Fatalf("unexpected motion cmd")
	}
	_, cmd := m.Update(tea.MouseReleaseMsg{X: 8, Y: 0, Button: tea.MouseLeft})
	if cmd == nil {
		t.Fatal("release should schedule clipboard copy")
	}
	cmd()
	if *copied != "alpha" {
		t.Fatalf("copied %q, want alpha", *copied)
	}
	if m.notice != "Copied selection to clipboard" {
		t.Errorf("notice = %q", m.notice)
	}
}

func TestCopyCommandCopiesLastAssistantMessage(t *testing.T) {
	copied := runClipboardStub(t)
	m := newUITestModel(120, 35)
	m.blocks = []block{
		{kind: "assistant", text: "old answer"},
		{kind: "user", text: "again"},
		{kind: "assistant", text: " newest\nanswer "},
	}
	cmd := m.handleCommand("/copy")
	if cmd == nil {
		t.Fatal("/copy should schedule clipboard copy")
	}
	cmd()
	if *copied != "newest\nanswer" {
		t.Fatalf("copied %q, want newest\\nanswer", *copied)
	}
	if m.notice != "Copied last response to clipboard" {
		t.Errorf("notice = %q", m.notice)
	}
}

func TestCopyCommandFallsBackToHistory(t *testing.T) {
	copied := runClipboardStub(t)
	m := newUITestModel(120, 35)
	m.agent.History = append(m.agent.History, domain.Message{Role: "assistant", Content: "from history"})
	cmd := m.handleCommand("/copy")
	if cmd == nil {
		t.Fatal("/copy should copy resumed history")
	}
	cmd()
	if *copied != "from history" {
		t.Fatalf("copied %q, want from history", *copied)
	}
}

func TestCopyCommandWithoutMessageWarns(t *testing.T) {
	m := newUITestModel(120, 35)
	if cmd := m.handleCommand("/copy"); cmd != nil {
		t.Fatal("/copy with no assistant message should not copy")
	}
	if len(m.blocks) == 0 || m.blocks[len(m.blocks)-1].kind != "warn" || !strings.Contains(m.blocks[len(m.blocks)-1].text, "Nothing to copy") {
		t.Fatalf("blocks = %+v, want warn block", m.blocks)
	}
}
