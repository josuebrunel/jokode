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
	"strings"
	"time"

	"github.com/josuebrunel/jokod/internal/reasoning"
)

const (
	defaultCompactionThreshold = 70
	toolDefinitionOverhead     = 2000
	compactionSummaryMaxChars  = 2400
	compactionTranscriptMax    = 12000
	compactionSummaryLineMax   = 90
	compactionFallbackMaxChars = 1600
)

type CompactionResult struct {
	Compacted          bool
	Reason             string
	BeforeTokens       int
	AfterTokens        int
	ThresholdTokens    int
	ThresholdPercent   int
	SummarizedMessages int
	KeptMessages       int
	Source             string // "model" or "fallback"
}

func (r CompactionResult) Message() string {
	if r.Compacted {
		return fmt.Sprintf("History compacted: %d -> %d tokens (%d messages summarized, %d kept, %s summary)",
			r.BeforeTokens, r.AfterTokens, r.SummarizedMessages, r.KeptMessages, r.Source)
	}
	reason := r.Reason
	if reason == "" {
		reason = "nothing changed"
	}
	return fmt.Sprintf("Nothing to compact: %s (%d tokens, threshold %d)", reason, r.BeforeTokens, r.ThresholdTokens)
}

type compactionMsg struct {
	result CompactionResult
}

type historyUnit struct {
	start, end int
}

func (a *Agent) compactionThresholdPercent() int {
	if a != nil && a.compactionThreshold > 0 && a.compactionThreshold <= 100 {
		return a.compactionThreshold
	}
	return defaultCompactionThreshold
}

// buildHistoryUnits groups messages so assistant tool calls stay attached to
// every following tool result. Compaction only ever cuts between units, so a
// tool result can never be orphaned from its assistant call.
func buildHistoryUnits(history []Message, start int) []historyUnit {
	var units []historyUnit
	for i := start; i < len(history); {
		switch history[i].Role {
		case "assistant":
			j := i + 1
			for j < len(history) && history[j].Role == "tool" {
				j++
			}
			units = append(units, historyUnit{start: i, end: j})
			i = j
		case "tool":
			j := i + 1
			for j < len(history) && history[j].Role == "tool" {
				j++
			}
			if len(units) > 0 {
				// Attach malformed/orphan tool messages to the previous unit.
				units[len(units)-1].end = j
			} else {
				units = append(units, historyUnit{start: i, end: j})
			}
			i = j
		default:
			units = append(units, historyUnit{start: i, end: i + 1})
			i++
		}
	}
	return units
}

func flattenHistoryUnits(history []Message, units []historyUnit) []Message {
	total := 0
	for _, unit := range units {
		total += unit.end - unit.start
	}
	out := make([]Message, 0, total)
	for _, unit := range units {
		out = append(out, history[unit.start:unit.end]...)
	}
	return out
}

// pruneHistory is kept as a compatibility wrapper for callers that only want
// the side effect.
func (a *Agent) pruneHistory() {
	_ = a.compactHistory(context.Background())
}

// compactHistory compacts older history when context usage passes the
// configured threshold. It prefers a model-generated summary and falls back to
// a deterministic local summary when the provider is unavailable or fails.
func (a *Agent) compactHistory(ctx context.Context) CompactionResult {
	res := CompactionResult{ThresholdPercent: a.compactionThresholdPercent()}
	if a == nil || a.contextLimit <= 0 {
		res.Reason = "no context limit configured"
		return res
	}
	if ctx == nil {
		ctx = context.Background()
	}
	res.BeforeTokens = a.contextTokens()
	res.ThresholdTokens = a.contextLimit * res.ThresholdPercent / 100
	if res.BeforeTokens <= res.ThresholdTokens {
		res.AfterTokens = res.BeforeTokens
		res.Reason = "context below threshold"
		return res
	}
	a.trace.Log("compaction.start", map[string]any{
		"tokens": res.BeforeTokens, "threshold": res.ThresholdTokens, "percent": res.ThresholdPercent,
	})

	systemPrefix := 0
	for systemPrefix < len(a.history) && a.history[systemPrefix].Role == "system" {
		systemPrefix++
	}
	units := buildHistoryUnits(a.history, systemPrefix)
	if len(units) < 2 {
		res.AfterTokens = res.BeforeTokens
		res.Reason = "not enough history to compact"
		return res
	}

	// Keep the last user turn (all its assistant/tool steps) intact when there
	// is older history before it. Otherwise keep the most recent two units.
	lastUser := -1
	for i := len(units) - 1; i >= 0; i-- {
		if a.history[units[i].start].Role == "user" {
			lastUser = i
			break
		}
	}
	var headUnits, oldUnits, tailUnits []historyUnit
	if lastUser > 0 {
		oldUnits = units[:lastUser]
		tailUnits = units[lastUser:]
	} else if len(units) >= 4 {
		// A single long user turn: keep the prompt and the most recent steps.
		headUnits = units[:1]
		oldUnits = units[1 : len(units)-2]
		tailUnits = units[len(units)-2:]
	} else {
		keepStart := len(units) - 2
		if keepStart < 1 {
			keepStart = 1
		}
		oldUnits = units[:keepStart]
		tailUnits = units[keepStart:]
	}
	// Never start the kept tail with an orphan tool group.
	for len(oldUnits) > 0 && len(tailUnits) > 0 && a.history[tailUnits[0].start].Role == "tool" {
		oldUnits = oldUnits[:len(oldUnits)-1]
		tailUnits = append([]historyUnit{units[len(oldUnits)]}, tailUnits...)
	}
	if len(oldUnits) == 0 {
		res.AfterTokens = res.BeforeTokens
		res.Reason = "no older messages to summarize"
		return res
	}

	headMessages := flattenHistoryUnits(a.history, headUnits)
	oldMessages := flattenHistoryUnits(a.history, oldUnits)
	tailMessages := flattenHistoryUnits(a.history, tailUnits)
	fallbackText := fallbackCompactionSummary(oldMessages)
	build := func(summaryText string) []Message {
		newHistory := make([]Message, 0, systemPrefix+len(headMessages)+1+len(tailMessages))
		newHistory = append(newHistory, a.history[:systemPrefix]...)
		newHistory = append(newHistory, headMessages...)
		newHistory = append(newHistory, Message{
			Role:    "user",
			Content: "[Summary of earlier conversation: " + summaryText + "]",
		})
		newHistory = append(newHistory, tailMessages...)
		return newHistory
	}

	currentEstimate := a.estimateHistoryTokens()
	fallbackHistory := build(fallbackText)
	fallbackTokens := estimateMessagesTokens(fallbackHistory)
	if fallbackTokens >= currentEstimate {
		res.AfterTokens = res.BeforeTokens
		res.Reason = "summary would not reduce history"
		a.trace.Log("compaction.noop", map[string]any{
			"tokens": res.BeforeTokens, "candidate_tokens": fallbackTokens, "threshold": res.ThresholdTokens,
		})
		return res
	}

	source := "fallback"
	chosenHistory := fallbackHistory
	chosenTokens := fallbackTokens
	if strings.TrimSpace(a.baseURL) != "" {
		modelSummary, err := a.modelCompactionSummary(ctx, compactionTranscript(oldMessages))
		if err != nil {
			a.trace.Log("compaction.summary.failed", map[string]any{"error": err.Error(), "fallback": true})
		} else if strings.TrimSpace(modelSummary) != "" {
			candidate := build(modelSummary)
			candidateTokens := estimateMessagesTokens(candidate)
			if candidateTokens < currentEstimate {
				source = "model"
				chosenHistory = candidate
				chosenTokens = candidateTokens
			} else {
				a.trace.Log("compaction.summary.failed", map[string]any{
					"error": "model summary did not reduce history", "fallback": true,
				})
			}
		}
	}

	a.history = chosenHistory
	res.AfterTokens = chosenTokens
	if currentEstimate > 0 && res.BeforeTokens != currentEstimate {
		res.AfterTokens = res.BeforeTokens * chosenTokens / currentEstimate
		if res.AfterTokens >= res.BeforeTokens {
			res.AfterTokens = res.BeforeTokens - 1
		}
		if res.AfterTokens < 0 {
			res.AfterTokens = 0
		}
	}
	res.Compacted = true
	res.Source = source
	res.SummarizedMessages = len(oldMessages)
	res.KeptMessages = len(headMessages) + len(tailMessages)
	// Keep context reporting consistent with the new history until the next
	// provider request reports exact usage.
	if res.AfterTokens > 0 {
		a.lastContextTokens = res.AfterTokens
		a.contextBaselineEstimate = chosenTokens
	} else {
		a.lastContextTokens = 0
		a.contextBaselineEstimate = 0
	}
	a.trace.Log("compaction.summarize", map[string]any{
		"source": source, "summarized_messages": res.SummarizedMessages,
		"kept_messages": res.KeptMessages, "tokens_before": res.BeforeTokens,
		"tokens_after": res.AfterTokens, "threshold": res.ThresholdTokens,
	})
	return res
}

func fallbackCompactionSummary(messages []Message) string {
	var b strings.Builder
	for _, msg := range messages {
		var line string
		switch msg.Role {
		case "user":
			line = "U: " + compactWhitespace(msg.Content)
		case "assistant":
			if len(msg.ToolCalls) > 0 {
				names := make([]string, 0, len(msg.ToolCalls))
				for _, tc := range msg.ToolCalls {
					names = append(names, tc.Function.Name)
				}
				line = "A tools: " + strings.Join(names, ", ")
				if text := compactWhitespace(msg.Content); text != "" {
					line += " (" + text + ")"
				}
			} else {
				line = "A: " + compactWhitespace(msg.Content)
			}
		case "tool":
			line = "T: " + compactWhitespace(msg.Content)
		case "system":
			line = "S: " + compactWhitespace(msg.Content)
		}
		line = truncateSummaryText(strings.TrimSpace(line), compactionSummaryLineMax)
		if line == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString(" ")
		}
		if b.Len()+len(line) > compactionFallbackMaxChars {
			b.WriteString("[older details omitted]")
			break
		}
		b.WriteString(line)
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		return "Earlier conversation omitted."
	}
	return text
}

func compactionTranscript(messages []Message) string {
	var b strings.Builder
	for _, msg := range messages {
		label := strings.ToUpper(msg.Role)
		content := strings.TrimSpace(msg.Content)
		if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
			var calls []string
			for _, tc := range msg.ToolCalls {
				calls = append(calls, tc.Function.Name+"("+tc.Function.Arguments+")")
			}
			if content != "" {
				content += "\n"
			}
			content += "Tool calls: " + strings.Join(calls, "; ")
		}
		if msg.Role == "tool" && msg.ToolCallID != "" {
			label += " [" + msg.ToolCallID + "]"
		}
		line := label + ": " + truncateSummaryText(content, 1200)
		if b.Len()+len(line) > compactionTranscriptMax {
			b.WriteString("\n[earlier transcript truncated]")
			break
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

func compactWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateSummaryText(s string, max int) string {
	r := []rune(s)
	if max <= 0 || len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

// modelCompactionSummary asks the active provider for a concise summary of
// older messages. It uses a separate streaming request so normal chat state,
// usage accounting and tool definitions stay untouched.
func (a *Agent) modelCompactionSummary(ctx context.Context, transcript string) (string, error) {
	if strings.TrimSpace(a.baseURL) == "" {
		return "", errors.New("provider is not configured")
	}
	maxTokens := 512
	if a.outputLimit > 0 && a.outputLimit < maxTokens {
		maxTokens = a.outputLimit
	}
	payload := map[string]any{
		"model": a.model,
		"messages": []Message{
			{Role: "system", Content: "Summarize the earlier conversation for a coding agent. Preserve user goals, decisions, file paths, commands, errors, and open tasks. Be concise and factual."},
			{Role: "user", Content: transcript},
		},
		"stream":     true,
		"max_tokens": maxTokens,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if a.requestTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.requestTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if a.key != "" {
		req.Header.Set("Authorization", "Bearer "+a.key)
	}
	started := time.Now()
	a.trace.Log("compaction.summary.start", map[string]any{
		"provider": a.provider, "model": a.model, "messages": len(transcript),
	})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		return "", fmt.Errorf("summary request failed: %s: %s", res.Status, strings.TrimSpace(string(b)))
	}
	var out strings.Builder
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return "", fmt.Errorf("bad summary chunk: %w", err)
		}
		if chunk.Error != nil {
			return "", errors.New(chunk.Error.Message)
		}
		if len(chunk.Choices) > 0 {
			out.WriteString(chunk.Choices[0].Delta.Content)
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	text := strings.TrimSpace(out.String())
	if text == "" {
		return "", errors.New("summary response was empty")
	}
	text = truncateSummaryText(text, compactionSummaryMaxChars)
	a.trace.Log("compaction.summary.end", map[string]any{
		"duration_ms": time.Since(started).Milliseconds(), "chars": len(text),
	})
	return text, nil
}

// estimateTextTokens is a conservative token estimator: ASCII text is counted
// at three characters per token and non-ASCII runes at two tokens each.
func estimateTextTokens(s string) int {
	if s == "" {
		return 0
	}
	tokens, ascii := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
			if ascii >= 3 {
				tokens++
				ascii = 0
			}
			continue
		}
		if ascii > 0 {
			tokens++
			ascii = 0
		}
		tokens += 2
	}
	if ascii > 0 {
		tokens++
	}
	return tokens
}

func estimateMessageTokens(msg Message) int {
	total := 4 // role and message framing overhead
	content := msg.Content
	if msg.Role == "assistant" {
		content = reasoning.StripThoughts(content)
	}
	total += estimateTextTokens(content)
	for _, tc := range msg.ToolCalls {
		total += 4 + estimateTextTokens(tc.Function.Name) + estimateTextTokens(tc.Function.Arguments)
	}
	return total
}

func estimateMessagesTokens(messages []Message) int {
	total := toolDefinitionOverhead
	for _, msg := range messages {
		total += estimateMessageTokens(msg)
	}
	return total
}

func (a *Agent) estimateHistoryTokens() int {
	return estimateMessagesTokens(a.history)
}
