package main

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func mergeSegments(segs []contentSegment) []contentSegment {
	var out []contentSegment
	for _, seg := range segs {
		if n := len(out); n > 0 && out[n-1].kind == seg.kind {
			out[n-1].text += seg.text
			continue
		}
		out = append(out, seg)
	}
	return out
}

func TestThoughtTagParserSplitsAcrossChunks(t *testing.T) {
	p := &thoughtTagParser{}
	var segs []contentSegment
	for _, chunk := range []string{"<tho", "ught>secret", " plan</tho", "ught>Hello", " world"} {
		segs = append(segs, p.feed(chunk)...)
	}
	segs = append(segs, p.flush()...)
	segs = mergeSegments(segs)
	if len(segs) != 2 {
		t.Fatalf("segments = %+v, want thought + visible", segs)
	}
	if segs[0].kind != contentThought || segs[0].text != "secret plan" {
		t.Errorf("thought segment = %+v", segs[0])
	}
	if segs[1].kind != contentVisible || segs[1].text != "Hello world" {
		t.Errorf("visible segment = %+v", segs[1])
	}
}

func TestStreamSplitsInlineThoughts(t *testing.T) {
	server := sseServer(t, strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"<thought>secret"}}]}`,
		"",
		`data: {"choices":[{"delta":{"content":" plan</thought>Hello"}}]}`,
		"",
		`data: {"choices":[{"delta":{"content":"!"},"finish_reason":"stop"}],"usage":{"total_tokens":10,"prompt_tokens":4,"completion_tokens":6}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n"))
	defer server.Close()

	messages := make(chan tea.Msg, 20)
	agent := &Agent{
		baseURL: server.URL,
		key:     "test",
		model:   "test-model",
		send:    func(msg tea.Msg) { messages <- msg },
	}
	msg, err := agent.stream(context.Background())
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	close(messages)

	var visible, thought strings.Builder
	thoughtStarts := 0
	for m := range messages {
		switch v := m.(type) {
		case deltaMsg:
			visible.WriteString(string(v))
		case thoughtMsg:
			thoughtStarts++
		case thoughtDeltaMsg:
			thought.WriteString(string(v))
		}
	}
	if visible.String() != "Hello!" {
		t.Errorf("visible stream = %q, want Hello!", visible.String())
	}
	if thought.String() != "secret plan" {
		t.Errorf("thought stream = %q, want secret plan", thought.String())
	}
	if thoughtStarts != 1 {
		t.Errorf("thoughtMsg count = %d, want 1", thoughtStarts)
	}
	if msg.Reasoning != "" {
		t.Errorf("inline thought should not be duplicated into reasoning_content: %q", msg.Reasoning)
	}
}

func TestTranscriptFoldsThoughtAndHidesModeNote(t *testing.T) {
	m := newUITestModel(120, 35)
	m.Update(thoughtMsg{})
	m.Update(thoughtDeltaMsg("secret plan"))
	m.Update(deltaMsg("Hey! Ready when you are."))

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
	m.render()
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
		m.Update(doneMsg{})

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
