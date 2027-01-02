package main

import (
	"fmt"
	"math"
	"strings"
)

const (
	pricePerMillionTokens = 1_000_000.0
	defaultContextLimit   = 128_000
)

// ModelPricing stores catalog prices in USD per million tokens.
type ModelPricing struct {
	Input      float64
	Output     float64
	CacheRead  float64
	CacheWrite float64
}

// ModelSpec is the catalog metadata for one provider/model pair.
type ModelSpec struct {
	Provider     string
	ID           string
	Name         string
	ContextLimit int
	OutputLimit  int
	Pricing      ModelPricing
}

// CostEstimate breaks down the estimated USD cost for a token usage sample.
type CostEstimate struct {
	InputTokens      int
	CachedTokens     int
	CacheWriteTokens int
	OutputTokens     int
	InputCost        float64
	CachedCost       float64
	CacheWriteCost   float64
	OutputCost       float64
	Total            float64
}

func nonNegativeInt(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func nonNegativeFloat(v float64) float64 {
	if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// EstimateCost estimates turn or session cost from token counts. Cached and
// cache-write tokens are treated as portions of prompt tokens; any price the
// catalog does not provide falls back to the regular input price. Prices are
// USD per million tokens.
func (p ModelPricing) EstimateCost(prompt, cached, cacheWrite, output int) CostEstimate {
	prompt = nonNegativeInt(prompt)
	output = nonNegativeInt(output)
	cached = min(nonNegativeInt(cached), prompt)
	cacheWrite = min(nonNegativeInt(cacheWrite), prompt-cached)
	inputTokens := prompt - cached - cacheWrite

	inputRate := nonNegativeFloat(p.Input)
	outputRate := nonNegativeFloat(p.Output)
	cacheReadRate := nonNegativeFloat(p.CacheRead)
	if cacheReadRate == 0 {
		cacheReadRate = inputRate
	}
	cacheWriteRate := nonNegativeFloat(p.CacheWrite)
	if cacheWriteRate == 0 {
		cacheWriteRate = inputRate
	}

	est := CostEstimate{
		InputTokens:      inputTokens,
		CachedTokens:     cached,
		CacheWriteTokens: cacheWrite,
		OutputTokens:     output,
		InputCost:        float64(inputTokens) * inputRate / pricePerMillionTokens,
		CachedCost:       float64(cached) * cacheReadRate / pricePerMillionTokens,
		CacheWriteCost:   float64(cacheWrite) * cacheWriteRate / pricePerMillionTokens,
		OutputCost:       float64(output) * outputRate / pricePerMillionTokens,
	}
	est.Total = est.InputCost + est.CachedCost + est.CacheWriteCost + est.OutputCost
	return est
}

// BudgetCaps limits token or cost usage for a run/session.
type BudgetCaps struct {
	TokenBudget int
	CostBudget  float64
}

func (b BudgetCaps) Enabled() bool {
	return b.TokenBudget > 0 || b.CostBudget > 0
}

type budgetExceededError struct {
	reason string
}

func (e *budgetExceededError) Error() string { return e.reason }

// Check returns a clear budget error once token or cost usage exceeds a cap.
func (b BudgetCaps) Check(tokens int, cost float64) error {
	if b.TokenBudget > 0 && tokens > b.TokenBudget {
		return &budgetExceededError{reason: fmt.Sprintf(
			"budget exceeded: token usage %d exceeds token budget %d", tokens, b.TokenBudget)}
	}
	if b.CostBudget > 0 && cost > b.CostBudget {
		return &budgetExceededError{reason: fmt.Sprintf(
			"budget exceeded: estimated cost %s exceeds cost budget %s", formatCost(cost), formatCost(b.CostBudget))}
	}
	return nil
}

func budgetCapLabel(caps BudgetCaps) string {
	var parts []string
	if caps.TokenBudget > 0 {
		parts = append(parts, fmt.Sprintf("%s tok", kilo(caps.TokenBudget)))
	}
	if caps.CostBudget > 0 {
		parts = append(parts, formatCost(caps.CostBudget))
	}
	return strings.Join(parts, " / ")
}

func formatCost(usd float64) string {
	if usd == 0 {
		return "$0.0000"
	}
	if math.Abs(usd) < 0.0001 {
		return "$<0.0001"
	}
	if math.Abs(usd) < 1 {
		return fmt.Sprintf("$%.4f", usd)
	}
	return fmt.Sprintf("$%.2f", usd)
}

func formatContextUsage(used, limit int) string {
	if limit <= 0 {
		return kilo(used)
	}
	return fmt.Sprintf("%s/%s", kilo(used), kilo(limit))
}
