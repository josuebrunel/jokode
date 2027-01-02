package cli

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestHeadlessSummaryIncludesContextAndCost(t *testing.T) {
	t.Run("plain summary", func(t *testing.T) {
		testutil.SetupHeadlessTest(t)
		fp := testutil.NewFakeProvider(t, testutil.SSEHandler(
			testutil.ContentChunk("ok"),
			testutil.FinishChunk("stop", 10, 2, 5, 15),
			"[DONE]",
		))
		var stdout, stderr bytes.Buffer
		err := runHeadless(cliOptions{
			command:    cmdRun,
			runMessage: "hello",
			overrides:  domain.RuntimeOverrides{BaseURL: fp.Server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err != nil {
			t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
		}
		if got := strings.TrimSpace(stdout.String()); got != "ok" {
			t.Errorf("stdout = %q", got)
		}
		want := "[usage] context 0% (15/1050.0K) · 10 in / 5 out · $0.0003"
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr summary = %q, want substring %q", stderr.String(), want)
		}
	})

	t.Run("json result and usage", func(t *testing.T) {
		testutil.SetupHeadlessTest(t)
		fp := testutil.NewFakeProvider(t, testutil.SSEHandler(
			testutil.ContentChunk("ok"),
			testutil.FinishChunk("stop", 10, 2, 5, 15),
			"[DONE]",
		))
		var stdout, stderr bytes.Buffer
		err := runHeadless(cliOptions{
			command:    cmdRun,
			runMessage: "hello",
			jsonOutput: true,
			overrides:  domain.RuntimeOverrides{BaseURL: fp.Server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err != nil {
			t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
		}
		byType := testutil.EventsByType(testutil.ParseNDJSONEvents(t, stdout.String()))
		start := byType["run_start"][0]
		if start["context_limit"] != float64(1050000) || start["output_limit"] != float64(128000) {
			t.Errorf("run_start limits = %#v", start)
		}
		usage := byType["usage"][0]
		wantCost := 0.0002648
		if !approxEqual(usage["cost_usd"].(float64), wantCost) {
			t.Errorf("usage cost_usd = %v, want %v", usage["cost_usd"], wantCost)
		}
		if usage["context_used"] != float64(15) || usage["context_limit"] != float64(1050000) {
			t.Errorf("usage context = %#v", usage)
		}
		result := byType["result"][0]
		if result["context_used"] != float64(15) || result["context_limit"] != float64(1050000) ||
			result["context_percent"] != float64(0) || result["output_limit"] != float64(128000) {
			t.Errorf("result context fields = %#v", result)
		}
		if !approxEqual(result["cost_usd"].(float64), wantCost) {
			t.Errorf("result cost_usd = %v, want %v", result["cost_usd"], wantCost)
		}
	})
}

func TestHeadlessBudgetStopsRun(t *testing.T) {
	testutil.SetupHeadlessTest(t)
	fp := testutil.NewFakeProvider(t, testutil.SSEHandler(
		testutil.ContentChunk("ok"),
		testutil.FinishChunk("stop", 10, 0, 5, 15),
		"[DONE]",
	))
	var stdout, stderr bytes.Buffer
	err := runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "hello",
		jsonOutput: true,
		overrides:  domain.RuntimeOverrides{BaseURL: fp.Server.URL, TokenBudget: 10},
	}, &stdout, &stderr, strings.NewReader(""))
	if err == nil || !strings.Contains(err.Error(), "budget exceeded") {
		t.Fatalf("err = %v, want budget exceeded", err)
	}
	if exitCodeForError(err) != 1 {
		t.Errorf("exit code = %d, want 1", exitCodeForError(err))
	}
	if requests := fp.Requests(); len(requests) != 1 {
		t.Errorf("requests = %d, want 1", len(requests))
	}
	byType := testutil.EventsByType(testutil.ParseNDJSONEvents(t, stdout.String()))
	if byType["run_start"][0]["token_budget"] != float64(10) {
		t.Errorf("run_start token_budget = %#v", byType["run_start"][0])
	}
	result := byType["result"][0]
	if result["status"] != "error" || !strings.Contains(fmt.Sprint(result["error"]), "budget exceeded") ||
		result["token_budget"] != float64(10) {
		t.Errorf("result = %#v", result)
	}
}

func TestParseLimitBudgetFlags(t *testing.T) {
	opts, err := parseArgs([]string{
		"run", "--context-limit", "64000", "--output-limit", "4096",
		"--token-budget", "5000", "--cost-budget", "0.50", "hello",
	})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	want := domain.RuntimeOverrides{
		ContextLimit: 64000,
		OutputLimit:  4096,
		TokenBudget:  5000,
		CostBudget:   0.50,
	}
	if opts.overrides != want {
		t.Errorf("overrides = %+v, want %+v", opts.overrides, want)
	}
	opts, err = parseArgs([]string{"run", "--context", "32000", "hello"})
	if err != nil || opts.overrides.ContextLimit != 32000 {
		t.Errorf("--context opts = %+v, %v", opts, err)
	}
	for _, args := range [][]string{
		{"run", "--context-limit", "-1", "hello"},
		{"run", "--output-limit", "-1", "hello"},
		{"run", "--token-budget", "-1", "hello"},
		{"run", "--cost-budget", "-0.5", "hello"},
	} {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%v) should fail", args)
		}
	}
	var usage bytes.Buffer
	printUsage(&usage)
	for _, wantFlag := range []string{"--context-limit", "--output-limit", "--token-budget", "--cost-budget"} {
		if !strings.Contains(usage.String(), wantFlag) {
			t.Errorf("usage missing %q", wantFlag)
		}
	}
}
