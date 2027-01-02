package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestAgentCreatesTurnCheckpointAndUIUndo(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := testutil.NewProject(t, map[string]string{"out.txt": "old\n"})
	fp := testutil.NewFakeProvider(t,
		testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_1", "write", `{"path":"out.txt","content":"new\n"}`),
			testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ContentChunk("done"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	agent := &app.Agent{
		Provider:   "openai",
		BaseURL:    fp.Server.URL,
		Key:        "test",
		Model:      "test-model",
		Root:       project.Root,
		History:    []domain.Message{{Role: "system", Content: "sys"}},
		SessionID:  "sess-checkpoint",
		MaxRetries: 0,
		Send:       func(tea.Msg) {},
	}
	agent.Run(context.Background(), "write it", false)

	outPath := filepath.Join(project.Dir, "out.txt")
	if got, _ := os.ReadFile(outPath); string(got) != "new\n" {
		t.Fatalf("out.txt = %q, want new", got)
	}
	baseDir, err := app.CheckpointBaseDir(project.Dir)
	if err != nil {
		t.Fatalf("checkpointBaseDir: %v", err)
	}
	_, meta, err := app.LatestCheckpointDir(baseDir)
	if err != nil {
		t.Fatalf("latestCheckpointDir: %v", err)
	}
	if meta.SessionID != "sess-checkpoint" || meta.Turn != 1 || meta.Files < 1 {
		t.Errorf("checkpoint meta = %+v", meta)
	}

	m := NewModel(agent, nil)
	m.handleCommand("/undo")
	if got, _ := os.ReadFile(outPath); string(got) != "old\n" {
		t.Errorf("out.txt after /undo = %q, want old", got)
	}
	if len(m.blocks) == 0 || m.blocks[len(m.blocks)-1].kind != "meta" || !strings.Contains(m.blocks[len(m.blocks)-1].text, "Restored checkpoint") {
		t.Errorf("undo transcript blocks = %+v", m.blocks)
	}
	m.handleCommand("/undo")
	if len(m.blocks) == 0 || m.blocks[len(m.blocks)-1].text != "No checkpoint to undo" {
		t.Errorf("second undo message = %+v", m.blocks)
	}
}
