// jokod: a tiny coding agent TUI. One file, stdlib plus Charm v2.
// Talks to any OpenAI-compatible /chat/completions endpoint. Linux and macOS.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
)

// ---------------------------------------------------------------- LLM types

type Message struct {
	Role         string     `json:"role"`
	Content      string     `json:"content"`
	Reasoning    string     `json:"reasoning_content,omitempty"` // DeepSeek and others
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID   string     `json:"tool_call_id,omitempty"`
	PromptTokens int        `json:"-"`
	CachedTokens int        `json:"-"`
	OutputTokens int        `json:"-"`
}

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// ---------------------------------------------------------------- tools

type toolArgs struct {
	Command string `json:"command"`
	Path    string `json:"path"`
	Content string `json:"content"`
	Old     string `json:"old"`
	New     string `json:"new"`
	Offset  int    `json:"offset,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

func tool(name, desc string, params ...string) map[string]any {
	props := map[string]any{}
	for _, p := range params {
		props[p] = map[string]string{"type": "string"}
	}
	return map[string]any{"type": "function", "function": map[string]any{
		"name": name, "description": desc,
		"parameters": map[string]any{"type": "object", "properties": props, "required": params},
	}}
}

var tools = []any{
	tool("read", "Read a file (path relative to the project root). Optional offset and limit for paging.", "path", "offset", "limit"),
	tool("write", "Create or overwrite a file.", "path", "content"),
	tool("edit", "Replace one exact, unique occurrence of old with new.", "path", "old", "new"),
	tool("bash", "Run a shell command in the project root.", "command"),
	tool("search", "Search the web (DuckDuckGo). Returns up to 5 results with title, URL, snippet.", "query"),
	tool("fetch", "Fetch a URL and extract content as Markdown. With query, returns best matching passages. Without query, returns first 4000 chars.", "url", "query", "offset"),
}

const maxOutput = 30_000

func truncate(s string) string {
	if len(s) <= maxOutput {
		return s
	}
	return strings.ToValidUTF8(s[:maxOutput], "") + "\n[truncated]"
}

// runTool executes one call. File tools are confined to root by os.Root.
// bash is NOT sandboxed, which is why it always asks first.
func runTool(ctx context.Context, root *os.Root, name string, a toolArgs, planMode bool) (string, error) {
	switch name {
	case "read":
		b, err := root.ReadFile(a.Path)
		if err != nil {
			return "", err
		}
		return formatRead(string(b), a.Offset, a.Limit), nil
	case "write":
		if planMode {
			return "", fmt.Errorf("write not allowed in plan mode")
		}
		return "written", root.WriteFile(a.Path, []byte(a.Content), 0o644)
	case "edit":
		if planMode {
			return "", fmt.Errorf("edit not allowed in plan mode")
		}
		b, err := root.ReadFile(a.Path)
		if err != nil {
			return "", err
		}
		content := string(b)
		if a.Old == "" {
			return "", fmt.Errorf("old cannot be empty")
		}
		matches := findAllMatches(content, a.Old)
		if len(matches) == 0 {
			return "", fmt.Errorf("old text not found in file")
		}
		if len(matches) > 1 {
			var lines []string
			for _, m := range matches {
				lines = append(lines, fmt.Sprintf("  line %d", m.line))
			}
			return "", fmt.Errorf("old text matches %d times (not unique):\n%s", len(matches), strings.Join(lines, "\n"))
		}
		out := strings.Replace(content, a.Old, a.New, 1)
		return "edited", root.WriteFile(a.Path, []byte(out), 0o644)
	case "bash":
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", "-c", a.Command)
		cmd.Dir = root.Name()
		// Kill the whole process group on cancel, not just bash.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = 2 * time.Second
		out, err := cmd.CombinedOutput()
		exitCode := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				exitCode = ee.ExitCode()
			} else {
				exitCode = 1
			}
		}
		filtered, _ := filterOutput(a.Command, string(out), exitCode)
		ensureGitignore()
		return filtered, err
	case "search":
		// search uses Command field for query
		return runWebTool(ctx, name, toolArgs{Command: a.Command})
	case "fetch":
		// fetch uses Path for URL, Old for query, Offset for offset
		return runWebTool(ctx, name, toolArgs{Path: a.Path, Old: a.Old, Offset: a.Offset})
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

// formatRead returns a paged, line-numbered view of the file content.
func formatRead(content string, offset, limit int) string {
	lines := strings.Split(content, "\n")
	total := len(lines)
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return fmt.Sprintf("(file has %d lines; offset %d is past the end)", total, offset)
	}
	if limit <= 0 {
		limit = 200
	}
	end := offset + limit
	if end > total {
		end = total
	}
	var b strings.Builder
	for i := offset; i < end; i++ {
		b.WriteString(fmt.Sprintf("%6d\t%s\n", i+1, lines[i]))
	}
	if end < total {
		b.WriteString(fmt.Sprintf("\n... %d more lines (use offset %d to continue)", total-end, end))
	}
	return b.String()
}

type matchLoc struct {
	line int
}

func findAllMatches(content, substr string) []matchLoc {
	var matches []matchLoc
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		idx := 0
		for {
			idx = strings.Index(line[idx:], substr)
			if idx == -1 {
				break
			}
			matches = append(matches, matchLoc{line: i + 1})
			idx += len(substr)
		}
	}
	return matches
}

// ---------------------------------------------------------------- agent loop

const (
	phaseWaiting    = "waiting"
	phaseThinking   = "thinking"
	phaseResponding = "responding"
	phaseTool       = "tool"
)

// Events the agent goroutine sends to the UI.
type (
	deltaMsg        string
	thoughtDeltaMsg string
	toolMsg         string
	toolStartMsg    struct{ name, detail string }
	phaseMsg        struct{ phase string }
	approvalMsg     struct {
		prompt   string
		reply    chan bool
		diffInfo *DiffInfo // Diff information for display
		tool     string
		target   string
	}
	doneMsg         struct{ err error }
	thoughtMsg      struct{}
	steerAppliedMsg struct{ count int }
	usageMsg        struct{ total, prompt, cached, output int }
)

type Agent struct {
	provider            string
	baseURL, key, model string
	effort              string // optional reasoning_effort
	root                *os.Root
	history             []Message
	send                func(tea.Msg)
	contextLimit        int // max tokens for context window
	planMode            bool
	store               *SessionStore
	permissionOverrides map[string]string
	steerMu             sync.Mutex
	steerQueue          []Message
	sessionID           string
	title               string

	// Token accounting
	sessionPromptTokens int
	sessionCachedTokens int
	sessionOutputTokens int
}

// Steer queues a user message to be added to the conversation at the next
// safe point while the agent is running.
func (a *Agent) Steer(prompt string) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	a.steerMu.Lock()
	a.steerQueue = append(a.steerQueue, Message{Role: "user", Content: prompt})
	a.steerMu.Unlock()
}

func (a *Agent) takeSteering() []Message {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if len(a.steerQueue) == 0 {
		return nil
	}
	msgs := a.steerQueue
	a.steerQueue = nil
	return msgs
}

func (a *Agent) hasSteering() bool {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	return len(a.steerQueue) > 0
}

func (a *Agent) resetSessionUsage() {
	a.sessionPromptTokens = 0
	a.sessionCachedTokens = 0
	a.sessionOutputTokens = 0
}

// stream does one model turn, forwarding text deltas as they arrive.
func (a *Agent) stream(ctx context.Context) (Message, error) {
	msg := Message{Role: "assistant"}
	if a.send != nil {
		a.send(phaseMsg{phase: phaseWaiting})
	}
	payload := map[string]any{
		"model": a.model, "messages": a.history, "tools": tools, "stream": true,
		"stream_options": map[string]bool{"include_usage": true},
	}
	if a.effort != "" {
		payload["reasoning_effort"] = a.effort
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return msg, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return msg, err
	}
	req.Header.Set("Content-Type", "application/json")
	if a.key != "" {
		req.Header.Set("Authorization", "Bearer "+a.key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return msg, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		return msg, fmt.Errorf("%s: %s", res.Status, b)
	}

	finished := false
	var usage usageMsg
	hasUsage := false
	parser := &thoughtTagParser{}
	thoughtOpen := false
	emitSegments := func(segs []contentSegment) {
		for _, seg := range segs {
			if seg.kind == contentThought {
				if !thoughtOpen {
					a.send(thoughtMsg{})
					thoughtOpen = true
				}
				if seg.text != "" {
					a.send(thoughtDeltaMsg(seg.text))
				}
				continue
			}
			thoughtOpen = false
			if seg.text != "" {
				a.send(deltaMsg(seg.text))
			}
		}
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			finished = true
			break
		}
		var chunk struct {
			Error *struct{ Message string } `json:"error"`
			Usage *struct {
				Total      int `json:"total_tokens"`
				Prompt     int `json:"prompt_tokens"`
				Completion int `json:"completion_tokens"`
				CacheHit   int `json:"prompt_cache_hit_tokens"`
				Details    struct {
					Cached int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
					ToolCalls []struct {
						Index int `json:"index"`
						ToolCall
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return msg, fmt.Errorf("bad chunk: %w", err)
		}
		if chunk.Error != nil {
			return msg, errors.New(chunk.Error.Message)
		}
		if u := chunk.Usage; u != nil {
			outputTokens := u.Completion
			if outputTokens == 0 && u.Total > u.Prompt {
				outputTokens = u.Total - u.Prompt
			}
			cachedTokens := u.Details.Cached
			if cachedTokens == 0 {
				cachedTokens = u.CacheHit
			}
			totalTokens := u.Total
			if totalTokens == 0 {
				totalTokens = u.Prompt + outputTokens
			}
			usage = usageMsg{total: totalTokens, prompt: u.Prompt, cached: cachedTokens, output: outputTokens}
			hasUsage = true
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		c := chunk.Choices[0]
		if c.FinishReason != "" {
			finished = true
		}
		if c.Delta.Reasoning != "" {
			if msg.Reasoning == "" {
				a.send(thoughtMsg{})
			}
			msg.Reasoning += c.Delta.Reasoning
			a.send(thoughtDeltaMsg(c.Delta.Reasoning))
		}
		if c.Delta.Content != "" {
			msg.Content += c.Delta.Content
			emitSegments(parser.feed(c.Delta.Content))
		}
		// Tool calls arrive in fragments, keyed by index.
		for _, t := range c.Delta.ToolCalls {
			if t.Index < 0 || t.Index > 63 {
				return msg, fmt.Errorf("bad tool call index %d", t.Index)
			}
			for len(msg.ToolCalls) <= t.Index {
				msg.ToolCalls = append(msg.ToolCalls, ToolCall{Type: "function"})
			}
			dst := &msg.ToolCalls[t.Index]
			if t.ID != "" {
				dst.ID = t.ID
			}
			dst.Function.Name += t.Function.Name
			dst.Function.Arguments += t.Function.Arguments
		}
	}
	emitSegments(parser.flush())
	if err := sc.Err(); err != nil {
		return msg, err
	}
	if !finished {
		return msg, errors.New("stream ended early")
	}
	if hasUsage {
		a.sessionPromptTokens += usage.prompt
		a.sessionCachedTokens += usage.cached
		a.sessionOutputTokens += usage.output
		msg.PromptTokens = usage.prompt
		msg.CachedTokens = usage.cached
		msg.OutputTokens = usage.output
		a.send(usage)
	}
	return msg, nil
}

func toolPermissionTarget(name string, args toolArgs) string {
	switch name {
	case "bash", "search":
		return args.Command
	case "read", "write", "edit", "fetch":
		return args.Path
	default:
		return ""
	}
}

func (a *Agent) permissionAction(tool, target string) string {
	if action, ok := lookupPermissionAction(a.permissionOverrides, tool, target); ok {
		return action
	}
	if a.store != nil {
		return a.store.PermissionRule(tool, target)
	}
	return "ask"
}

// call runs one tool call, asking the user first if it can change things.
// It always returns a result: the API rejects a tool call with no reply.
func (a *Agent) call(ctx context.Context, tc ToolCall) string {
	if ctx.Err() != nil {
		return "cancelled by user"
	}
	name := tc.Function.Name
	var args toolArgs
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return "invalid arguments: " + err.Error()
	}
	summary := name + " " + args.Path + args.Command
	a.send(toolMsg(summary))

	if a.planMode && (name == "write" || name == "edit") {
		return fmt.Sprintf("error: %s not allowed in plan mode", name)
	}

	// Tools that need approval (modify files)
	target := toolPermissionTarget(name, args)
	needsApproval := name == "write" || name == "edit" || name == "bash"
	if needsApproval {
		switch a.permissionAction(name, target) {
		case "allow":
			needsApproval = false
		case "deny":
			return fmt.Sprintf("permission denied for %s", name)
		}
	}
	var diffInfo *DiffInfo
	if needsApproval {
		startTime := time.Now()
		var detail string
		switch name {
		case "write":
			// For write, show the new file content as a diff (all additions)
			diff := GenerateDiff("", args.Content, args.Path)
			diffInfo = &DiffInfo{
				Diff:      diff,
				ToolName:  name,
				Path:      args.Path,
				StartTime: startTime,
				IsNewFile: true,
			}
			detail = FormatDiffForApproval(*diffInfo, 80) // Will be re-rendered by UI with actual width
		case "edit":
			// For edit, we need to read the file first to get old content
			b, err := a.root.ReadFile(args.Path)
			if err != nil {
				return "error reading file: " + err.Error()
			}
			oldContent := string(b)
			newContent := strings.Replace(oldContent, args.Old, args.New, 1)
			diff := GenerateDiff(oldContent, newContent, args.Path)
			diffInfo = &DiffInfo{
				Diff:      diff,
				ToolName:  name,
				Path:      args.Path,
				StartTime: startTime,
				IsNewFile: false,
			}
			detail = FormatDiffForApproval(*diffInfo, 80)
		case "bash":
			warning := "[Warning: bash can modify files outside the project]"
			if a.planMode {
				warning = "[Plan mode: bash is allowed with approval but can still modify files]"
			}
			detail = summary + "\n" + warning
		}
		reply := make(chan bool, 1)
		a.send(approvalMsg{prompt: detail, reply: reply, diffInfo: diffInfo, tool: name, target: target})
		select {
		case ok := <-reply:
			if !ok {
				return "the user denied this call"
			}
		case <-ctx.Done():
			return "cancelled by user"
		}
	}

	detail := ""
	if name == "bash" {
		detail = args.Command
	}
	a.send(toolStartMsg{name: name, detail: detail})
	out, err := runTool(ctx, a.root, name, args, a.planMode)
	if err != nil {
		out += "\nerror: " + err.Error()
	}
	return truncate(out)
}

// Run loops model -> tools -> model until the model stops asking for tools.
func (a *Agent) Run(ctx context.Context, prompt string, planMode bool) {
	a.planMode = planMode
	a.history = append(a.history, Message{Role: "user", Content: prompt})
	for range 25 { // hard cap on turns
		if steered := a.takeSteering(); len(steered) > 0 {
			a.history = append(a.history, steered...)
			a.send(steerAppliedMsg{count: len(steered)})
		}
		msg, err := a.stream(ctx)
		if err != nil {
			a.send(doneMsg{err})
			return
		}
		a.history = append(a.history, msg)
		if len(msg.ToolCalls) == 0 {
			if a.hasSteering() {
				continue
			}
			a.send(doneMsg{})
			return
		}
		for _, tc := range msg.ToolCalls {
			a.history = append(a.history, Message{Role: "tool", ToolCallID: tc.ID, Content: a.call(ctx, tc)})
		}
		// Prune history if we're at 70% of context limit
		a.pruneHistory()
	}
	a.send(doneMsg{errors.New("stopped after 25 turns")})
}

// pruneHistory reduces history size when approaching context limit.
// 1. First, stub old tool results (replace content with "[stubbed]") in one batch
// 2. If still over limit, summarize older turns (user+assistant pairs)
// Never separates a tool call from its result.
func (a *Agent) pruneHistory() {
	if a.contextLimit <= 0 {
		return
	}
	threshold := a.contextLimit * 70 / 100
	estimatedTokens := a.estimateHistoryTokens()
	if estimatedTokens <= threshold {
		return
	}

	// Phase 1: Stub old tool results (keep system prompt and recent turns intact)
	// Find tool messages that are not in the last 3 tool-result pairs
	toolIndices := []int{}
	for i, msg := range a.history {
		if msg.Role == "tool" {
			toolIndices = append(toolIndices, i)
		}
	}

	// Keep the last 3 tool results unstubbed
	stubCount := len(toolIndices) - 3
	if stubCount > 0 {
		for i := 0; i < stubCount; i++ {
			idx := toolIndices[i]
			if a.history[idx].Content != "[stubbed]" {
				a.history[idx].Content = "[stubbed]"
			}
		}
		estimatedTokens = a.estimateHistoryTokens()
		if estimatedTokens <= threshold {
			return
		}
	}

	// Phase 2: Summarize older turns (user+assistant pairs before the last 3)
	// Find user messages that have assistant responses
	type turn struct {
		userIdx      int
		assistantIdx int
	}
	var turns []turn
	for i := 1; i < len(a.history); i++ { // skip system prompt at index 0
		if a.history[i].Role == "user" {
			// Find the next assistant message
			for j := i + 1; j < len(a.history); j++ {
				if a.history[j].Role == "assistant" {
					turns = append(turns, turn{userIdx: i, assistantIdx: j})
					i = j
					break
				}
			}
		}
	}

	// Keep last 3 turns, summarize the rest
	summarizeCount := len(turns) - 3
	if summarizeCount > 0 {
		// Build summary of old turns
		var summary strings.Builder
		summary.WriteString("[Summary of earlier conversation: ")
		for i := 0; i < summarizeCount; i++ {
			t := turns[i]
			userMsg := a.history[t.userIdx]
			assistantMsg := a.history[t.assistantIdx]
			summary.WriteString(fmt.Sprintf("User: %s; Assistant: %s; ", truncateStr(userMsg.Content, 100), truncateStr(assistantMsg.Content, 100)))
		}
		summary.WriteString("]")

		// Replace old turns with summary
		lastIdx := turns[summarizeCount-1].assistantIdx

		newHistory := []Message{a.history[0]} // Keep system prompt
		newHistory = append(newHistory, Message{Role: "user", Content: summary.String()})
		// Add remaining turns
		for i := summarizeCount; i < len(turns); i++ {
			newHistory = append(newHistory, a.history[turns[i].userIdx])
			newHistory = append(newHistory, a.history[turns[i].assistantIdx])
		}
		// Add any trailing messages (tool results after last assistant)
		for i := lastIdx + 1; i < len(a.history); i++ {
			newHistory = append(newHistory, a.history[i])
		}
		a.history = newHistory
	}
}

func (a *Agent) estimateHistoryTokens() int {
	total := 0
	for _, msg := range a.history {
		total += len(msg.Content) / 4 // rough estimate: 4 chars per token
		total += len(msg.Reasoning) / 4
		for _, tc := range msg.ToolCalls {
			total += len(tc.Function.Name) / 4
			total += len(tc.Function.Arguments) / 4
		}
	}
	// Add estimated tool definitions overhead
	total += 2000
	return total
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// ---------------------------------------------------------------- main

func newAgentSessionID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func resolveSession(store *SessionStore, sessionID string, continueLast bool) (*Session, error) {
	if sessionID != "" {
		return store.LoadSession(sessionID)
	}
	if continueLast {
		sessions, err := store.ListSessions(1)
		if err != nil {
			return nil, err
		}
		if len(sessions) == 0 {
			return nil, nil
		}
		return store.LoadSession(sessions[0].ID)
	}
	return nil, nil
}

func applySessionToAgent(agent *Agent, session *Session) {
	agent.history = session.Messages
	agent.sessionID = session.ID
	agent.title = session.Title
	agent.sessionPromptTokens = session.PromptTokens
	agent.sessionCachedTokens = session.CachedTokens
	agent.sessionOutputTokens = session.OutputTokens
}

func prepareRuntime(store *SessionStore, overrides RuntimeOverrides) (*Agent, *os.Root, error) {
	cfg, err := store.ResolveConfigWithOverrides(overrides)
	if err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return nil, nil, err
	}
	limit, _ := strconv.Atoi(os.Getenv("CONTEXT"))
	if limit <= 0 {
		limit = 128_000
	}
	agentsMD := loadAgentsMD(root, store.DefaultAgentsMD())
	systemPrompt := "You are a concise coding agent. Read files before editing them. Use the tools to do the work."
	if agentsMD != "" {
		systemPrompt += "\n\nProject notes (AGENTS.md):\n" + agentsMD
	}
	agent := &Agent{
		provider:     cfg.Provider.Name,
		baseURL:      cfg.BaseURL,
		key:          cfg.APIKey,
		model:        cfg.Model,
		effort:       cfg.Variant,
		root:         root,
		contextLimit: limit,
		history:      []Message{{Role: "system", Content: systemPrompt}},
		store:        store,
	}
	return agent, root, nil
}

func sessionHasExchange(history []Message) bool {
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

func saveAgentSession(store *SessionStore, agent *Agent, createdAt int64) error {
	if !sessionHasExchange(agent.history) {
		return nil
	}
	return store.SaveSession(&Session{
		ID:           agent.sessionID,
		Title:        agent.title,
		Model:        agent.model,
		CreatedAt:    createdAt,
		Messages:     agent.history,
		PromptTokens: agent.sessionPromptTokens,
		CachedTokens: agent.sessionCachedTokens,
		OutputTokens: agent.sessionOutputTokens,
	})
}

func runTUI(opts cliOptions) error {
	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()

	resumed, err := resolveSession(store, opts.sessionID, opts.continueLast)
	if err != nil {
		return err
	}
	agent, root, err := prepareRuntime(store, opts.overrides)
	if err != nil {
		return err
	}
	agent.permissionOverrides = opts.permissions
	defer root.Close()

	agent.sessionID = newAgentSessionID()
	m := newModel(agent)
	if resumed != nil {
		m.applySession(resumed)
		m.add("meta", fmt.Sprintf("Resumed session %s (%s)", resumed.ID, resumed.Title))
		m.render()
	}
	p := tea.NewProgram(m)
	agent.send = p.Send
	_, err = p.Run()

	createdAt := int64(0)
	if resumed != nil {
		createdAt = resumed.CreatedAt
	}
	if saveErr := saveAgentSession(store, agent, createdAt); saveErr != nil && err == nil {
		err = saveErr
	}
	return err
}

func runHeadless(opts cliOptions, stdout, stderr io.Writer, stdin io.Reader) error {
	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()

	resumed, err := resolveSession(store, opts.sessionID, opts.continueLast)
	if err != nil {
		return err
	}
	agent, root, err := prepareRuntime(store, opts.overrides)
	if err != nil {
		return err
	}
	agent.permissionOverrides = opts.permissions
	defer root.Close()

	agent.sessionID = newAgentSessionID()
	createdAt := int64(0)
	if resumed != nil {
		applySessionToAgent(agent, resumed)
		createdAt = resumed.CreatedAt
	}
	if agent.title == "" {
		agent.title = clean(opts.runMessage)
	}

	var runErr error
	reader := bufio.NewReader(stdin)
	agent.send = func(msg tea.Msg) {
		switch m := msg.(type) {
		case deltaMsg:
			fmt.Fprint(stdout, string(m))
		case toolMsg:
			fmt.Fprintf(stderr, "\n[tool] %s\n", string(m))
		case thoughtMsg:
			fmt.Fprintln(stderr, "[thinking]")
		case approvalMsg:
			if opts.autoApprove {
				m.reply <- true
				return
			}
			m.reply <- promptHeadlessApproval(&m, reader, stderr, store)
		case doneMsg:
			if m.err != nil {
				runErr = m.err
			}
		}
	}

	agent.Run(context.Background(), opts.runMessage, false)
	fmt.Fprintln(stdout)
	saveErr := saveAgentSession(store, agent, createdAt)
	if runErr != nil {
		return runErr
	}
	return saveErr
}

func runInit() error {
	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()

	providers, err := store.ListProviders()
	if err != nil {
		return err
	}
	active, err := store.ActiveProviderName()
	if err != nil {
		return err
	}

	cfgPath := store.ConfigPath()
	fmt.Println("jokod initialized")
	fmt.Printf("  database:  ~/.jokod/jokod.db\n")
	if store.configCreated {
		fmt.Printf("  config:    %s (created)\n", cfgPath)
	} else {
		fmt.Printf("  config:    %s\n", cfgPath)
	}
	fmt.Println("  providers:")
	for _, p := range providers {
		marker := " "
		if p.Name == active {
			marker = "*"
		}
		keyState := "missing api_key (" + p.APIKeyEnv + ")"
		if resolveAPIKey(&p) != "" {
			keyState = "key set"
		}
		fmt.Printf("    %s %-10s %-50s %s\n", marker, p.Name, p.BaseURL, keyState)
	}
	fmt.Println()
	fmt.Printf("Set providers.<name>.api_key in %s (or the matching env var) and run: jokod\n", cfgPath)
	return nil
}

func main() {
	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "jokod:", err)
		os.Exit(2)
	}
	var runErr error
	switch opts.command {
	case cmdInit:
		runErr = runInit()
	case cmdSessions:
		runErr = runSessions(opts.limit)
	case cmdModels:
		runErr = runModels(opts.modelsProvider)
	case cmdSync:
		runErr = runSyncModels(opts.syncSource)
	case cmdPermissions:
		runErr = runPermissions(opts)
	case cmdHelp:
		printUsage(os.Stdout)
	case cmdRun:
		runErr = runHeadless(opts, os.Stdout, os.Stderr, os.Stdin)
	default:
		runErr = runTUI(opts)
	}
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "jokod:", runErr)
		os.Exit(1)
	}
}
