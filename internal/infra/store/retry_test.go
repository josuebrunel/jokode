package store

import (
	"strings"
	"testing"
	"time"

	"github.com/josuebrunel/jokod/internal/domain"
)

func TestResolveRetryAndTimeoutSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.RequestTimeout != domain.DefaultRequestTimeout || rc.TurnTimeout != domain.DefaultTurnTimeout || rc.MaxRetries != domain.DefaultMaxRetries {
		t.Errorf("defaults = request %v turn %v retries %d", rc.RequestTimeout, rc.TurnTimeout, rc.MaxRetries)
	}

	store.cfgMu.Lock()
	store.cfg.RequestTimeout = "750ms"
	store.cfg.TurnTimeout = "3s"
	maxRetries := 1
	store.cfg.MaxRetries = &maxRetries
	store.cfgMu.Unlock()
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig config: %v", err)
	}
	if rc.RequestTimeout != 750*time.Millisecond || rc.TurnTimeout != 3*time.Second || rc.MaxRetries != 1 {
		t.Errorf("config settings = request %v turn %v retries %d", rc.RequestTimeout, rc.TurnTimeout, rc.MaxRetries)
	}

	// Env vars are fallbacks when config values are absent.
	store.cfgMu.Lock()
	store.cfg.RequestTimeout = ""
	store.cfg.TurnTimeout = ""
	store.cfg.MaxRetries = nil
	store.cfgMu.Unlock()
	t.Setenv("JOKOD_REQUEST_TIMEOUT", "150ms")
	t.Setenv("JOKOD_TURN_TIMEOUT", "2s")
	t.Setenv("JOKOD_MAX_RETRIES", "0")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig env: %v", err)
	}
	if rc.RequestTimeout != 150*time.Millisecond || rc.TurnTimeout != 2*time.Second || rc.MaxRetries != 0 {
		t.Errorf("env settings = request %v turn %v retries %d", rc.RequestTimeout, rc.TurnTimeout, rc.MaxRetries)
	}

	t.Setenv("JOKOD_REQUEST_TIMEOUT", "nope")
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "invalid request_timeout") {
		t.Errorf("invalid request timeout error = %v", err)
	}
	t.Setenv("JOKOD_REQUEST_TIMEOUT", "")
	t.Setenv("JOKOD_MAX_RETRIES", "-1")
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "invalid JOKOD_MAX_RETRIES") {
		t.Errorf("invalid max retries error = %v", err)
	}
}
