package domain

import "time"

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
