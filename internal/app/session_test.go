package app

import (
	"fmt"
	"testing"

	jstore "github.com/josuebrunel/jokod/internal/infra/store"

	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestSaveAgentSessionRequiresExchange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	cases := []struct {
		name      string
		history   []domain.Message
		wantSaved bool
	}{
		{"system only", []domain.Message{{Role: "system", Content: "sys"}}, false},
		{"user only", []domain.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}}, false},
		{"user and assistant", []domain.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}, {Role: "assistant", Content: "hello"}}, true},
	}
	for i, tc := range cases {
		agent := &Agent{
			History:   tc.history,
			SessionID: fmt.Sprintf("sess-exchange-%d", i),
			Title:     tc.name,
			Model:     "test-model",
		}
		if err := SaveAgentSession(store, agent); err != nil {
			t.Fatalf("%s: saveAgentSession: %v", tc.name, err)
		}
		if _, err := store.LoadSession(agent.SessionID); tc.wantSaved && err != nil {
			t.Errorf("%s: session should be saved: %v", tc.name, err)
		} else if !tc.wantSaved && err == nil {
			t.Errorf("%s: session should not be saved", tc.name)
		}
	}
}
