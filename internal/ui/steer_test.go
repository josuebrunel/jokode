package ui

import (
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/app"
)

func TestQueuedPromptOrderingInTranscript(t *testing.T) {
	m := newUITestModel(120, 35)
	m.cancel = func() {}
	m.blocks = []block{{kind: "assistant", text: "part one"}}
	m.input.SetValue("steer now")

	if cmd := m.submit(); cmd != nil {
		t.Fatalf("steering submit should not start a new run, got cmd")
	}
	if m.input.Value() != "" {
		t.Errorf("input should reset after queuing, got %q", m.input.Value())
	}
	if len(m.blocks) != 2 || m.blocks[1].kind != "user" || !m.blocks[1].queued || m.blocks[1].text != "steer now" {
		t.Fatalf("blocks after queue = %+v", m.blocks)
	}
	if len(m.inputHistory) != 1 || m.inputHistory[0] != "steer now" {
		t.Errorf("input history = %+v", m.inputHistory)
	}
	steered := m.agent.TakeSteering()
	if len(steered) != 1 || steered[0].Role != "user" || !strings.Contains(steered[0].Content, "steer now") || !strings.HasPrefix(steered[0].Content, "[Build mode]\n") {
		t.Errorf("steered messages = %+v", steered)
	}

	// Output from the in-flight turn must stay before the queued prompt.
	m.Update(app.DeltaMsg(" plus"))
	if m.blocks[0].text != "part one plus" {
		t.Errorf("assistant in-flight content = %q, want part one plus", m.blocks[0].text)
	}
	if m.blocks[1].kind != "user" || !m.blocks[1].queued {
		t.Errorf("queued prompt should stay after in-flight output: %+v", m.blocks)
	}

	m.Update(app.SteerAppliedMsg{Count: 1})
	if m.blocks[1].queued {
		t.Errorf("queued prompt should be applied")
	}
	m.Update(app.DeltaMsg("new answer"))
	if len(m.blocks) != 3 || m.blocks[2].kind != "assistant" || m.blocks[2].text != "new answer" {
		t.Errorf("blocks after steered turn = %+v", m.blocks)
	}
}
