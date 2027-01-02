package app

import (
	"fmt"
	"time"

	"github.com/josuebrunel/jokod/internal/domain"
)

// SessionSaver persists a complete session snapshot.
type SessionSaver interface {
	SaveSession(session *domain.Session) error
}

// Store is the persistence port the agent needs: saved permission rules and
// incremental session saves.
type Store interface {
	PermissionStore
	SessionSaver
}

// NewSessionID returns a unique session identifier.
func NewSessionID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

// ApplySessionToAgent restores persisted session state into a live agent.
func ApplySessionToAgent(agent *Agent, session *domain.Session) {
	agent.History = session.Messages
	agent.SessionID = session.ID
	agent.Title = session.Title
	agent.CreatedAt = session.CreatedAt
	agent.SessionPromptTokens = session.PromptTokens
	agent.SessionCachedTokens = session.CachedTokens
	agent.SessionOutputTokens = session.OutputTokens
	agent.SessionCacheWriteTokens = 0
	agent.LastContextTokens = 0
	agent.ContextBaselineEstimate = 0
}

// SessionHasExchange reports whether history contains a user/assistant pair.
func SessionHasExchange(history []domain.Message) bool {
	hasUser, hasAssistant := false, false
	for _, msg := range history {
		switch msg.Role {
		case "user":
			hasUser = true
		case "assistant":
			hasAssistant = true
		}
	}
	return hasUser && hasAssistant
}

// SaveAgentSession writes the agent's current history to the store.
func SaveAgentSession(store SessionSaver, agent *Agent) error {
	if !SessionHasExchange(agent.History) {
		return nil
	}
	session := &domain.Session{
		ID:           agent.SessionID,
		Title:        agent.Title,
		Model:        agent.Model,
		CreatedAt:    agent.CreatedAt,
		Messages:     agent.History,
		PromptTokens: agent.SessionPromptTokens,
		CachedTokens: agent.SessionCachedTokens,
		OutputTokens: agent.SessionOutputTokens,
	}
	if err := store.SaveSession(session); err != nil {
		return err
	}
	agent.CreatedAt = session.CreatedAt
	return nil
}
