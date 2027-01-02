package domain

import (
	"math"
	"strings"
	"testing"
)

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestEstimateCostWithCachePricing(t *testing.T) {
	pricing := ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10}
	est := pricing.EstimateCost(1_000_000, 200_000, 100_000, 500_000)
	if est.InputTokens != 700_000 || est.CachedTokens != 200_000 || est.CacheWriteTokens != 100_000 || est.OutputTokens != 500_000 {
		t.Errorf("token breakdown = %+v", est)
	}
	if !approxEqual(est.InputCost, 5.6) || !approxEqual(est.CachedCost, 0.08) ||
		!approxEqual(est.CacheWriteCost, 1.0) || !approxEqual(est.OutputCost, 20.0) {
		t.Errorf("cost breakdown = %+v", est)
	}
	if !approxEqual(est.Total, 26.68) {
		t.Errorf("total = %v, want 26.68", est.Total)
	}

	// Unset cache prices fall back to the regular input price.
	fallback := ModelPricing{Input: 6}.EstimateCost(1_000_000, 500_000, 100_000, 0)
	if !approxEqual(fallback.CachedCost, 3.0) || !approxEqual(fallback.CacheWriteCost, 0.6) || !approxEqual(fallback.Total, 6.0) {
		t.Errorf("fallback pricing = %+v", fallback)
	}

	// Negative and oversized cache counts are clamped safely.
	clamped := pricing.EstimateCost(-10, 50, 0, -5)
	if clamped.Total != 0 || clamped.InputTokens != 0 {
		t.Errorf("clamped estimate = %+v", clamped)
	}
	over := ModelPricing{Input: 1_000_000}.EstimateCost(10, 20, 20, 0)
	if over.CachedTokens != 10 || over.InputTokens != 0 || over.CacheWriteTokens != 0 || !approxEqual(over.Total, 10) {
		t.Errorf("oversized cache estimate = %+v", over)
	}
}

func TestBudgetCapsCheckErrors(t *testing.T) {
	if !(BudgetCaps{TokenBudget: 10}).Enabled() || (BudgetCaps{}).Enabled() {
		t.Error("Enabled returned wrong value")
	}
	if err := (BudgetCaps{TokenBudget: 100}).Check(100, 0); err != nil {
		t.Errorf("exact token budget should pass: %v", err)
	}
	err := (BudgetCaps{TokenBudget: 100}).Check(101, 0)
	if err == nil || !strings.Contains(err.Error(), "token budget") || !strings.Contains(err.Error(), "101") {
		t.Errorf("token budget err = %v", err)
	}
	err = (BudgetCaps{CostBudget: 0.01}).Check(0, 0.02)
	if err == nil || !strings.Contains(err.Error(), "cost budget") || !strings.Contains(err.Error(), "$0.0200") {
		t.Errorf("cost budget err = %v", err)
	}
	if err := (BudgetCaps{CostBudget: 0.01}).Check(0, 0.01); err != nil {
		t.Errorf("exact cost budget should pass: %v", err)
	}
}
