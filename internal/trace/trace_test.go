package trace

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestLogWritesStructuredRedactedAndCappedJSON(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&buf, []string{"super-secret-key"}, 96)
	logger.Log("request.failed", map[string]any{
		"provider":      "openai",
		"model":         "test-model",
		"api_key":       "sk-should-not-appear",
		"error":         "auth failed for super-secret-key with Bearer abc.def.ghi and sk-1234567890",
		"content":       strings.Repeat("x", 400),
		"nested":        map[string]any{"password": "hunter2", "ok": true},
		"prompt_tokens": 12,
	})

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("got %d log lines, want 1: %q", len(lines), buf.String())
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatalf("parse log line: %v", err)
	}
	if entry["event"] != "request.failed" || entry["provider"] != "openai" || entry["model"] != "test-model" {
		t.Errorf("entry = %#v", entry)
	}
	if entry["time"] == "" {
		t.Errorf("missing time: %#v", entry)
	}
	if entry["api_key"] != "[REDACTED]" {
		t.Errorf("api_key = %v, want [REDACTED]", entry["api_key"])
	}
	errText, _ := entry["error"].(string)
	for _, leaked := range []string{"super-secret-key", "abc.def.ghi", "sk-1234567890"} {
		if strings.Contains(errText, leaked) {
			t.Errorf("error leaked %q: %q", leaked, errText)
		}
	}
	if !strings.Contains(errText, "[REDACTED]") {
		t.Errorf("error missing redaction marker: %q", errText)
	}
	content, _ := entry["content"].(string)
	if !strings.Contains(content, "...[truncated") || len(content) > 96 {
		t.Errorf("content was not capped to 96 bytes: len=%d %q", len(content), content)
	}
	nested, _ := entry["nested"].(map[string]any)
	if nested["password"] != "[REDACTED]" || nested["ok"] != true {
		t.Errorf("nested = %#v", nested)
	}
	if entry["prompt_tokens"] != float64(12) {
		t.Errorf("token count should not be redacted: %v", entry["prompt_tokens"])
	}
}

func TestNilLoggerIsNoop(t *testing.T) {
	var logger *Logger
	logger.Log("event", map[string]any{"a": 1})
}

func TestLogDoesNotMutateCallerFields(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&buf, nil, 0)
	fields := map[string]any{"api_key": "secret", "nested": map[string]any{"token": "abc"}}
	logger.Log("e", fields)
	if fields["api_key"] != "secret" {
		t.Errorf("caller map mutated: %#v", fields)
	}
	if fields["nested"].(map[string]any)["token"] != "abc" {
		t.Errorf("caller nested map mutated: %#v", fields)
	}
}
