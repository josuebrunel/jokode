// Package testutil holds shared fixtures for tests across the layers.
package testutil

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/infra/store"
)

// ClearConfigEnv blanks environment variables that influence config loading.
func ClearConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"PROVIDER", "MODEL", "VARIANT", "EFFORT", "JOKOD_BASE_URL", "OPENAI_BASE_URL",
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
		"DEEPSEEK_API_KEY", "OPENCODE_API_KEY", "NVIDIA_API_KEY",
		"JOKOD_DEBUG", "JOKOD_LOG", "JOKOD_LOG_FILE",
		"JOKOD_REQUEST_TIMEOUT", "JOKOD_TURN_TIMEOUT", "JOKOD_BASH_TIMEOUT", "JOKOD_MAX_RETRIES",
		"CONTEXT", "JOKOD_OUTPUT_LIMIT", "JOKOD_TOKEN_BUDGET", "JOKOD_COST_BUDGET",
		"JOKOD_COMPACTION_THRESHOLD", "JOKOD_MAX_TURNS",
	} {
		t.Setenv(key, "")
	}
}

// ReadConfigJSON decodes a config.json file for assertions.
func ReadConfigJSON(t *testing.T, path string) domain.Config {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg domain.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	return cfg
}

// NewStore returns a SessionStore backed by a temporary HOME.
func NewStore(t *testing.T) *store.SessionStore {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	ClearConfigEnv(t)
	st, err := store.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// Project is a temporary workspace opened through os.Root.
type Project struct {
	Dir  string
	Root *os.Root
}

// NewProject writes files into a temporary directory and opens it as Root.
func NewProject(t *testing.T, files map[string]string) *Project {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return &Project{Dir: dir, Root: root}
}

// SetupHeadlessTest prepares HOME, cwd and provider env for headless runs.
func SetupHeadlessTest(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	ClearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-automation")
	t.Chdir(t.TempDir())
}

// FakeRequest captures one request received by a FakeProvider.
type FakeRequest struct {
	Path          string
	Authorization string
	Body          map[string]any
	Messages      []map[string]any
}

// FakeProvider is a scripted OpenAI-compatible SSE test server.
type FakeProvider struct {
	Server   *httptest.Server
	mu       sync.Mutex
	requests []FakeRequest
	next     int
	handlers []http.HandlerFunc
}

// NewFakeProvider starts a server that replays handlers in order.
func NewFakeProvider(t *testing.T, handlers ...http.HandlerFunc) *FakeProvider {
	t.Helper()
	fp := &FakeProvider{handlers: handlers}
	fp.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
			return
		}
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		var messages []map[string]any
		if rawMsgs, ok := body["messages"].([]any); ok {
			for _, item := range rawMsgs {
				if msg, ok := item.(map[string]any); ok {
					messages = append(messages, msg)
				}
			}
		}
		fp.mu.Lock()
		req := FakeRequest{
			Path:          r.URL.Path,
			Authorization: r.Header.Get("Authorization"),
			Body:          body,
			Messages:      messages,
		}
		fp.requests = append(fp.requests, req)
		idx := fp.next
		if idx >= len(fp.handlers) {
			fp.mu.Unlock()
			http.Error(w, "unexpected extra provider request", http.StatusBadRequest)
			return
		}
		fp.next++
		handler := fp.handlers[idx]
		fp.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(fp.Server.Close)
	return fp
}

// URL returns the provider base URL.
func (fp *FakeProvider) URL() string { return fp.Server.URL }

// Requests returns a copy of captured requests.
func (fp *FakeProvider) Requests() []FakeRequest {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	out := make([]FakeRequest, len(fp.requests))
	copy(out, fp.requests)
	return out
}

// SSEHandler returns a handler that writes the given SSE data lines.
func SSEHandler(events ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}
}

// JSONEvent marshals v to a JSON string.
func JSONEvent(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// ContentChunk builds a streaming content delta chunk.
func ContentChunk(content string) string {
	return JSONEvent(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"content": content}}},
	})
}

// ToolCallChunk builds a streaming tool-call delta chunk.
func ToolCallChunk(index int, id, name, args string) string {
	fn := map[string]any{"arguments": args}
	if name != "" {
		fn["name"] = name
	}
	call := map[string]any{"index": index, "function": fn}
	if id != "" {
		call["id"] = id
		call["type"] = "function"
	}
	return JSONEvent(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{call}}}},
	})
}

// FinishChunk builds a final chunk carrying finish_reason and usage.
func FinishChunk(reason string, prompt, cached, completion, total int) string {
	usage := map[string]any{
		"prompt_tokens":     prompt,
		"completion_tokens": completion,
		"total_tokens":      total,
	}
	if cached > 0 {
		usage["prompt_tokens_details"] = map[string]any{"cached_tokens": cached}
	}
	return JSONEvent(map[string]any{
		"choices": []any{map[string]any{"finish_reason": reason, "delta": map[string]any{}}},
		"usage":   usage,
	})
}

// MessageRole extracts the role from a captured request message.
func MessageRole(message map[string]any) string {
	role, _ := message["role"].(string)
	return role
}

// MessageContent extracts the content from a captured request message.
func MessageContent(message map[string]any) string {
	content, _ := message["content"].(string)
	return content
}

// ParseNDJSONEvents parses JSON-lines output from headless runs.
func ParseNDJSONEvents(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var events []map[string]any
	for i, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("stdout line %d is not JSON (%v): %q", i+1, err, line)
		}
		events = append(events, event)
	}
	return events
}

// EventsByType groups parsed NDJSON events by their type field.
func EventsByType(events []map[string]any) map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for _, event := range events {
		typ, _ := event["type"].(string)
		out[typ] = append(out[typ], event)
	}
	return out
}

// NewSSEServer starts a server that writes events verbatim.
func NewSSEServer(t *testing.T, events string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, events)
	}))
	t.Cleanup(server.Close)
	return server
}
