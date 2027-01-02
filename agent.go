package main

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

const (
	defaultRequestTimeout = 2 * time.Minute
	defaultTurnTimeout    = 10 * time.Minute
	defaultMaxRetries     = 3
	defaultRetryBase      = 500 * time.Millisecond
	maxParallelTools      = 4
)

// Events the agent goroutine sends to the UI.
type (
	deltaMsg        string
	thoughtDeltaMsg string
	toolMsg         string
	toolOutputMsg   struct{ name, line string }
	toolStartMsg    struct{ name, detail string }
	toolEndMsg      struct {
		name, target string
		err          error
		outputChars  int
	}
	phaseMsg    struct{ phase string }
	approvalMsg struct {
		prompt   string
		reply    chan bool
		diffInfo *diff.DiffInfo // Diff information for display
		tool     string
		target   string
	}
	doneMsg         struct{ err error }
	thoughtMsg      struct{}
	steerAppliedMsg struct{ count int }
	usageMsg        struct {
		total, prompt, cached, cacheWrite, output int
		cost                                      float64
	}
	warnMsg string
)

type Agent struct {
	provider            string
	baseURL, key, model string
	effort              string // optional reasoning_effort
	root                *os.Root
	history             []Message
	send                func(tea.Msg)
	contextLimit        int // max tokens for context window
	outputLimit         int // max output tokens per response
	contextLocked       bool
	outputLocked        bool
	requestTimeout      time.Duration
	turnTimeout         time.Duration
	bashTimeout         time.Duration
	maxRetries          int
	retryBase           time.Duration
	maxTurns            int
	tokenBudget         int
	costBudget          float64
	pricing             ModelPricing
	planMode            bool
	store               *SessionStore
	trace               *trace.Logger
	permissionOverrides map[string]string
	bashJobsMu          sync.Mutex
	bashJobs            map[string]*bashJob
	bashNextJob         int
	approvalMu          sync.Mutex
	bashGuard           *bashGuard
	// toolRunner overrides local tool execution in tests.
	toolRunner func(ctx context.Context, name string, args toolArgs) (string, error)
	steerMu    sync.Mutex
	steerQueue []Message
	sessionID  string
	title      string
	createdAt  int64

	// Token accounting
	sessionPromptTokens     int
	sessionCachedTokens     int
	sessionCacheWriteTokens int
	sessionOutputTokens     int
	lastContextTokens       int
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
	a.sessionCacheWriteTokens = 0
	a.sessionOutputTokens = 0
	a.lastContextTokens = 0
}

func (a *Agent) sessionTotalTokens() int {
	return a.sessionPromptTokens + a.sessionOutputTokens
}

func (a *Agent) sessionCostEstimate() CostEstimate {
	return a.pricing.EstimateCost(
		a.sessionPromptTokens, a.sessionCachedTokens, a.sessionCacheWriteTokens, a.sessionOutputTokens)
}

// contextTokens returns the last request context size, or an estimate from
// history before the first provider turn completes.
func (a *Agent) contextTokens() int {
	if a.lastContextTokens > 0 {
		return a.lastContextTokens
	}
	return a.estimateHistoryTokens()
}

func (a *Agent) budgetCaps() BudgetCaps {
	return BudgetCaps{TokenBudget: a.tokenBudget, CostBudget: a.costBudget}
}

func (a *Agent) checkBudget() error {
	return a.budgetCaps().Check(a.sessionTotalTokens(), a.sessionCostEstimate().Total)
}

// applyCatalogSpec updates pricing and unlocked limits from a catalog entry.
// A nil spec means the model has no catalog entry, so limits reset to defaults.
func (a *Agent) applyCatalogSpec(spec *ModelSpec) {
	var pricing ModelPricing
	var contextLimit, outputLimit int
	if spec != nil {
		pricing = spec.Pricing
		contextLimit = spec.ContextLimit
		outputLimit = spec.OutputLimit
	}
	a.pricing = pricing
	if !a.contextLocked {
		if contextLimit > 0 {
			a.contextLimit = contextLimit
		} else {
			a.contextLimit = defaultContextLimit
		}
	}
	if !a.outputLocked {
		a.outputLimit = outputLimit
	}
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
	base := a.retryBase
	if base <= 0 {
		base = defaultRetryBase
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
func (a *Agent) stream(ctx context.Context) (Message, error) {
	if a.send != nil {
		a.send(phaseMsg{phase: phaseWaiting})
	}
	if a.turnTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.turnTimeout)
		defer cancel()
	}
	attempts := a.maxRetries + 1
	if attempts < 1 {
		attempts = 1
	}
	for attempt := 1; attempt <= attempts; attempt++ {
		msg, emitted, err := a.streamAttempt(ctx, attempt)
		if err == nil {
			return msg, nil
		}
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && a.turnTimeout > 0 {
				return msg, fmt.Errorf("provider %s (%s) turn timed out after %s: %w", a.provider, a.model, a.turnTimeout, err)
			}
			return msg, fmt.Errorf("provider %s (%s) request cancelled: %w", a.provider, a.model, err)
		}
		retryable, retryAfter, hasRetryAfter := retryableAttempt(err)
		if emitted || !retryable || attempt == attempts {
			return msg, fmt.Errorf("provider %s (%s) request failed after %d attempt(s): %w", a.provider, a.model, attempt, err)
		}
		delay := a.retryDelay(attempt, retryAfter, hasRetryAfter)
		a.trace.Log("request.retry", map[string]any{
			"provider": a.provider, "model": a.model,
			"attempt": attempt, "max_attempts": attempts,
			"delay_ms": delay.Milliseconds(), "error": err.Error(),
		})
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return msg, fmt.Errorf("provider %s (%s) request cancelled: %w", a.provider, a.model, ctx.Err())
			case <-timer.C:
			}
		}
	}
	return Message{Role: "assistant"}, errors.New("provider request failed")
}

func (a *Agent) streamAttempt(ctx context.Context, attempt int) (Message, bool, error) {
	msg := Message{Role: "assistant"}
	started := time.Now()
	attemptCtx := ctx
	var cancel context.CancelFunc
	if a.requestTimeout > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, a.requestTimeout)
		defer cancel()
	}
	logError := func(err error, fields map[string]any) {
		entry := map[string]any{
			"provider": a.provider, "model": a.model, "attempt": attempt,
			"duration_ms": time.Since(started).Milliseconds(), "error": err.Error(),
		}
		for k, v := range fields {
			entry[k] = v
		}
		a.trace.Log("request.error", entry)
	}
	fail := func(err error, emitted bool, retryable bool, fields map[string]any) (Message, bool, error) {
		if a.requestTimeout > 0 && ctx.Err() == nil && errors.Is(attemptCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("provider request timed out after %s", a.requestTimeout)
			retryable = true
		}
		logError(err, fields)
		return msg, emitted, &providerAttemptError{err: err, retryable: retryable}
	}
	payload := map[string]any{
		"model": a.model, "messages": a.requestHistory(), "tools": tools, "stream": true,
		"stream_options": map[string]bool{"include_usage": true},
	}
	if a.effort != "" {
		payload["reasoning_effort"] = a.effort
	}
	if a.outputLimit > 0 {
		payload["max_tokens"] = a.outputLimit
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fail(err, false, false, nil)
	}
	a.trace.Log("request.start", map[string]any{
		"provider": a.provider, "model": a.model, "url": a.baseURL + "/chat/completions",
		"attempt": attempt, "messages": len(a.history), "tools": len(tools),
		"effort": a.effort, "payload": string(body),
	})
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, a.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return fail(err, false, false, nil)
	}
	req.Header.Set("Content-Type", "application/json")
	if a.key != "" {
		req.Header.Set("Authorization", "Bearer "+a.key)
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
						ToolCall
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
			turnCost := a.pricing.EstimateCost(u.Prompt, cachedTokens, cacheWriteTokens, outputTokens).Total
			usage = usageMsg{
				total: totalTokens, prompt: u.Prompt, cached: cachedTokens,
				cacheWrite: cacheWriteTokens, output: outputTokens, cost: turnCost,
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
				a.send(thoughtMsg{})
			}
			msg.Reasoning += c.Delta.Reasoning
			a.send(thoughtDeltaMsg(c.Delta.Reasoning))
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
		return fail(err, emitted, ctx.Err() == nil, nil)
	}
	if !finished {
		return fail(errors.New("stream ended early"), emitted, ctx.Err() == nil, nil)
	}
	if hasUsage {
		a.sessionPromptTokens += usage.prompt
		a.sessionCachedTokens += usage.cached
		a.sessionCacheWriteTokens += usage.cacheWrite
		a.sessionOutputTokens += usage.output
		a.lastContextTokens = usage.prompt + usage.output
		msg.PromptTokens = usage.prompt
		msg.CachedTokens = usage.cached
		msg.CacheWriteTokens = usage.cacheWrite
		msg.OutputTokens = usage.output
		a.send(usage)
	}
	a.trace.Log("request.end", map[string]any{
		"provider": a.provider, "model": a.model, "attempt": attempt,
		"duration_ms": time.Since(started).Milliseconds(),
		"status_code": res.StatusCode, "finish_reason": finishReason,
		"prompt_tokens": usage.prompt, "cached_tokens": usage.cached,
		"cache_write_tokens": usage.cacheWrite, "output_tokens": usage.output,
		"cost_usd":   usage.cost,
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
	if detail == "" {
		return name
	}
	return name + " " + detail
}

func (a *Agent) effectiveBashGuard() *bashGuard {
	if a != nil && a.bashGuard != nil {
		return a.bashGuard
	}
	return defaultBashGuard
}

// permissionDecision resolves the action for a tool call and the reason it was
// chosen. Explicit CLI and saved permission rules always take precedence over
// dangerous-command guardrails, which in turn take precedence over mode
// defaults.
func (a *Agent) permissionDecision(tool, target string) (string, string) {
	if action, ok := permissions.Lookup(a.permissionOverrides, tool, target); ok {
		return action, "cli override"
	}
	if a.store != nil {
		if action, ok := a.store.LookupPermissionRule(tool, target); ok {
			return action, "permission rule"
		}
	}
	if tool == "bash" {
		guard := a.effectiveBashGuard()
		if _, matched := guard.match(target); matched {
			return guard.action, "dangerous bash pattern"
		}
	}
	// Build mode is autonomous by default; plan mode stays cautious and asks
	// before running shell commands.
	if !a.planMode && (tool == "write" || tool == "edit" || tool == "apply_patch" || tool == "bash") {
		return permissions.Allow, "build mode default"
	}
	return permissions.Ask, "default"
}

func (a *Agent) permissionAction(tool, target string) string {
	action, _ := a.permissionDecision(tool, target)
	return action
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

func (a *Agent) call(ctx context.Context, tc ToolCall) string {
	return a.callWith(ctx, tc, a.send)
}

// sendTool forwards an event to the UI when a sender is configured.
func sendTool(send func(tea.Msg), msg tea.Msg) {
	if send != nil {
		send(msg)
	}
}

// askApproval serializes interactive approval prompts and waits for a decision
// or cancellation.
func (a *Agent) askApproval(ctx context.Context, send func(tea.Msg), msg approvalMsg) (approved, cancelled bool) {
	if send == nil {
		return false, false
	}
	msg.reply = make(chan bool, 1)
	a.approvalMu.Lock()
	defer a.approvalMu.Unlock()
	if ctx.Err() != nil {
		return false, true
	}
	send(msg)
	select {
	case ok := <-msg.reply:
		return ok, false
	case <-ctx.Done():
		return false, true
	}
}

// parallelToolCall reports whether a call is read-only and idempotent enough
// to run alongside other read-only calls in the same model response.
func parallelToolCall(tc ToolCall) bool {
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
func (a *Agent) callBatch(ctx context.Context, calls []ToolCall) []string {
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
func (a *Agent) callParallel(ctx context.Context, calls []ToolCall, results []string) {
	buffers := make([][]tea.Msg, len(calls))
	sem := make(chan struct{}, maxParallelTools)
	var wg sync.WaitGroup
	for i, tc := range calls {
		if ctx.Err() != nil {
			a.trace.Log("tool.cancelled", map[string]any{"name": tc.Function.Name})
			results[i] = "cancelled by user"
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			a.trace.Log("tool.cancelled", map[string]any{"name": tc.Function.Name})
			results[i] = "cancelled by user"
			continue
		}
		if ctx.Err() != nil {
			<-sem
			a.trace.Log("tool.cancelled", map[string]any{"name": tc.Function.Name})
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
			sendTool(a.send, msg)
		}
	}
}

func (a *Agent) callWith(ctx context.Context, tc ToolCall, send func(tea.Msg)) string {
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
	sendTool(send, toolMsg(summary))
	target := toolPermissionTarget(name, args)

	if a.planMode && (name == "write" || name == "edit" || name == "apply_patch") {
		a.trace.Log("tool.denied", map[string]any{"name": name, "target": target, "reason": "plan mode"})
		return fmt.Sprintf("error: %s not allowed in plan mode", name)
	}

	// Tools that need approval (modify files)
	needsApproval := name == "write" || name == "edit" || name == "apply_patch" || name == "bash"
	decision, decisionReason := "allow", ""
	if needsApproval {
		decision, decisionReason = a.permissionDecision(name, target)
		switch decision {
		case "allow":
			needsApproval = false
		case "deny":
			a.trace.Log("tool.denied", map[string]any{"name": name, "target": target, "reason": decisionReason})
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
		case "apply_patch":
			plan, err := prepareApplyPatch(a.root, args.Edits)
			if err != nil {
				return "error: " + err.Error()
			}
			detail = formatApplyPatchPreview(plan)
		case "bash":
			warning := "[Warning: bash is not sandboxed and can modify files outside the project]"
			if a.planMode {
				warning = "[Plan mode: bash is not sandboxed and is allowed with approval, but it can still modify files]"
			}
			if decisionReason == "dangerous bash pattern" {
				warning = "[Guardrail: dangerous bash command pattern matched] " + warning
			}
			detail = summary + "\n" + warning
		}
		approved, cancelled := a.askApproval(ctx, send, approvalMsg{
			prompt: detail, diffInfo: diffInfo, tool: name, target: target,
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
	sendTool(send, toolStartMsg{name: name, detail: detail})
	toolStarted := time.Now()
	a.trace.Log("tool.start", map[string]any{"name": name, "target": target})
	var out string
	var err error
	switch {
	case a.toolRunner != nil:
		out, err = a.toolRunner(ctx, name, args)
	case name == "bash":
		out, err = a.runBash(ctx, args, send)
	default:
		out, err = runTool(ctx, a.root, name, args, a.planMode)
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
	a.trace.Log("tool.end", toolEntry)
	sendTool(send, toolEndMsg{name: name, target: target, err: err, outputChars: len(out)})
	return truncate(out)
}

func (a *Agent) effectiveMaxTurns() int {
	if a.maxTurns > 0 {
		return a.maxTurns
	}
	return 25
}

// Run loops model -> tools -> model until the model stops asking for tools.
func (a *Agent) Run(ctx context.Context, prompt string, planMode bool) {
	a.planMode = planMode
	a.history = append(a.history, Message{Role: "user", Content: prompt})
	a.trace.Log("run.start", map[string]any{
		"provider": a.provider, "model": a.model, "plan_mode": planMode,
		"session_id": a.sessionID, "history_messages": len(a.history),
	})
	maxTurns := a.effectiveMaxTurns()
	for turn := 1; turn <= maxTurns; turn++ { // hard cap on turns
		if err := a.checkBudget(); err != nil {
			a.trace.Log("budget.exceeded", map[string]any{
				"turn": turn, "error": err.Error(),
				"tokens": a.sessionTotalTokens(), "cost_usd": a.sessionCostEstimate().Total,
				"token_budget": a.tokenBudget, "cost_budget": a.costBudget,
			})
			a.trace.Log("run.end", map[string]any{"turn": turn, "error": err.Error()})
			a.send(doneMsg{err})
			return
		}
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
		if err := a.checkBudget(); err != nil {
			for _, tc := range msg.ToolCalls {
				a.history = append(a.history, Message{
					Role: "tool", ToolCallID: tc.ID, Content: "not executed: " + err.Error(),
				})
			}
			a.saveProgress()
			a.trace.Log("budget.exceeded", map[string]any{
				"turn": turn, "error": err.Error(),
				"tokens": a.sessionTotalTokens(), "cost_usd": a.sessionCostEstimate().Total,
				"token_budget": a.tokenBudget, "cost_budget": a.costBudget,
			})
			a.trace.Log("run.end", map[string]any{"turn": turn, "error": err.Error()})
			a.send(doneMsg{err})
			return
		}
		if len(msg.ToolCalls) == 0 {
			a.saveProgress()
			if a.hasSteering() {
				continue
			}
			a.trace.Log("run.end", map[string]any{"turn": turn})
			a.send(doneMsg{})
			return
		}
		if a.shouldCreateCheckpoint(msg.ToolCalls) {
			a.createTurnCheckpoint(turn)
		}
		results := a.callBatch(ctx, msg.ToolCalls)
		for i, tc := range msg.ToolCalls {
			a.history = append(a.history, Message{Role: "tool", ToolCallID: tc.ID, Content: results[i]})
		}
		// Prune history if we're at 70% of context limit
		a.pruneHistory()
		a.saveProgress()
	}
	err := fmt.Errorf("stopped after %d turns", maxTurns)
	a.trace.Log("run.end", map[string]any{"turn": maxTurns, "error": err.Error()})
	a.send(doneMsg{err})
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
