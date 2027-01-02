package domain

// ---------------------------------------------------------------- LLM types

type Message struct {
	Role             string     `json:"role"`
	Content          string     `json:"content"`
	Reasoning        string     `json:"reasoning_content,omitempty"` // DeepSeek and others
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
	PromptTokens     int        `json:"-"`
	CachedTokens     int        `json:"-"`
	CacheWriteTokens int        `json:"-"`
	OutputTokens     int        `json:"-"`
}

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
