package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	jstore "github.com/josuebrunel/jokod/internal/infra/store"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestRunHeadlessResumedSessionSavesIncrementally(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")

	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	if err := store.SaveSession(&domain.Session{
		ID:           "sess-resume",
		Title:        "Original title",
		Model:        "gpt-6.3-astra",
		CreatedAt:    777,
		Messages:     []domain.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "old"}, {Role: "assistant", Content: "old answer"}},
		PromptTokens: 4,
		CachedTokens: 1,
		OutputTokens: 2,
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"finish_reason":"stop","delta":{"content":"again"}}],"usage":{"total_tokens":15,"prompt_tokens":10,"completion_tokens":5}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	var stdout, stderr strings.Builder
	err = runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "next",
		sessionID:  "sess-resume",
		overrides:  domain.RuntimeOverrides{BaseURL: server.URL},
	}, &stdout, &stderr, strings.NewReader(""))
	if err != nil {
		t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
	}

	store, err = jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer store.Close()
	loaded, err := store.LoadSession("sess-resume")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if loaded.CreatedAt != 777 {
		t.Errorf("created_at = %d, want 777", loaded.CreatedAt)
	}
	if loaded.Title != "Original title" {
		t.Errorf("title = %q, want preserved title", loaded.Title)
	}
	if len(loaded.Messages) != 5 {
		t.Errorf("messages = %d, want 5", len(loaded.Messages))
	}
	if loaded.PromptTokens != 14 || loaded.CachedTokens != 1 || loaded.OutputTokens != 7 {
		t.Errorf("usage = %d/%d/%d, want 14/1/7", loaded.PromptTokens, loaded.CachedTokens, loaded.OutputTokens)
	}
}
