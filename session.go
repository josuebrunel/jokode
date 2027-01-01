package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const sessionDBPath = "~/.jokod/jokod.db"

type SessionStore struct {
	db            *sql.DB
	cfg           *Config
	cfgPath       string
	cfgMu         sync.Mutex
	configCreated bool
}

func NewSessionStore() (*SessionStore, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(home, ".jokod", "jokod.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}

	if err := initSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := initCatalogSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := syncCatalog(db); err != nil {
		db.Close()
		return nil, err
	}
	cfg, created, err := loadConfig(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	cfgPath, err := configFilePath()
	if err != nil {
		db.Close()
		return nil, err
	}

	// Set file permissions to 0600
	os.Chmod(dbPath, 0o600)

	return &SessionStore{
		db:            db,
		cfg:           cfg,
		cfgPath:       cfgPath,
		configCreated: created,
	}, nil
}

func initSchema(db *sql.DB) error {
	schema := `
	CREATE TABLE IF NOT EXISTS sessions (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL,
		model TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		prompt_tokens INTEGER DEFAULT 0,
		cached_tokens INTEGER DEFAULT 0,
		output_tokens INTEGER DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		role TEXT NOT NULL,
		content TEXT NOT NULL,
		reasoning TEXT,
		tool_calls TEXT,
		tool_call_id TEXT,
		created_at INTEGER NOT NULL,
		prompt_tokens INTEGER DEFAULT 0,
		cached_tokens INTEGER DEFAULT 0,
		output_tokens INTEGER DEFAULT 0
	);

	CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
		content,
		role,
		session_id UNINDEXED,
		message_id UNINDEXED,
		tokenize='porter unicode61'
	);

	CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
		INSERT INTO messages_fts(content, role, session_id, message_id)
		VALUES (new.content, new.role, new.session_id, new.id);
	END;

	CREATE TRIGGER IF NOT EXISTS messages_ad AFTER DELETE ON messages BEGIN
		DELETE FROM messages_fts WHERE message_id = old.id;
	END;
	`
	_, err := db.Exec(schema)
	return err
}

func (s *SessionStore) SaveSession(session *Session) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	if session.CreatedAt == 0 {
		session.CreatedAt = now
	}
	session.UpdatedAt = now

	_, err = tx.Exec(`
		INSERT OR REPLACE INTO sessions (id, title, model, created_at, updated_at, prompt_tokens, cached_tokens, output_tokens)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, session.ID, session.Title, session.Model, session.CreatedAt, session.UpdatedAt,
		session.PromptTokens, session.CachedTokens, session.OutputTokens)
	if err != nil {
		return err
	}

	// Delete old messages and re-insert
	_, err = tx.Exec(`DELETE FROM messages WHERE session_id = ?`, session.ID)
	if err != nil {
		return err
	}

	for i, msg := range session.Messages {
		toolCallsJSON, _ := json.Marshal(msg.ToolCalls)
		_, err = tx.Exec(`
			INSERT INTO messages (session_id, role, content, reasoning, tool_calls, tool_call_id, created_at, prompt_tokens, cached_tokens, output_tokens)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, session.ID, msg.Role, msg.Content, msg.Reasoning, string(toolCallsJSON), msg.ToolCallID,
			session.CreatedAt+int64(i), msg.PromptTokens, msg.CachedTokens, msg.OutputTokens)
		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *SessionStore) LoadSession(id string) (*Session, error) {
	row := s.db.QueryRow(`
		SELECT id, title, model, created_at, updated_at, prompt_tokens, cached_tokens, output_tokens
		FROM sessions WHERE id = ?
	`, id)

	session := &Session{}
	err := row.Scan(&session.ID, &session.Title, &session.Model, &session.CreatedAt, &session.UpdatedAt,
		&session.PromptTokens, &session.CachedTokens, &session.OutputTokens)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("session not found: %s", id)
	}
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Query(`
		SELECT role, content, reasoning, tool_calls, tool_call_id, prompt_tokens, cached_tokens, output_tokens
		FROM messages WHERE session_id = ? ORDER BY created_at
	`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var msg Message
		var toolCallsJSON string
		err := rows.Scan(&msg.Role, &msg.Content, &msg.Reasoning, &toolCallsJSON, &msg.ToolCallID,
			&msg.PromptTokens, &msg.CachedTokens, &msg.OutputTokens)
		if err != nil {
			return nil, err
		}
		if toolCallsJSON != "" {
			json.Unmarshal([]byte(toolCallsJSON), &msg.ToolCalls)
		}
		session.Messages = append(session.Messages, msg)
	}
	return session, rows.Err()
}

func (s *SessionStore) ListSessions(limit int) ([]SessionSummary, error) {
	rows, err := s.db.Query(`
		SELECT id, title, model, created_at, updated_at, prompt_tokens, cached_tokens, output_tokens
		FROM sessions ORDER BY updated_at DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sessions []SessionSummary
	for rows.Next() {
		var s SessionSummary
		err := rows.Scan(&s.ID, &s.Title, &s.Model, &s.CreatedAt, &s.UpdatedAt,
			&s.PromptTokens, &s.CachedTokens, &s.OutputTokens)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

func (s *SessionStore) SearchMessages(query string, limit int) ([]SearchResult, error) {
	// Sanitize query for FTS5
	query = strings.ReplaceAll(query, "\"", "")
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}

	rows, err := s.db.Query(`
		SELECT m.session_id, m.role, m.content, m.created_at, s.title, s.model,
		       snippet(messages_fts, 0, '[', ']', '...', 20) as snippet
		FROM messages_fts
		JOIN messages m ON messages_fts.message_id = m.id
		JOIN sessions s ON m.session_id = s.id
		WHERE messages_fts MATCH ?
		ORDER BY m.created_at DESC
		LIMIT ?
	`, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []SearchResult
	for rows.Next() {
		var r SearchResult
		err := rows.Scan(&r.SessionID, &r.Role, &r.Content, &r.CreatedAt, &r.SessionTitle, &r.SessionModel, &r.Snippet)
		if err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

func (s *SessionStore) Close() error {
	return s.db.Close()
}

type Session struct {
	ID           string
	Title        string
	Model        string
	CreatedAt    int64
	UpdatedAt    int64
	PromptTokens int
	CachedTokens int
	OutputTokens int
	Messages     []Message
}

type SessionSummary struct {
	ID           string
	Title        string
	Model        string
	CreatedAt    int64
	UpdatedAt    int64
	PromptTokens int
	CachedTokens int
	OutputTokens int
}

type SearchResult struct {
	SessionID    string
	SessionTitle string
	SessionModel string
	Role         string
	Content      string
	CreatedAt    int64
	Snippet      string
}

func (s *SessionSummary) FormatTime(t int64) string {
	return time.Unix(t, 0).Format("Jan 02 15:04")
}
