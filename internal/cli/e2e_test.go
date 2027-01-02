package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	jstore "github.com/josuebrunel/jokod/internal/infra/store"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestE2EHeadlessRunResumeAndIncrementalUsage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-headless")
	t.Setenv("JOKOD_MAX_RETRIES", "0")

	firstAnswer := []string{
		testutil.ContentChunk("first "),
		testutil.ContentChunk("answer"),
		testutil.FinishChunk("stop", 4, 1, 2, 6),
		"[DONE]",
	}
	secondAnswer := []string{
		testutil.ContentChunk("second answer"),
		testutil.FinishChunk("stop", 6, 1, 3, 9),
		"[DONE]",
	}
	fp := testutil.NewFakeProvider(t, testutil.SSEHandler(firstAnswer...), testutil.SSEHandler(secondAnswer...))
	overrides := domain.RuntimeOverrides{BaseURL: fp.Server.URL, Model: "test-model"}

	var stdout, stderr bytes.Buffer
	if err := runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "first question",
		overrides:  overrides,
	}, &stdout, &stderr, strings.NewReader("")); err != nil {
		t.Fatalf("first runHeadless: %v (stderr=%s)", err, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "first answer" {
		t.Errorf("first stdout = %q", got)
	}

	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	sessions, err := store.ListSessions(5)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(sessions))
	}
	sessionID := sessions[0].ID
	firstLoaded, err := store.LoadSession(sessionID)
	if err != nil {
		t.Fatalf("LoadSession first: %v", err)
	}
	createdAt := firstLoaded.CreatedAt
	if createdAt == 0 {
		t.Fatal("first session missing created_at")
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if err := runHeadless(cliOptions{
		command:    cmdRun,
		sessionID:  sessionID,
		runMessage: "second question",
		overrides:  overrides,
	}, &stdout, &stderr, strings.NewReader("")); err != nil {
		t.Fatalf("second runHeadless: %v (stderr=%s)", err, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "second answer" {
		t.Errorf("second stdout = %q", got)
	}

	requests := fp.Requests()
	if len(requests) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(requests))
	}
	if len(requests[0].Messages) != 2 {
		t.Errorf("first request messages = %d, want 2", len(requests[0].Messages))
	}
	if len(requests[1].Messages) != 4 {
		t.Fatalf("second request messages = %d, want 4", len(requests[1].Messages))
	}
	for i, wantRole := range []string{"system", "user", "assistant", "user"} {
		if gotRole := testutil.MessageRole(requests[1].Messages[i]); gotRole != wantRole {
			t.Errorf("second request message %d role = %q, want %q", i, gotRole, wantRole)
		}
	}
	if got := testutil.MessageContent(requests[1].Messages[2]); got != "first answer" {
		t.Errorf("resumed history assistant content = %q, want first answer", got)
	}

	store, err = jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer store.Close()
	loaded, err := store.LoadSession(sessionID)
	if err != nil {
		t.Fatalf("LoadSession second: %v", err)
	}
	if loaded.CreatedAt != createdAt {
		t.Errorf("created_at = %d, want preserved %d", loaded.CreatedAt, createdAt)
	}
	if loaded.Title != "first question" || loaded.Model != "test-model" {
		t.Errorf("session metadata = title %q model %q", loaded.Title, loaded.Model)
	}
	if len(loaded.Messages) != 5 {
		t.Fatalf("resumed session messages = %d, want 5", len(loaded.Messages))
	}
	if loaded.Messages[2].Content != "first answer" || loaded.Messages[4].Content != "second answer" {
		t.Errorf("resumed messages = %q, %q", loaded.Messages[2].Content, loaded.Messages[4].Content)
	}
	if loaded.PromptTokens != 10 || loaded.CachedTokens != 2 || loaded.OutputTokens != 5 {
		t.Errorf("resumed usage = %d/%d/%d, want 10/2/5", loaded.PromptTokens, loaded.CachedTokens, loaded.OutputTokens)
	}
}
