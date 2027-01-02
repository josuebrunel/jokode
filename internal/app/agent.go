package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/josuebrunel/jokod/internal/domain"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/diff"
	"github.com/josuebrunel/jokod/internal/permissions"
	"github.com/josuebrunel/jokod/internal/reasoning"
	"github.com/josuebrunel/jokod/internal/trace"
)

// ---------------------------------------------------------------- agent loop

const (
	PhaseWaiting    = "waiting"
	PhaseThinking   = "thinking"
	PhaseResponding = "responding"
	PhaseTool       = "tool"
)

const maxParallelTools = 4

// Events the agent goroutine sends to the UI.
type (
	DeltaMsg        string
	ThoughtDeltaMsg string
	ToolMsg         string
	ToolOutputMsg   struct{ Name, Line string }
	ToolStartMsg    struct{ Name, Detail string }
	ToolEndMsg      struct {
		Name, Target string
		Err          error
		OutputChars  int
	}
	PhaseMsg    struct{ Phase string }
	ApprovalMsg struct {
		Prompt   string
		Reply    chan bool
		DiffInfo *diff.DiffInfo // Diff information for display
		Tool     string
		Target   string
	}
	DoneMsg         struct{ Err error }
	ThoughtMsg      struct{}
	SteerAppliedMsg struct{ Count int }
	UsageMsg        struct {
		Total, Prompt, Cached, CacheWrite, Output int
		Cost                                      float64
	}
	WarnMsg string
)

// ApprovalChoices are the selectable permission decisions.
var ApprovalChoices = []string{"Allow once", "Always allow", "Deny"}

// PermissionStore looks up saved permission rules for tool calls.
type PermissionStore interface {
	LookupPermissionRule(tool, target string) (string, bool)
}

type Agent struct {
	Provider            string
	BaseURL, Key, Model string
	Effort              string // optional reasoning_effort
	Root                *os.Root
	History             []domain.Message
	Send                func(tea.Msg)
	ContextLimit        int // max tokens for context window
	OutputLimit         int // max output tokens per response
	ContextLocked       bool
	OutputLocked        bool
	RequestTimeout      time.Duration
	TurnTimeout         time.Duration
	BashTimeout         time.Duration
	MaxRetries          int
	RetryBase           time.Duration
	MaxTurns            int
	CompactionThreshold int
	TokenBudget         int
	CostBudget          float64
	Pricing             domain.ModelPricing
	PlanMode            bool
	Store               Store
	Trace               *trace.Logger
	PermissionOverrides map[string]string
	bashJobsMu          sync.Mutex
	bashJobs            map[string]*bashJob
	bashNextJob         int
	approvalMu          sync.Mutex
	BashGuard           *domain.BashGuard
	MCP                 MCPClient
	// toolRunner overrides local tool execution in tests.
	toolRunner func(ctx context.Context, name string, args toolArgs) (string, error)
	steerMu    sync.Mutex
	steerQueue []domain.Message
	SessionID  string
	Title      string
	CreatedAt  int64

	// Token accounting
	SessionPromptTokens     int
	SessionCachedTokens     int
	SessionCacheWriteTokens int
	SessionOutputTokens     int
	LastContextTokens       int
	ContextBaselineEstimate int
}

// Steer queues a user message to be added to the conversation at the next
// safe point while the agent is running.
func (a *Agent) Steer(prompt string) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	a.steerMu.Lock()
	a.steerQueue = append(a.steerQueue, domain.Message{Role: "user", Content: prompt})
	a.steerMu.Unlock()
}

func (a *Agent) TakeSteering() []domain.Message {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if len(a.steerQueue) == 0 {
		return nil
	}
	msgs := a.steerQueue
	a.steerQueue = nil
	return msgs
}

func (a *Agent) HasSteering() bool {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	return len(a.steerQueue) > 0
}

func (a *Agent) ResetSessionUsage() {
	a.SessionPromptTokens = 0
	a.SessionCachedTokens = 0
	a.SessionCacheWriteTokens = 0
	a.SessionOutputTokens = 0
	a.LastContextTokens = 0
	a.ContextBaselineEstimate = 0
}

func (a *Agent) SessionTotalTokens() int {
	return a.SessionPromptTokens + a.SessionOutputTokens
}

func (a *Agent) SessionCostEstimate() domain.CostEstimate {
	return a.Pricing.EstimateCost(
		a.SessionPromptTokens, a.SessionCachedTokens, a.SessionCacheWriteTokens, a.SessionOutputTokens)
}

// contextTokens returns the last reported request context size plus a
// conservative estimate for messages added since then, or a full estimator
// before the first provider turn reports usage.
func (a *Agent) ContextTokens() int {
	est := a.EstimateHistoryTokens()
	if a.LastContextTokens > 0 {
		if a.ContextBaselineEstimate <= 0 {
			return a.LastContextTokens
		}
		delta := est - a.ContextBaselineEstimate
		if delta < 0 {
			delta = 0
		}
		return a.LastContextTokens + delta
	}
	return est
}

func (a *Agent) BudgetCaps() domain.BudgetCaps {
	return domain.BudgetCaps{TokenBudget: a.TokenBudget, CostBudget: a.CostBudget}
}

func (a *Agent) checkBudget() error {
	return a.BudgetCaps().Check(a.SessionTotalTokens(), a.SessionCostEstimate().Total)
}

// applyCatalogSpec updates pricing and unlocked limits from a catalog entry.
// A nil spec means the model has no catalog entry, so limits reset to defaults.
func (a *Agent) ApplyCatalogSpec(spec *domain.ModelSpec) {
	var pricing domain.ModelPricing
	var contextLimit, outputLimit int
	if spec != nil {
		pricing = spec.Pricing
		contextLimit = spec.ContextLimit
		outputLimit = spec.OutputLimit
	}
	a.Pricing = pricing
	if !a.ContextLocked {
		if contextLimit > 0 {
			a.ContextLimit = contextLimit
		} else {
			a.ContextLimit = domain.DefaultContextLimit
		}
	}
	if !a.OutputLocked {
		a.OutputLimit = outputLimit
	}
}

// saveProgress persists the session after a completed turn so an interrupt or
// crash does not lose prior work. Save failures are surfaced as warnings and
// never stop the run.
func (a *Agent) saveProgress() {
	if a.Store == nil || a.SessionID == "" {
		return
	}
	if err := SaveAgentSession(a.Store, a); err != nil {
		a.Trace.Log("session.save.failed", map[string]any{
			"session_id": a.SessionID, "error": err.Error(),
		})
		if a.Send != nil {
			a.Send(WarnMsg("Failed to save session progress: " + err.Error()))
		}
		return
	}
	a.Trace.Log("session.save", map[string]any{
		"session_id":    a.SessionID,
		"messages":      len(a.History),
		"prompt_tokens": a.SessionPromptTokens,
		"output_tokens": a.SessionOutputTokens,
	})
}

// requestHistory returns a copy of the conversation for the provider with
// prior reasoning stripped: reasoning_content fields and inline thought blocks
// are kept in local history for display and persistence, but resent tokens are
// wasted when providers already got the visible answer.
func (a *Agent) requestHistory() []domain.Message {
	msgs := make([]domain.Message, len(a.History))
	copy(msgs, a.History)
	for i := range msgs {
		msgs[i].Reasoning = ""
		if msgs[i].Role == "assistant" {
			msgs[i].Content = reasoning.StripThoughts(msgs[i].Content)
		}
	}
	return msgs
}

type providerHTTPError struct {
	statusCode    int
	status        string
	body          string
	retryAfter    time.Duration
	hasRetryAfter bool
}

func (e *providerHTTPError) Error() string {
	msg := e.status
	if body := strings.TrimSpace(e.body); body != "" {
		msg += ": " + body
	}
	switch e.statusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		msg += " (check the API key and provider settings)"
	case http.StatusNotFound:
		msg += " (check the base URL and model)"
	}
	return msg
}

func (e *providerHTTPError) retryable() bool {
	return e.statusCode == http.StatusTooManyRequests || e.statusCode >= 500
}

type providerAttemptError struct {
	err           error
	retryable     bool
	retryAfter    time.Duration
	hasRetryAfter bool
}

func (e *providerAttemptError) Error() string { return e.err.Error() }
func (e *providerAttemptError) Unwrap() error { return e.err }

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			seconds = 0
		}
		return time.Duration(seconds) * time.Second, true
	}
	if t, err := http.ParseTime(value); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

func retryableAttempt(err error) (retryable bool, retryAfter time.Duration, hasRetryAfter bool) {
	var attemptErr *providerAttemptError
	if errors.As(err, &attemptErr) {
		return attemptErr.retryable, attemptErr.retryAfter, attemptErr.hasRetryAfter
	}
	return false, 0, false
}

func (a *Agent) retryDelay(attempt int, retryAfter time.Duration, hasRetryAfter bool) time.Duration {
	if hasRetryAfter {
		return retryAfter
	}
	base := a.RetryBase
	if base <= 0 {
		base = domain.DefaultRetryBase
	}
	exp := attempt - 1
	if exp < 0 {
		exp = 0
	}
	if exp > 10 {
		exp = 10
	}
	d := base * time.Duration(1<<uint(exp))
	if d <= 0 {
		return 0
	}
	// Add up to 50% jitter so concurrent clients do not retry in lockstep.
	return d + time.Duration(rand.Int64N(int64(d/2)+1))
}

// stream does one model turn, retrying transient provider failures before any
// partial output has been streamed to the UI. Once deltas have been emitted it
// returns the error instead of replaying partial content.
func (a *Agent) stream(ctx context.Context) (domain.Message, error) {
	if a.Send != nil {
		a.Send(PhaseMsg{Phase: PhaseWaiting})
	}
	if a.TurnTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.TurnTimeout)
		defer cancel()
	}
	attempts := a.MaxRetries + 1
	if attempts < 1 {
		attempts = 1
	}
	for attempt := 1; attempt <= attempts; attempt++ {
		msg, emitted, err := a.streamAttempt(ctx, attempt)
		if err == nil {
			return msg, nil
		}
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && a.TurnTimeout > 0 {
				return msg, fmt.Errorf("provider %s (%s) turn timed out after %s: %w", a.Provider, a.Model, a.TurnTimeout, err)
			}
			return msg, fmt.Errorf("provider %s (%s) request cancelled: %w", a.Provider, a.Model, err)
		}
		retryable, retryAfter, hasRetryAfter := retryableAttempt(err)
		if emitted || !retryable || attempt == attempts {
			return msg, fmt.Errorf("provider %s (%s) request failed after %d attempt(s): %w", a.Provider, a.Model, attempt, err)
		}
		delay := a.retryDelay(attempt, retryAfter, hasRetryAfter)
		a.Trace.Log("request.retry", map[string]any{
			"provider": a.Provider, "model": a.Model,
			"attempt": attempt, "max_attempts": attempts,
			"delay_ms": delay.Milliseconds(), "error": err.Error(),
		})
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return msg, fmt.Errorf("provider %s (%s) request cancelled: %w", a.Provider, a.Model, ctx.Err())
			case <-timer.C:
			}
		}
	}
	return domain.Message{Role: "assistant"}, errors.New("provider request failed")
}

func (a *Agent) streamAttempt(ctx context.Context, attempt int) (domain.Message, bool, error) {
	msg := domain.Message{Role: "assistant"}
	started := time.Now()
	attemptCtx := ctx
	var cancel context.CancelFunc
	if a.RequestTimeout > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, a.RequestTimeout)
		defer cancel()
	}
	logError := func(err error, fields map[string]any) {
		entry := map[string]any{
			"provider": a.Provider, "model": a.Model, "attempt": attempt,
			"duration_ms": time.Since(started).Milliseconds(), "error": err.Error(),
		}
		for k, v := range fields {
			entry[k] = v
		}
		a.Trace.Log("request.error", entry)
	}
	fail := func(err error, emitted bool, retryable bool, fields map[string]any) (domain.Message, bool, error) {
		if a.RequestTimeout > 0 && ctx.Err() == nil && errors.Is(attemptCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("provider request timed out after %s", a.RequestTimeout)
			retryable = true
		}
		logError(err, fields)
		return msg, emitted, &providerAttemptError{err: err, retryable: retryable}
	}
	agentTools := toolListFor(a.MCP)
	payload := map[string]any{
		"model": a.Model, "messages": a.requestHistory(), "tools": agentTools, "stream": true,
		"stream_options": map[string]bool{"include_usage": true},
	}
	if a.Effort != "" {
		payload["reasoning_effort"] = a.Effort
	}
	if a.OutputLimit > 0 {
		payload["max_tokens"] = a.OutputLimit
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fail(err, false, false, nil)
	}
	a.Trace.Log("request.start", map[string]any{
		"provider": a.Provider, "model": a.Model, "url": a.BaseURL + "/chat/completions",
		"attempt": attempt, "messages": len(a.History), "tools": len(agentTools),
		"effort": a.Effort, "payload": string(body),
	})
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, a.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return fail(err, false, false, nil)
	}
	req.Header.Set("Content-Type", "application/json")
	if a.Key != "" {
		req.Header.Set("Authorization", "Bearer "+a.Key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		networkRetryable := ctx.Err() == nil
		return fail(err, false, networkRetryable, nil)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		retryAfter, hasRetryAfter := parseRetryAfter(res.Header.Get("Retry-After"), time.Now())
		statusErr := &providerHTTPError{
			statusCode: res.StatusCode, status: res.Status, body: string(b),
			retryAfter: retryAfter, hasRetryAfter: hasRetryAfter,
		}
		logError(statusErr, map[string]any{"status_code": res.StatusCode, "response": string(b)})
		return msg, false, &providerAttemptError{
			err: statusErr, retryable: statusErr.retryable(),
			retryAfter: retryAfter, hasRetryAfter: hasRetryAfter,
		}
	}

	emitted := false
	finished := false
	finishReason := ""
	var usage UsageMsg
	hasUsage := false
	parser := &reasoning.Parser{}
	thoughtOpen := false
	emitSegments := func(segs []reasoning.Segment) {
		for _, seg := range segs {
			if seg.Kind == reasoning.Thought {
				if !thoughtOpen {
					a.Send(ThoughtMsg{})
					thoughtOpen = true
				}
				if seg.Text != "" {
					a.Send(ThoughtDeltaMsg(seg.Text))
				}
				continue
			}
			thoughtOpen = false
			if seg.Text != "" {
				a.Send(DeltaMsg(seg.Text))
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
				Total         int `json:"total_tokens"`
				Prompt        int `json:"prompt_tokens"`
				Completion    int `json:"completion_tokens"`
				CacheHit      int `json:"prompt_cache_hit_tokens"`
				CacheCreation int `json:"cache_creation_input_tokens"`
				Details       struct {
					Cached     int `json:"cached_tokens"`
					CacheWrite int `json:"cache_write_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
					ToolCalls []struct {
						Index int `json:"index"`
						domain.ToolCall
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return fail(fmt.Errorf("bad chunk: %w", err), emitted, false, map[string]any{"chunk": data})
		}
		if chunk.Error != nil {
			return fail(errors.New(chunk.Error.Message), emitted, false, nil)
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
			cacheWriteTokens := u.Details.CacheWrite
			if cacheWriteTokens == 0 {
				cacheWriteTokens = u.CacheCreation
			}
			totalTokens := u.Total
			if totalTokens == 0 {
				totalTokens = u.Prompt + outputTokens
			}
			turnCost := a.Pricing.EstimateCost(u.Prompt, cachedTokens, cacheWriteTokens, outputTokens).Total
			usage = UsageMsg{
				Total: totalTokens, Prompt: u.Prompt, Cached: cachedTokens,
				CacheWrite: cacheWriteTokens, Output: outputTokens, Cost: turnCost,
			}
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
			emitted = true
			if msg.Reasoning == "" {
				a.Send(ThoughtMsg{})
			}
			msg.Reasoning += c.Delta.Reasoning
			a.Send(ThoughtDeltaMsg(c.Delta.Reasoning))
		}
		if c.Delta.Content != "" {
			emitted = true
			msg.Content += c.Delta.Content
			emitSegments(parser.Feed(c.Delta.Content))
		}
		// Tool calls arrive in fragments, keyed by index.
		for _, t := range c.Delta.ToolCalls {
			emitted = true
			if t.Index < 0 || t.Index > 63 {
				return fail(fmt.Errorf("bad tool call index %d", t.Index), emitted, false, nil)
			}
			for len(msg.ToolCalls) <= t.Index {
				msg.ToolCalls = append(msg.ToolCalls, domain.ToolCall{Type: "function"})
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
		return fail(err, emitted, ctx.Err() == nil, nil)
	}
	if !finished {
		return fail(errors.New("stream ended early"), emitted, ctx.Err() == nil, nil)
	}
	if hasUsage {
		a.SessionPromptTokens += usage.Prompt
		a.SessionCachedTokens += usage.Cached
		a.SessionCacheWriteTokens += usage.CacheWrite
		a.SessionOutputTokens += usage.Output
		a.LastContextTokens = usage.Prompt + usage.Output
		a.ContextBaselineEstimate = a.EstimateHistoryTokens()
		msg.PromptTokens = usage.Prompt
		msg.CachedTokens = usage.Cached
		msg.CacheWriteTokens = usage.CacheWrite
		msg.OutputTokens = usage.Output
		a.Send(usage)
	} else {
		a.LastContextTokens = 0
		a.ContextBaselineEstimate = 0
	}
	a.Trace.Log("request.end", map[string]any{
		"provider": a.Provider, "model": a.Model, "attempt": attempt,
		"duration_ms": time.Since(started).Milliseconds(),
		"status_code": res.StatusCode, "finish_reason": finishReason,
		"prompt_tokens": usage.Prompt, "cached_tokens": usage.Cached,
		"cache_write_tokens": usage.CacheWrite, "output_tokens": usage.Output,
		"cost_usd":   usage.Cost,
		"tool_calls": len(msg.ToolCalls), "response_chars": len(msg.Content),
		"reasoning_chars": len(msg.Reasoning),
	})
	return msg, emitted, nil
}

func toolPermissionTarget(name string, args toolArgs) string {
	switch name {
	case "bash":
		action := strings.ToLower(strings.TrimSpace(args.Action))
		if action == "" || action == "run" || action == "start" {
			return args.Command
		}
		if args.JobID != "" {
			return action + " " + args.JobID
		}
		return action
	case "mcp":
		action := strings.ToLower(strings.TrimSpace(args.Action))
		server := strings.TrimSpace(args.Server)
		toolName := strings.TrimSpace(args.Tool)
		switch action {
		case "call", "describe":
			if server != "" && toolName != "" {
				return server + ":" + toolName
			}
			if server != "" {
				return server
			}
		case "list":
			if server != "" {
				return server
			}
			return "list"
		default:
			if server != "" {
				return server
			}
			return action
		}
		return action
	case "search":
		return args.Query
	case "fetch":
		return args.URL
	case "apply_patch":
		return applyPatchTarget(args)
	case "grep", "glob":
		return args.Pattern
	case "ls":
		if args.Path == "" {
			return "."
		}
		return args.Path
	case "read", "write", "edit":
		return args.Path
	default:
		return ""
	}
}

func toolSummary(name string, args toolArgs) string {
	detail := toolPermissionTarget(name, args)
	if name == "mcp" {
		action := strings.ToLower(strings.TrimSpace(args.Action))
		if action != "" && detail != action {
			detail = action + " " + detail
		}
	}
	if detail == "" {
		return name
	}
	return name + " " + detail
}

func (a *Agent) effectiveBashGuard() *domain.BashGuard {
	if a != nil && a.BashGuard != nil {
		return a.BashGuard
	}
	return domain.DefaultBashGuard
}

// permissionDecision resolves the action for a tool call and the reason it was
// chosen. Explicit CLI and saved permission rules always take precedence over
// dangerous-command guardrails, which in turn take precedence over mode
// defaults.
func (a *Agent) permissionDecision(tool, target string) (string, string) {
	if action, ok := permissions.Lookup(a.PermissionOverrides, tool, target); ok {
		return action, "cli override"
	}
	if a.Store != nil {
		if action, ok := a.Store.LookupPermissionRule(tool, target); ok {
			return action, "permission rule"
		}
	}
	if tool == "bash" {
		guard := a.effectiveBashGuard()
		if _, matched := guard.Match(target); matched {
			return guard.Action, "dangerous bash pattern"
		}
	}
	// Build mode is autonomous by default; plan mode stays cautious and asks
	// before running shell commands.
	if !a.PlanMode && (tool == "write" || tool == "edit" || tool == "apply_patch" || tool == "bash") {
		return permissions.Allow, "build mode default"
	}
	return permissions.Ask, "default"
}

func (a *Agent) permissionAction(tool, target string) string {
	action, _ := a.permissionDecision(tool, target)
	return action
}

func (a *Agent) CloseMCP() {
	if a != nil && a.MCP != nil {
		_ = a.MCP.Close()
	}
}

// call runs one tool call, asking the user first if it can change things.
// It always returns a result: the API rejects a tool call with no reply.
func toolExitCode(err error) int {
	if err == nil {
		return 0
	}
	var coder interface{ ExitCode() int }
	if errors.As(err, &coder) {
		return coder.ExitCode()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

func (a *Agent) call(ctx context.Context, tc domain.ToolCall) string {
	return a.callWith(ctx, tc, a.Send)
}

// sendTool forwards an event to the UI when a sender is configured.
func sendTool(send func(tea.Msg), msg tea.Msg) {
	if send != nil {
		send(msg)
	}
}

// askApproval serializes interactive approval prompts and waits for a decision
// or cancellation.
func (a *Agent) askApproval(ctx context.Context, send func(tea.Msg), msg ApprovalMsg) (approved, cancelled bool) {
	if send == nil {
		return false, false
	}
	msg.Reply = make(chan bool, 1)
	a.approvalMu.Lock()
	defer a.approvalMu.Unlock()
	if ctx.Err() != nil {
		return false, true
	}
	send(msg)
	select {
	case ok := <-msg.Reply:
		return ok, false
	case <-ctx.Done():
		return false, true
	}
}

// parallelToolCall reports whether a call is read-only and idempotent enough
// to run alongside other read-only calls in the same model response.
func parallelToolCall(tc domain.ToolCall) bool {
	switch tc.Function.Name {
	case "read", "grep", "glob", "ls", "search", "fetch":
		return true
	}
	return false
}

// callBatch executes the tool calls from one model response. Consecutive
// read-only calls run concurrently with a bounded worker pool; calls that can
// modify state run one at a time as barriers. Results keep call order, and
// buffered UI messages for parallel calls are replayed in call order so the
// transcript stays deterministic.
func (a *Agent) callBatch(ctx context.Context, calls []domain.ToolCall) []string {
	results := make([]string, len(calls))
	for i := 0; i < len(calls); {
		if !parallelToolCall(calls[i]) {
			results[i] = a.call(ctx, calls[i])
			i++
			continue
		}
		end := i + 1
		for end < len(calls) && parallelToolCall(calls[end]) {
			end++
		}
		if end-i == 1 {
			results[i] = a.call(ctx, calls[i])
		} else {
			a.callParallel(ctx, calls[i:end], results[i:end])
		}
		i = end
	}
	return results
}

// callParallel runs a read-only batch with at most maxParallelTools calls in
// flight and replays each call's UI events in original order.
func (a *Agent) callParallel(ctx context.Context, calls []domain.ToolCall, results []string) {
	buffers := make([][]tea.Msg, len(calls))
	sem := make(chan struct{}, maxParallelTools)
	var wg sync.WaitGroup
	for i, tc := range calls {
		if ctx.Err() != nil {
			a.Trace.Log("tool.cancelled", map[string]any{"name": tc.Function.Name})
			results[i] = "cancelled by user"
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			a.Trace.Log("tool.cancelled", map[string]any{"name": tc.Function.Name})
			results[i] = "cancelled by user"
			continue
		}
		if ctx.Err() != nil {
			<-sem
			a.Trace.Log("tool.cancelled", map[string]any{"name": tc.Function.Name})
			results[i] = "cancelled by user"
			continue
		}
		wg.Add(1)
		idx, call := i, tc
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			send := func(msg tea.Msg) {
				buffers[idx] = append(buffers[idx], msg)
			}
			results[idx] = a.callWith(ctx, call, send)
		}()
	}
	wg.Wait()
	for i := range calls {
		for _, msg := range buffers[i] {
			sendTool(a.Send, msg)
		}
	}
}

func (a *Agent) callWith(ctx context.Context, tc domain.ToolCall, send func(tea.Msg)) string {
	if ctx.Err() != nil {
		a.Trace.Log("tool.cancelled", map[string]any{"name": tc.Function.Name})
		return "cancelled by user"
	}
	name := tc.Function.Name
	var args toolArgs
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		a.Trace.Log("tool.invalid", map[string]any{"name": name, "error": err.Error()})
		return "invalid arguments: " + err.Error()
	}
	summary := toolSummary(name, args)
	sendTool(send, ToolMsg(summary))
	target := toolPermissionTarget(name, args)

	if a.PlanMode && (name == "write" || name == "edit" || name == "apply_patch") {
		a.Trace.Log("tool.denied", map[string]any{"name": name, "target": target, "reason": "plan mode"})
		return fmt.Sprintf("error: %s not allowed in plan mode", name)
	}

	// Tools that need approval (modify files or run external MCP tools)
	needsApproval := name == "write" || name == "edit" || name == "apply_patch" || name == "bash" || name == "mcp"
	decision, decisionReason := "allow", ""
	if name == "mcp" {
		var immediate string
		decision, decisionReason, immediate = a.mcpPermissionDecision(args, target)
		if immediate != "" {
			a.Trace.Log("tool.denied", map[string]any{"name": name, "target": target, "reason": decisionReason})
			return immediate
		}
		switch decision {
		case "allow":
			needsApproval = false
		case "ask":
			needsApproval = true
		case "deny":
			a.Trace.Log("tool.denied", map[string]any{"name": name, "target": target, "reason": decisionReason})
			return fmt.Sprintf("permission denied for %s", name)
		}
	} else if needsApproval {
		decision, decisionReason = a.permissionDecision(name, target)
		switch decision {
		case "allow":
			needsApproval = false
		case "deny":
			a.Trace.Log("tool.denied", map[string]any{"name": name, "target": target, "reason": decisionReason})
			if decisionReason == "dangerous bash pattern" {
				return fmt.Sprintf("permission denied for %s: dangerous command pattern", name)
			}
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
			b, err := a.Root.ReadFile(args.Path)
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
		case "apply_patch":
			plan, err := prepareApplyPatch(a.Root, args.Edits)
			if err != nil {
				return "error: " + err.Error()
			}
			detail = formatApplyPatchPreview(plan)
		case "bash":
			warning := "[Warning: bash is not sandboxed and can modify files outside the project]"
			if a.PlanMode {
				warning = "[Plan mode: bash is not sandboxed and is allowed with approval, but it can still modify files]"
			}
			if decisionReason == "dangerous bash pattern" {
				warning = "[Guardrail: dangerous bash command pattern matched] " + warning
			}
			detail = summary + "\n" + warning
		case "mcp":
			detail = summary
			if strings.TrimSpace(args.Args) != "" {
				detail += "\nArgs: " + strings.TrimSpace(args.Args)
			}
			detail += "\n[Warning: MCP tools run on an external server and may modify files or call external systems]"
		}
		approved, cancelled := a.askApproval(ctx, send, ApprovalMsg{
			Prompt: detail, DiffInfo: diffInfo, Tool: name, Target: target,
		})
		if cancelled {
			return "cancelled by user"
		}
		if !approved {
			return "the user denied this call"
		}
	}

	detail := ""
	if name == "bash" {
		detail = args.Command
	}
	sendTool(send, ToolStartMsg{Name: name, Detail: detail})
	toolStarted := time.Now()
	a.Trace.Log("tool.start", map[string]any{"name": name, "target": target})
	var out string
	var err error
	switch {
	case a.toolRunner != nil:
		out, err = a.toolRunner(ctx, name, args)
	case name == "bash":
		out, err = a.runBash(ctx, args, send)
	case name == "mcp":
		out, err = runMCPTool(ctx, a.MCP, args, a.PlanMode)
	default:
		out, err = runTool(ctx, a.Root, name, args, a.PlanMode)
	}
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
	a.Trace.Log("tool.end", toolEntry)
	sendTool(send, ToolEndMsg{Name: name, Target: target, Err: err, OutputChars: len(out)})
	return truncate(out)
}

func (a *Agent) EffectiveMaxTurns() int {
	if a.MaxTurns > 0 {
		return a.MaxTurns
	}
	return domain.DefaultMaxTurns
}

// Run loops model -> tools -> model until the model stops asking for tools.
func (a *Agent) Run(ctx context.Context, prompt string, planMode bool) {
	a.PlanMode = planMode
	a.History = append(a.History, domain.Message{Role: "user", Content: prompt})
	a.Trace.Log("run.start", map[string]any{
		"provider": a.Provider, "model": a.Model, "plan_mode": planMode,
		"session_id": a.SessionID, "history_messages": len(a.History),
	})
	maxTurns := a.EffectiveMaxTurns()
	for turn := 1; turn <= maxTurns; turn++ { // hard cap on turns
		if err := a.checkBudget(); err != nil {
			a.Trace.Log("budget.exceeded", map[string]any{
				"turn": turn, "error": err.Error(),
				"tokens": a.SessionTotalTokens(), "cost_usd": a.SessionCostEstimate().Total,
				"token_budget": a.TokenBudget, "cost_budget": a.CostBudget,
			})
			a.Trace.Log("run.end", map[string]any{"turn": turn, "error": err.Error()})
			a.Send(DoneMsg{Err: err})
			return
		}
		if steered := a.TakeSteering(); len(steered) > 0 {
			a.History = append(a.History, steered...)
			a.Send(SteerAppliedMsg{Count: len(steered)})
		}
		msg, err := a.stream(ctx)
		if err != nil {
			a.Trace.Log("run.end", map[string]any{"turn": turn, "error": err.Error()})
			a.Send(DoneMsg{Err: err})
			return
		}
		a.History = append(a.History, msg)
		if a.LastContextTokens > 0 {
			a.ContextBaselineEstimate = a.EstimateHistoryTokens()
		} else {
			a.ContextBaselineEstimate = 0
		}
		if err := a.checkBudget(); err != nil {
			for _, tc := range msg.ToolCalls {
				a.History = append(a.History, domain.Message{
					Role: "tool", ToolCallID: tc.ID, Content: "not executed: " + err.Error(),
				})
			}
			a.saveProgress()
			a.Trace.Log("budget.exceeded", map[string]any{
				"turn": turn, "error": err.Error(),
				"tokens": a.SessionTotalTokens(), "cost_usd": a.SessionCostEstimate().Total,
				"token_budget": a.TokenBudget, "cost_budget": a.CostBudget,
			})
			a.Trace.Log("run.end", map[string]any{"turn": turn, "error": err.Error()})
			a.Send(DoneMsg{Err: err})
			return
		}
		if len(msg.ToolCalls) == 0 {
			a.saveProgress()
			if a.HasSteering() {
				continue
			}
			a.Trace.Log("run.end", map[string]any{"turn": turn})
			a.Send(DoneMsg{})
			return
		}
		if a.shouldCreateCheckpoint(msg.ToolCalls) {
			a.createTurnCheckpoint(turn)
		}
		results := a.callBatch(ctx, msg.ToolCalls)
		for i, tc := range msg.ToolCalls {
			a.History = append(a.History, domain.Message{Role: "tool", ToolCallID: tc.ID, Content: results[i]})
		}
		if res := a.CompactHistory(ctx); res.Compacted {
			sendTool(a.Send, CompactionMsg{Result: res})
		}
		a.saveProgress()
	}
	err := fmt.Errorf("stopped after %d turns", maxTurns)
	a.Trace.Log("run.end", map[string]any{"turn": maxTurns, "error": err.Error()})
	a.Send(DoneMsg{Err: err})
}
