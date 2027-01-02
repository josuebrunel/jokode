package ui

import (
	"testing"

	jstore "github.com/josuebrunel/jokod/internal/infra/store"

	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestResumeRestoresTokenStats(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	session := &domain.Session{
		ID:           "sess-stats",
		Title:        "stats",
		Model:        "gpt-4o",
		Messages:     []domain.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		PromptTokens: 100,
		CachedTokens: 20,
		OutputTokens: 30,
	}
	if err := store.SaveSession(session); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	agent := &app.Agent{Store: store, History: []domain.Message{{Role: "system", Content: "sys"}}}
	m := NewModel(agent, store)
	m.width, m.height = 120, 35
	m.resumeSession("sess-stats")

	if agent.SessionPromptTokens != 100 || agent.SessionCachedTokens != 20 || agent.SessionOutputTokens != 30 {
		t.Errorf("agent restored totals = %d/%d/%d",
			agent.SessionPromptTokens, agent.SessionCachedTokens, agent.SessionOutputTokens)
	}
	if m.sessionUsage.Prompt != 100 || m.sessionUsage.Cached != 20 || m.sessionUsage.Output != 30 || m.sessionUsage.Total != 130 {
		t.Errorf("UI restored usage = %+v", m.sessionUsage)
	}
}
