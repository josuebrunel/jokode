package cli

import (
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	jstore "github.com/josuebrunel/jokod/internal/infra/store"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestCompactionConfigAndFlag(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	t.Setenv("OPENAI_API_KEY", "sk-compact")

	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.CompactionThreshold != domain.DefaultCompactionThreshold || rc.MaxTurns != domain.DefaultMaxTurns {
		t.Errorf("defaults = threshold %d max_turns %d", rc.CompactionThreshold, rc.MaxTurns)
	}

	t.Setenv("JOKOD_COMPACTION_THRESHOLD", "60")
	t.Setenv("JOKOD_MAX_TURNS", "9")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig env: %v", err)
	}
	if rc.CompactionThreshold != 60 || rc.MaxTurns != 9 {
		t.Errorf("env settings = threshold %d max_turns %d, want 60/9", rc.CompactionThreshold, rc.MaxTurns)
	}

	store.UpdateConfig(func(cfg *domain.Config) {
		cfg.CompactionThreshold = 55
		cfg.MaxTurns = 7
	})
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig config: %v", err)
	}
	if rc.CompactionThreshold != 55 || rc.MaxTurns != 7 {
		t.Errorf("config settings = threshold %d max_turns %d, want 55/7", rc.CompactionThreshold, rc.MaxTurns)
	}
	rc, err = store.ResolveConfigWithOverrides(domain.RuntimeOverrides{CompactionThreshold: 40})
	if err != nil || rc.CompactionThreshold != 40 {
		t.Errorf("threshold override = %+v, %v", rc, err)
	}

	dir := t.TempDir()
	t.Chdir(dir)
	agent, root, _, err := prepareRuntime(store, domain.RuntimeOverrides{})
	if err != nil {
		t.Fatalf("prepareRuntime: %v", err)
	}
	defer root.Close()
	if agent.CompactionThreshold != 55 || agent.EffectiveMaxTurns() != 7 {
		t.Errorf("agent compaction=%d maxTurns=%d, want 55/7", agent.CompactionThreshold, agent.EffectiveMaxTurns())
	}

	opts, err := parseArgs([]string{"run", "--compact-threshold", "50", "--max-turns", "3", "hi"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if opts.overrides.CompactionThreshold != 50 || opts.maxTurns != 3 {
		t.Errorf("parsed flags = %+v", opts)
	}
	if _, err := parseArgs([]string{"run", "--compact-threshold", "101", "hi"}); err == nil {
		t.Error("compact-threshold > 100 should fail")
	}
	if _, err := parseArgs([]string{"run", "--compact-threshold", "-1", "hi"}); err == nil {
		t.Error("negative compact-threshold should fail")
	}
	var usage strings.Builder
	printUsage(&usage)
	for _, want := range []string{"--compact-threshold", "--max-turns <n>"} {
		if !strings.Contains(usage.String(), want) {
			t.Errorf("usage missing %q", want)
		}
	}

	store.UpdateConfig(func(cfg *domain.Config) {
		cfg.CompactionThreshold = 101
	})
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "compaction_threshold") {
		t.Errorf("invalid threshold err = %v", err)
	}
	store.UpdateConfig(func(cfg *domain.Config) {
		cfg.CompactionThreshold = 70
		cfg.MaxTurns = -1
	})
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "max_turns") {
		t.Errorf("invalid max_turns err = %v", err)
	}
	store.UpdateConfig(func(cfg *domain.Config) {
		cfg.MaxTurns = 0
		cfg.CompactionThreshold = 0
	})
	t.Setenv("JOKOD_COMPACTION_THRESHOLD", "bogus")
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "JOKOD_COMPACTION_THRESHOLD") {
		t.Errorf("invalid env threshold err = %v", err)
	}
	t.Setenv("JOKOD_COMPACTION_THRESHOLD", "")
	t.Setenv("JOKOD_MAX_TURNS", "0")
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "JOKOD_MAX_TURNS") {
		t.Errorf("invalid env max_turns err = %v", err)
	}
}
