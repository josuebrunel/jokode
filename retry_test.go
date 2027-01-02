package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

const retrySuccessSSE = "data: {\"choices\":[{\"finish_reason\":\"stop\",\"delta\":{\"content\":\"hello\"}}],\"usage\":{\"total_tokens\":15,\"prompt_tokens\":10,\"completion_tokens\":5,\"prompt_tokens_details\":{\"cached_tokens\":2}}}\n\ndata: [DONE]\n\n"

func traceBufferLogger(t *testing.T, buf *bytes.Buffer) *Agent {
	t.Helper()
	logger, closeLog, _, err := openTraceLogger("headless", cliOptions{debug: true}, nil, buf, "sk-retry-secret")
	if err != nil {
		t.Fatalf("openTraceLogger: %v", err)
	}
	t.Cleanup(closeLog)
	return &Agent{trace: logger}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		header string
		want   time.Duration
		ok     bool
	}{
		{"", 0, false},
		{"0", 0, true},
		{"2", 2 * time.Second, true},
		{"-5", 0, true},
		{now.Add(3 * time.Second).Format(http.TimeFormat), 3 * time.Second, true},
		{now.Add(-3 * time.Second).Format(http.TimeFormat), 0, true},
		{"not-a-date", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseRetryAfter(tc.header, now)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseRetryAfter(%q) = %v, %v; want %v, %v", tc.header, got, ok, tc.want, tc.ok)
		}
	}
}

func TestRetryDelayUsesBackoffJitterAndRetryAfter(t *testing.T) {
	a := &Agent{retryBase: 10 * time.Millisecond}
	if got := a.retryDelay(1, 5*time.Second, true); got != 5*time.Second {
		t.Errorf("retryAfter delay = %v, want 5s", got)
	}
	if got := a.retryDelay(1, 0, true); got != 0 {
		t.Errorf("zero retryAfter delay = %v, want 0", got)
	}
	d1 := a.retryDelay(1, 0, false)
	if d1 < 10*time.Millisecond || d1 > 15*time.Millisecond {
		t.Errorf("attempt 1 delay = %v, want 10-15ms", d1)
	}
	d2 := a.retryDelay(2, 0, false)
	if d2 < 20*time.Millisecond || d2 > 30*time.Millisecond {
		t.Errorf("attempt 2 delay = %v, want 20-30ms", d2)
	}
}

func TestStreamRetriesTransientStatusAndHonorsRetryAfter(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n := attempts.Add(1); n {
		case 1:
			w.Header().Set("Retry-After", "0")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		case 2:
			w.Header().Set("Retry-After", "0")
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, retrySuccessSSE)
		}
	}))
	defer server.Close()

	var logBuf bytes.Buffer
	base := traceBufferLogger(t, &logBuf)
	agent := &Agent{
		provider:    "openai",
		baseURL:     server.URL,
		key:         "sk-retry-secret",
		model:       "test-model",
		trace:       base.trace,
		send:        func(tea.Msg) {},
		history:     []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		maxRetries:  3,
		retryBase:   time.Hour, // ignored because Retry-After: 0 is honored
		turnTimeout: 2 * time.Second,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	msg, err := agent.stream(ctx)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if msg.Content != "hello" {
		t.Errorf("content = %q, want hello", msg.Content)
	}
	if got := attempts.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
	if agent.sessionPromptTokens != 10 || agent.sessionCachedTokens != 2 || agent.sessionOutputTokens != 5 {
		t.Errorf("usage = %d/%d/%d, want 10/2/5", agent.sessionPromptTokens, agent.sessionCachedTokens, agent.sessionOutputTokens)
	}
	entries := traceEntries(t, logBuf.String())
	retries := 0
	for _, entry := range entries {
		if entry["event"] == "request.retry" {
			retries++
		}
	}
	if retries != 2 {
		t.Errorf("request.retry events = %d, want 2\n%s", retries, logBuf.String())
	}
	end := findTraceEvent(entries, "request.end")
	if end == nil || end["attempt"] != float64(3) || end["prompt_tokens"] != float64(10) {
		t.Errorf("request.end = %#v", end)
	}
}

func TestStreamRetriesNetworkError(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := attempts.Add(1); n == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("response writer does not support hijacking")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			conn.Close()
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, retrySuccessSSE)
	}))
	defer server.Close()

	agent := &Agent{
		provider:    "openai",
		baseURL:     server.URL,
		key:         "test",
		model:       "test-model",
		send:        func(tea.Msg) {},
		history:     []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		maxRetries:  2,
		retryBase:   time.Millisecond,
		turnTimeout: 2 * time.Second,
	}
	msg, err := agent.stream(context.Background())
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if msg.Content != "hello" || attempts.Load() != 2 {
		t.Errorf("content = %q attempts = %d, want hello/2", msg.Content, attempts.Load())
	}
}

func TestStreamRetriesEarlyEOFBeforeOutput(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := attempts.Add(1); n == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{}}]}\n\n")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, retrySuccessSSE)
	}))
	defer server.Close()

	agent := &Agent{
		provider:    "openai",
		baseURL:     server.URL,
		key:         "test",
		model:       "test-model",
		send:        func(tea.Msg) {},
		history:     []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		maxRetries:  2,
		retryBase:   time.Millisecond,
		turnTimeout: 2 * time.Second,
	}
	msg, err := agent.stream(context.Background())
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if msg.Content != "hello" || attempts.Load() != 2 {
		t.Errorf("content = %q attempts = %d, want hello/2", msg.Content, attempts.Load())
	}
}

func TestStreamDoesNotRetryAfterPartialOutput(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
	}))
	defer server.Close()

	var logBuf bytes.Buffer
	base := traceBufferLogger(t, &logBuf)
	agent := &Agent{
		provider:    "openai",
		baseURL:     server.URL,
		key:         "test",
		model:       "test-model",
		trace:       base.trace,
		send:        func(tea.Msg) {},
		history:     []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		maxRetries:  3,
		retryBase:   time.Millisecond,
		turnTimeout: 2 * time.Second,
	}
	msg, err := agent.stream(context.Background())
	if err == nil || !strings.Contains(err.Error(), "stream ended early") {
		t.Fatalf("stream error = %v, want stream ended early", err)
	}
	if attempts.Load() != 1 {
		t.Errorf("attempts = %d, want 1 after partial output", attempts.Load())
	}
	if msg.Content != "partial" {
		t.Errorf("partial content = %q, want partial", msg.Content)
	}
	if agent.sessionPromptTokens != 0 || agent.sessionOutputTokens != 0 {
		t.Errorf("partial failed attempt should not account usage: %d/%d", agent.sessionPromptTokens, agent.sessionOutputTokens)
	}
	if entries := traceEntries(t, logBuf.String()); findTraceEvent(entries, "request.retry") != nil {
		t.Errorf("unexpected retry after partial output:\n%s", logBuf.String())
	}
}

func TestStreamDoesNotRetryNonRetryable4xx(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "bad key", http.StatusUnauthorized)
	}))
	defer server.Close()

	var logBuf bytes.Buffer
	base := traceBufferLogger(t, &logBuf)
	agent := &Agent{
		provider:    "openai",
		baseURL:     server.URL,
		key:         "test",
		model:       "test-model",
		trace:       base.trace,
		send:        func(tea.Msg) {},
		history:     []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		maxRetries:  3,
		retryBase:   time.Millisecond,
		turnTimeout: 2 * time.Second,
	}
	_, err := agent.stream(context.Background())
	if err == nil {
		t.Fatal("expected 401 error")
	}
	for _, want := range []string{"401 Unauthorized", "bad key", "check the API key", "after 1 attempt"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want %q", err, want)
		}
	}
	if attempts.Load() != 1 {
		t.Errorf("attempts = %d, want 1 for non-retryable 4xx", attempts.Load())
	}
	if entries := traceEntries(t, logBuf.String()); findTraceEvent(entries, "request.retry") != nil {
		t.Errorf("unexpected retry for 4xx:\n%s", logBuf.String())
	}
}

func TestStreamTimeoutSurfacesActionableError(t *testing.T) {
	var attempts atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	agent := &Agent{
		provider:       "openai",
		baseURL:        server.URL,
		key:            "test",
		model:          "test-model",
		send:           func(tea.Msg) {},
		history:        []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		requestTimeout: 40 * time.Millisecond,
		maxRetries:     0,
		turnTimeout:    2 * time.Second,
	}
	start := time.Now()
	_, err := agent.stream(context.Background())
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "timed out after 40ms") {
		t.Errorf("error = %q, want timeout message", err)
	}
	if time.Since(start) > time.Second {
		t.Errorf("timeout took too long: %v", time.Since(start))
	}
	if attempts.Load() != 1 {
		t.Errorf("attempts = %d, want 1", attempts.Load())
	}
}

func TestStreamRetriesTimeoutThenSucceeds(t *testing.T) {
	var attempts atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, retrySuccessSSE)
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	agent := &Agent{
		provider:       "openai",
		baseURL:        server.URL,
		key:            "test",
		model:          "test-model",
		send:           func(tea.Msg) {},
		history:        []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		requestTimeout: 40 * time.Millisecond,
		maxRetries:     1,
		retryBase:      time.Millisecond,
		turnTimeout:    2 * time.Second,
	}
	msg, err := agent.stream(context.Background())
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if msg.Content != "hello" || attempts.Load() != 2 {
		t.Errorf("content = %q attempts = %d, want hello/2", msg.Content, attempts.Load())
	}
}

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
	if rc.RequestTimeout != defaultRequestTimeout || rc.TurnTimeout != defaultTurnTimeout || rc.MaxRetries != defaultMaxRetries {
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
