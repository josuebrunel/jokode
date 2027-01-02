package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
)

func TestInputHistoryUpDown(t *testing.T) {
	m := newUITestModel(120, 35)
	m.input.SetValue("first prompt")
	m.submit()
	m.cancel = nil
	m.input.SetValue("second prompt")
	m.submit()
	m.cancel = nil

	if len(m.inputHistory) != 2 || m.inputHistory[0] != "first prompt" || m.inputHistory[1] != "second prompt" {
		t.Fatalf("inputHistory = %+v", m.inputHistory)
	}
	m.input.SetValue("draft text")

	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.input.Value(); got != "second prompt" {
		t.Fatalf("up 1 = %q, want second prompt", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.input.Value(); got != "first prompt" {
		t.Fatalf("up 2 = %q, want first prompt", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.input.Value(); got != "first prompt" {
		t.Fatalf("up at oldest = %q, want first prompt", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := m.input.Value(); got != "second prompt" {
		t.Fatalf("down 1 = %q, want second prompt", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := m.input.Value(); got != "draft text" {
		t.Fatalf("down restored draft = %q, want draft text", got)
	}
}

func TestInputHistoryFromResumedSession(t *testing.T) {
	m := newUITestModel(120, 35)
	m.ApplySession(&domain.Session{
		ID:    "sess-history",
		Title: "history",
		Messages: []domain.Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "[Plan mode (read-only)]\nold question"},
			{Role: "assistant", Content: "old answer"},
			{Role: "user", Content: "[Build mode]\nnewer question"},
			{Role: "assistant", Content: "newer answer"},
		},
	})
	if len(m.inputHistory) != 2 || m.inputHistory[0] != "old question" || m.inputHistory[1] != "newer question" {
		t.Fatalf("resumed inputHistory = %+v", m.inputHistory)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.input.Value(); got != "newer question" {
		t.Fatalf("up after resume = %q, want newer question", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.input.Value(); got != "old question" {
		t.Fatalf("second up after resume = %q, want old question", got)
	}
}

func TestInputHistorySkipsCommandsAndResetsOnEdit(t *testing.T) {
	m := newUITestModel(120, 35)
	m.input.SetValue("/copy")
	m.submit()
	if len(m.inputHistory) != 0 {
		t.Fatalf("slash commands should not enter history: %+v", m.inputHistory)
	}
	m.recordInputHistory("one")
	m.input.SetValue("draft")
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.input.Value(); got != "one" {
		t.Fatalf("up = %q, want one", got)
	}
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if m.historyIdx != len(m.inputHistory) {
		t.Errorf("editing recalled input should reset history index, got %d", m.historyIdx)
	}
}
