package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/josuebrunel/jokod/internal/app"
)

func TestTranscriptFoldsThoughtAndHidesModeNote(t *testing.T) {
	m := newUITestModel(120, 35)
	m.Update(app.ThoughtMsg{})
	m.Update(app.ThoughtDeltaMsg("secret plan"))
	m.Update(app.DeltaMsg("Hey! Ready when you are."))

	content := ansi.Strip(m.view.GetContent())
	if !strings.Contains(content, "+ 1 thought") {
		t.Errorf("transcript missing '+ 1 thought':\n%s", content)
	}
	if strings.Contains(content, "thoughts") {
		t.Errorf("singular thought should not be pluralized:\n%s", content)
	}
	if strings.Contains(content, "secret plan") {
		t.Errorf("raw thought text should be hidden:\n%s", content)
	}
	if !strings.Contains(content, "Hey! Ready when you are.") {
		t.Errorf("assistant answer missing:\n%s", content)
	}
	if len(m.blocks) == 0 || m.blocks[0].duration <= 0 {
		t.Errorf("thought duration was not finalized: %+v", m.blocks)
	}
	m.blocks[0].duration = 343 * time.Millisecond
	m.expanded = true
	m.Render()
	expanded := ansi.Strip(m.view.GetContent())
	if !strings.Contains(expanded, "Thought: 343ms") {
		t.Errorf("expanded thought missing header:\n%s", expanded)
	}
	if !strings.Contains(expanded, "secret plan") {
		t.Errorf("expanded thought missing text:\n%s", expanded)
	}

	m.planMode = true
	m.input.SetValue("Hi buddy")
	m.submit()
	var userBlock *block
	for i := range m.blocks {
		if m.blocks[i].kind == "user" {
			userBlock = &m.blocks[i]
		}
	}
	if userBlock == nil {
		t.Fatal("missing user block after submit")
	}
	if userBlock.text != "Hi buddy" {
		t.Errorf("user block = %q, want Hi buddy without mode note", userBlock.text)
	}
}

func TestRunMetaUsesModeDisplayModelAndStats(t *testing.T) {
	if got := formatRunStats(1500*time.Millisecond, 400); got != "1.5s · 266.7 tok/s" {
		t.Fatalf("formatRunStats = %q", got)
	}

	for _, plan := range []bool{false, true} {
		m := newUITestModel(120, 35)
		m.modelName = "DeepSeek V4.1 Flash 1214"
		m.planMode = plan
		m.cancel = func() {}
		m.started = time.Now().Add(-1500 * time.Millisecond)
		m.runOutput = 400
		m.Update(app.DoneMsg{})

		var meta *block
		for i := range m.blocks {
			if m.blocks[i].kind == "runmeta" {
				meta = &m.blocks[i]
			}
		}
		if meta == nil {
			t.Fatal("missing runmeta block")
		}
		wantMode := "Build"
		if plan {
			wantMode = "Plan"
		}
		if meta.mode != wantMode {
			t.Errorf("runmeta mode = %q, want %q", meta.mode, wantMode)
		}
		if !strings.HasPrefix(meta.text, "DeepSeek V4.1 Flash 1214 · ") || !strings.HasSuffix(meta.text, " tok/s") {
			t.Errorf("runmeta text = %q", meta.text)
		}
		rendered := ansi.Strip(m.view.GetContent())
		if !strings.Contains(rendered, wantMode+" · DeepSeek V4.1 Flash 1214 · ") {
			t.Errorf("rendered run meta missing formatted line:\n%s", rendered)
		}
	}
}
