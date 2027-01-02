package cli

import (
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
)

func TestParseArgs(t *testing.T) {
	opts, err := parseArgs(nil)
	if err != nil || opts.command != cmdTUI || opts.overrides != (domain.RuntimeOverrides{}) {
		t.Errorf("parseArgs(nil) = %+v, %v", opts, err)
	}

	for _, args := range [][]string{{"init"}, {"--init"}} {
		opts, err = parseArgs(args)
		if err != nil || opts.command != cmdInit {
			t.Errorf("parseArgs(%v) = %+v, %v", args, opts, err)
		}
	}

	opts, err = parseArgs([]string{"sessions", "-n", "5"})
	if err != nil || opts.command != cmdSessions || opts.limit != 5 {
		t.Errorf("parseArgs(sessions) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--sessions"})
	if err != nil || opts.command != cmdSessions {
		t.Errorf("parseArgs(--sessions) = %+v, %v", opts, err)
	}

	opts, err = parseArgs([]string{"models", "google"})
	if err != nil || opts.command != cmdModels || opts.modelsProvider != "google" {
		t.Errorf("parseArgs(models google) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--models"})
	if err != nil || opts.command != cmdModels {
		t.Errorf("parseArgs(--models) = %+v, %v", opts, err)
	}

	opts, err = parseArgs([]string{"sync", "/tmp/catalog.json"})
	if err != nil || opts.command != cmdSync || opts.syncSource != "/tmp/catalog.json" {
		t.Errorf("parseArgs(sync path) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"sync", "--source", "https://example.test/catalog.json"})
	if err != nil || opts.command != cmdSync || opts.syncSource != "https://example.test/catalog.json" {
		t.Errorf("parseArgs(sync --source) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--sync"})
	if err != nil || opts.command != cmdSync {
		t.Errorf("parseArgs(--sync) = %+v, %v", opts, err)
	}

	opts, err = parseArgs([]string{"resume", "sess-1"})
	if err != nil || opts.command != cmdTUI || opts.sessionID != "sess-1" {
		t.Errorf("parseArgs(resume) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--resume", "sess-2"})
	if err != nil || opts.command != cmdTUI || opts.sessionID != "sess-2" {
		t.Errorf("parseArgs(--resume) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"continue"})
	if err != nil || opts.command != cmdTUI || !opts.continueLast {
		t.Errorf("parseArgs(continue) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--continue"})
	if err != nil || opts.command != cmdTUI || !opts.continueLast {
		t.Errorf("parseArgs(--continue) = %+v, %v", opts, err)
	}

	opts, err = parseArgs([]string{"run", "fix", "the", "tests"})
	if err != nil || opts.command != cmdRun || opts.runMessage != "fix the tests" {
		t.Errorf("parseArgs(run) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--run", "hello", "--auto"})
	if err != nil || opts.command != cmdRun || opts.runMessage != "hello" || !opts.autoApprove {
		t.Errorf("parseArgs(--run) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"run", "--session", "sess-3", "--continue", "next"})
	if err == nil {
		t.Errorf("expected continue+session error, got %+v", opts)
	}

	opts, err = parseArgs([]string{
		"--provider", "deepseek",
		"--model", "deepseek-chat",
		"--variant", "high",
		"--base-url", "https://example.test/v1",
	})
	if err != nil {
		t.Fatalf("parseArgs flags: %v", err)
	}
	want := domain.RuntimeOverrides{
		Provider: "deepseek",
		Model:    "deepseek-chat",
		Variant:  "high",
		BaseURL:  "https://example.test/v1",
	}
	if opts.overrides != want {
		t.Errorf("overrides = %+v, want %+v", opts.overrides, want)
	}

	bad := [][]string{
		{"--unknown"},
		{"extra"},
		{"resume"},
		{"run"},
		{"run", "--run", "one", "two"},
		{"sync", "one", "two"},
		{"resume", "one", "--continue"},
		{"sessions", "--run", "hello"},
		{"init", "--sync"},
	}
	for _, args := range bad {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%v) should fail", args)
		}
	}
}
