package ui

import (
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/domain"
)

func compactionHistory() []domain.Message {
	return []domain.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "old goal " + strings.Repeat("u", 2000)},
		{Role: "assistant", Content: "old answer " + strings.Repeat("a", 2000)},
		{Role: "user", Content: "old goal 2 " + strings.Repeat("b", 2000)},
		{Role: "assistant", Content: "old answer 2 " + strings.Repeat("c", 2000)},
		{Role: "user", Content: "recent goal"},
		{Role: "assistant", Content: "recent answer"},
	}
}

func TestCompactCommandReportsResult(t *testing.T) {
	m := newUITestModel(120, 35)
	m.agent.ContextLimit = 100000
	m.agent.History = compactionHistory()
	m.agent.LastContextTokens = 10
	m.agent.ContextBaselineEstimate = m.agent.EstimateHistoryTokens()
	m.handleCommand("/compact")
	last := m.blocks[len(m.blocks)-1]
	if last.kind != "meta" || !strings.Contains(last.text, "Nothing to compact") || !strings.Contains(last.text, "below threshold") {
		t.Errorf("no-op /compact message = %+v", last)
	}

	m.agent.ContextLimit = 1000
	m.agent.LastContextTokens = 900
	m.agent.ContextBaselineEstimate = m.agent.EstimateHistoryTokens()
	m.handleCommand("/compact")
	last = m.blocks[len(m.blocks)-1]
	if last.kind != "meta" || !strings.Contains(last.text, "History compacted:") || !strings.Contains(last.text, "->") {
		t.Errorf("compacted /compact message = %+v", last)
	}
}

func TestCompactionMsgNotifiesTUI(t *testing.T) {
	m := newUITestModel(120, 35)
	m.Update(app.CompactionMsg{Result: app.CompactionResult{
		Compacted: true, BeforeTokens: 900, AfterTokens: 400,
		SummarizedMessages: 4, KeptMessages: 2, Source: "model",
	}})
	last := m.blocks[len(m.blocks)-1]
	if last.kind != "meta" || !strings.Contains(last.text, "Auto-compacted") || !strings.Contains(last.text, "900 -> 400") {
		t.Errorf("auto-compaction TUI notice = %+v", last)
	}
}
