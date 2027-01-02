package store

import (
	"strings"
	"testing"
	"time"

	"github.com/josuebrunel/jokod/internal/domain"
)

func TestResolveBashTimeoutSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	t.Setenv("OPENAI_API_KEY", "sk-bash")

	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.BashTimeout != domain.DefaultBashTimeout {
		t.Errorf("default bash timeout = %v, want %v", rc.BashTimeout, domain.DefaultBashTimeout)
	}

	t.Setenv("JOKOD_BASH_TIMEOUT", "45s")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig env: %v", err)
	}
	if rc.BashTimeout != 45*time.Second {
		t.Errorf("env bash timeout = %v, want 45s", rc.BashTimeout)
	}

	store.cfgMu.Lock()
	store.cfg.BashTimeout = "30s"
	store.cfgMu.Unlock()
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig config: %v", err)
	}
	if rc.BashTimeout != 30*time.Second {
		t.Errorf("config bash timeout = %v, want 30s", rc.BashTimeout)
	}

	rc, err = store.ResolveConfigWithOverrides(domain.RuntimeOverrides{BashTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("ResolveConfig override: %v", err)
	}
	if rc.BashTimeout != 10*time.Second {
		t.Errorf("override bash timeout = %v, want 10s", rc.BashTimeout)
	}

	if _, err := store.ResolveConfigWithOverrides(domain.RuntimeOverrides{BashTimeout: -time.Second}); err == nil {
		t.Error("negative bash override should fail")
	}
	t.Setenv("JOKOD_BASH_TIMEOUT", "nope")
	store.cfgMu.Lock()
	store.cfg.BashTimeout = ""
	store.cfgMu.Unlock()
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "bash_timeout") {
		t.Errorf("invalid env timeout error = %v", err)
	}
	t.Setenv("JOKOD_BASH_TIMEOUT", "0s")
	if _, err := store.ResolveConfig(); err == nil {
		t.Error("zero env bash timeout should fail")
	}
}
