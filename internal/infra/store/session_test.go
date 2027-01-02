package store

import (
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
)

func TestDeleteSessionRemovesMessagesAndSearchIndex(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	if err := store.SaveSession(&domain.Session{
		ID: "sess-delete", Title: "Delete me", Model: "test-model",
		Messages: []domain.Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "unique deletable needle"},
			{Role: "assistant", Content: "answer"},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if hits, err := store.SearchMessages("deletable", 5); err != nil || len(hits) != 1 {
		t.Fatalf("SearchMessages before delete = %+v, %v", hits, err)
	}
	if err := store.DeleteSession("sess-delete"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if sessions, err := store.ListSessions(10); err != nil || len(sessions) != 0 {
		t.Errorf("ListSessions after delete = %+v, %v", sessions, err)
	}
	if _, err := store.LoadSession("sess-delete"); err == nil {
		t.Error("LoadSession after delete should fail")
	}
	if hits, err := store.SearchMessages("deletable", 5); err != nil || len(hits) != 0 {
		t.Errorf("SearchMessages after delete = %+v, %v", hits, err)
	}
	var messageCount int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id = ?`, "sess-delete").Scan(&messageCount); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if messageCount != 0 {
		t.Errorf("messages left behind = %d", messageCount)
	}
	if err := store.DeleteSession("sess-delete"); err == nil {
		t.Error("deleting a missing session should return an error")
	}
}
