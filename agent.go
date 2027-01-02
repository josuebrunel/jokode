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
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/diff"
	"github.com/josuebrunel/jokod/internal/permissions"
	"github.com/josuebrunel/jokod/internal/reasoning"
	"github.com/josuebrunel/jokod/internal/trace"
)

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
		diffInfo *diff.DiffInfo // Diff information for display
		tool     string
		target   string
	}
	doneMsg         struct{ err error }
	thoughtMsg      struct{}
	steerAppliedMsg struct{ count int }
	usageMsg        struct{ total, prompt, cached, output int }
	warnMsg         string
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
	trace               *trace.Logger
	permissionOverrides map[string]string
	steerMu             sync.Mutex
	steerQueue          []Message
	sessionID           string
	title               string
	createdAt           int64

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

// saveProgress persists the session after a completed turn so an interrupt or
// crash does not lose prior work. Save failures are surfaced as warnings and
// never stop the run.
func (a *Agent) saveProgress() {
	if a.store == nil || a.sessionID == "" {
		return
	}
	if err := saveAgentSession(a.store, a); err != nil {
		a.trace.Log("session.save.failed", map[string]any{
			"session_id": a.sessionID, "error": err.Error(),
		})
		if a.send != nil {
			a.send(warnMsg("Failed to save session progress: " + err.Error()))
		}
		return
	}
	a.trace.Log("session.save", map[string]any{
		"session_id":    a.sessionID,
		"messages":      len(a.history),
		"prompt_tokens": a.sessionPromptTokens,
		"output_tokens": a.sessionOutputTokens,
	})
}

// requestHistory returns a copy of the conversation for the provider with
// prior reasoning stripped: reasoning_content fields and inline thought blocks
// are kept in local history for display and persistence, but resent tokens are
// wasted when providers already got the visible answer.
func (a *Agent) requestHistory() []Message {
	msgs := make([]Message, len(a.history))
	copy(msgs, a.history)
	for i := range msgs {
		msgs[i].Reasoning = ""
		if msgs[i].Role == "assistant" {
			msgs[i].Content = reasoning.StripThoughts(msgs[i].Content)
		}
	}
	return msgs
}

// stream does one model turn, forwarding text deltas as they arrive.
func (a *Agent) stream(ctx context.Context) (Message, error) {
	msg := Message{Role: "assistant"}
	if a.send != nil {
		a.send(phaseMsg{phase: phaseWaiting})
	}
	started := time.Now()
	payload := map[string]any{
		"model": a.model, "messages": a.requestHistory(), "tools": tools, "stream": true,
		"stream_options": map[string]bool{"include_usage": true},
	}
	if a.effort != "" {
		payload["reasoning_effort"] = a.effort
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return msg, err
	}
	a.trace.Log("request.start", map[string]any{
		"provider": a.provider, "model": a.model, "url": a.baseURL + "/chat/completions",
		"messages": len(a.history), "tools": len(tools), "effort": a.effort,
		"payload": string(body),
	})
	fail := func(err error, fields map[string]any) (Message, error) {
		entry := map[string]any{
			"provider": a.provider, "model": a.model,
			"duration_ms": time.Since(started).Milliseconds(),
			"error":       err.Error(),
		}
		for k, v := range fields {
			entry[k] = v
		}
		a.trace.Log("request.error", entry)
		return msg, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return fail(err, nil)
	}
	req.Header.Set("Content-Type", "application/json")
	if a.key != "" {
		req.Header.Set("Authorization", "Bearer "+a.key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fail(err, nil)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		err := fmt.Errorf("%s: %s", res.Status, b)
		return fail(err, map[string]any{"status_code": res.StatusCode, "response": string(b)})
	}

	finished := false
	finishReason := ""
	var usage usageMsg
	hasUsage := false
	parser := &reasoning.Parser{}
	thoughtOpen := false
	emitSegments := func(segs []reasoning.Segment) {
		for _, seg := range segs {
			if seg.Kind == reasoning.Thought {
				if !thoughtOpen {
					a.send(thoughtMsg{})
					thoughtOpen = true
				}
				if seg.Text != "" {
					a.send(thoughtDeltaMsg(seg.Text))
				}
				continue
			}
			thoughtOpen = false
			if seg.Text != "" {
				a.send(deltaMsg(seg.Text))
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
			return fail(fmt.Errorf("bad chunk: %w", err), map[string]any{"chunk": data})
		}
		if chunk.Error != nil {
			return fail(errors.New(chunk.Error.Message), nil)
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
			finishReason = c.FinishReason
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
			emitSegments(parser.Feed(c.Delta.Content))
		}
		// Tool calls arrive in fragments, keyed by index.
		for _, t := range c.Delta.ToolCalls {
			if t.Index < 0 || t.Index > 63 {
				return fail(fmt.Errorf("bad tool call index %d", t.Index), nil)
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
	emitSegments(parser.Flush())
	if err := sc.Err(); err != nil {
		return fail(err, nil)
	}
	if !finished {
		return fail(errors.New("stream ended early"), nil)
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
	a.trace.Log("request.end", map[string]any{
		"provider": a.provider, "model": a.model,
		"duration_ms": time.Since(started).Milliseconds(),
		"status_code": res.StatusCode, "finish_reason": finishReason,
		"prompt_tokens": usage.prompt, "cached_tokens": usage.cached, "output_tokens": usage.output,
		"tool_calls": len(msg.ToolCalls), "response_chars": len(msg.Content),
		"reasoning_chars": len(msg.Reasoning),
	})
	return msg, nil
}

func toolPermissionTarget(name string, args toolArgs) string {
	switch name {
	case "bash":
		return args.Command
	case "search":
		return args.Query
	case "fetch":
		return args.URL
	case "read", "write", "edit":
		return args.Path
	default:
		return ""
	}
}

func toolSummary(name string, args toolArgs) string {
	detail := toolPermissionTarget(name, args)
	if detail == "" {
		return name
	}
	return name + " " + detail
}

func (a *Agent) permissionAction(tool, target string) string {
	if action, ok := permissions.Lookup(a.permissionOverrides, tool, target); ok {
		return action
	}
	if a.store != nil {
		if action, ok := a.store.LookupPermissionRule(tool, target); ok {
			return action
		}
	}
	// Build mode is autonomous by default; plan mode stays cautious and asks
	// before running shell commands.
	if !a.planMode && (tool == "write" || tool == "edit" || tool == "bash") {
		return permissions.Allow
	}
	return permissions.Ask
}

// call runs one tool call, asking the user first if it can change things.
// It always returns a result: the API rejects a tool call with no reply.
func toolExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

func (a *Agent) call(ctx context.Context, tc ToolCall) string {
	if ctx.Err() != nil {
		a.trace.Log("tool.cancelled", map[string]any{"name": tc.Function.Name})
		return "cancelled by user"
	}
	name := tc.Function.Name
	var args toolArgs
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		a.trace.Log("tool.invalid", map[string]any{"name": name, "error": err.Error()})
		return "invalid arguments: " + err.Error()
	}
	summary := toolSummary(name, args)
	a.send(toolMsg(summary))
	target := toolPermissionTarget(name, args)

	if a.planMode && (name == "write" || name == "edit") {
		a.trace.Log("tool.denied", map[string]any{"name": name, "target": target, "reason": "plan mode"})
		return fmt.Sprintf("error: %s not allowed in plan mode", name)
	}

	// Tools that need approval (modify files)
	needsApproval := name == "write" || name == "edit" || name == "bash"
	if needsApproval {
		switch a.permissionAction(name, target) {
		case "allow":
			needsApproval = false
		case "deny":
			a.trace.Log("tool.denied", map[string]any{"name": name, "target": target, "reason": "permission rule"})
			return fmt.Sprintf("permission denied for %s", name)
		}
	}
	var diffInfo *diff.DiffInfo
	if needsApproval {
		startTime := time.Now()
		var detail string
		switch name {
		case "write":
			// For write, show the new file content as a diff (all additions)
			generated := diff.GenerateDiff("", args.Content, args.Path)
			diffInfo = &diff.DiffInfo{
				Diff:      generated,
				ToolName:  name,
				Path:      args.Path,
				StartTime: startTime,
				IsNewFile: true,
			}
			detail = diff.FormatDiffForApproval(*diffInfo, 80) // Will be re-rendered by UI with actual width
		case "edit":
			// For edit, we need to read the file first to get old content
			b, err := a.root.ReadFile(args.Path)
			if err != nil {
				return "error reading file: " + err.Error()
			}
			oldContent := string(b)
			newContent := strings.Replace(oldContent, args.Old, args.New, 1)
			generated := diff.GenerateDiff(oldContent, newContent, args.Path)
			diffInfo = &diff.DiffInfo{
				Diff:      generated,
				ToolName:  name,
				Path:      args.Path,
				StartTime: startTime,
				IsNewFile: false,
			}
			detail = diff.FormatDiffForApproval(*diffInfo, 80)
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
	toolStarted := time.Now()
	a.trace.Log("tool.start", map[string]any{"name": name, "target": target})
	out, err := runTool(ctx, a.root, name, args, a.planMode)
	toolEntry := map[string]any{
		"name": name, "target": target,
		"duration_ms":  time.Since(toolStarted).Milliseconds(),
		"exit":         toolExitCode(err),
		"output_chars": len(out),
	}
	if err != nil {
		toolEntry["status"] = "error"
		toolEntry["error"] = err.Error()
		out += "\nerror: " + err.Error()
	} else {
		toolEntry["status"] = "ok"
	}
	a.trace.Log("tool.end", toolEntry)
	return truncate(out)
}

// Run loops model -> tools -> model until the model stops asking for tools.
func (a *Agent) Run(ctx context.Context, prompt string, planMode bool) {
	a.planMode = planMode
	a.history = append(a.history, Message{Role: "user", Content: prompt})
	a.trace.Log("run.start", map[string]any{
		"provider": a.provider, "model": a.model, "plan_mode": planMode,
		"session_id": a.sessionID, "history_messages": len(a.history),
	})
	for turn := 1; turn <= 25; turn++ { // hard cap on turns
		if steered := a.takeSteering(); len(steered) > 0 {
			a.history = append(a.history, steered...)
			a.send(steerAppliedMsg{count: len(steered)})
		}
		msg, err := a.stream(ctx)
		if err != nil {
			a.trace.Log("run.end", map[string]any{"turn": turn, "error": err.Error()})
			a.send(doneMsg{err})
			return
		}
		a.history = append(a.history, msg)
		if len(msg.ToolCalls) == 0 {
			a.saveProgress()
			if a.hasSteering() {
				continue
			}
			a.trace.Log("run.end", map[string]any{"turn": turn})
			a.send(doneMsg{})
			return
		}
		for _, tc := range msg.ToolCalls {
			a.history = append(a.history, Message{Role: "tool", ToolCallID: tc.ID, Content: a.call(ctx, tc)})
		}
		// Prune history if we're at 70% of context limit
		a.pruneHistory()
		a.saveProgress()
	}
	a.trace.Log("run.end", map[string]any{"turn": 25, "error": "stopped after 25 turns"})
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
	beforeTokens := estimatedTokens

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
		a.trace.Log("compaction.stub", map[string]any{
			"stubbed": stubCount, "tokens_before": beforeTokens,
			"tokens_after": estimatedTokens, "threshold": threshold,
		})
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
		a.trace.Log("compaction.summarize", map[string]any{
			"summarized_turns": summarizeCount,
			"tokens_before":    beforeTokens,
			"tokens_after":     a.estimateHistoryTokens(),
			"threshold":        threshold,
		})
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
