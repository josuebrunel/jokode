// Package trace writes structured, redacted debug events for agent runs.
package trace

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const DefaultMaxLen = 1024

var (
	bearerPattern = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=-]+`)
	apiKeyPattern = regexp.MustCompile(`(?i)\b(api[_-]?key\s*[=:]\s*)[^\s,;]+`)
	skPattern     = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}\b`)
)

// Logger writes JSON-lines events to w. It is safe for concurrent use and is
// disabled when nil.
type Logger struct {
	mu      sync.Mutex
	w       io.Writer
	secrets []string
	maxLen  int
	now     func() time.Time
}

// New returns a logger that redacts known secrets and sensitive fields and
// truncates long string values to maxLen bytes (including a truncation marker).
func New(w io.Writer, secrets []string, maxLen int) *Logger {
	if maxLen <= 0 {
		maxLen = DefaultMaxLen
	}
	cleaned := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		secret = strings.TrimSpace(secret)
		if secret != "" {
			cleaned = append(cleaned, secret)
		}
	}
	return &Logger{w: w, secrets: cleaned, maxLen: maxLen, now: time.Now}
}

// Log writes one structured event. Fields are redacted and capped before
// marshaling. Calling Log on a nil logger is a no-op.
func (l *Logger) Log(event string, fields map[string]any) {
	if l == nil || l.w == nil {
		return
	}
	entry := make(map[string]any, len(fields)+2)
	entry["time"] = l.now().UTC().Format(time.RFC3339Nano)
	entry["event"] = event
	for key, value := range fields {
		if key == "time" || key == "event" {
			continue
		}
		entry[key] = l.sanitize(key, value)
	}
	data, err := json.Marshal(entry)
	if err != nil {
		data, _ = json.Marshal(map[string]any{
			"time":  entry["time"],
			"event": event,
			"error": fmt.Sprintf("marshal log event: %v", err),
		})
	}
	data = append(data, '\n')
	l.mu.Lock()
	_, _ = l.w.Write(data)
	l.mu.Unlock()
}

func (l *Logger) sanitize(key string, value any) any {
	if isSensitiveKey(key) && value != nil {
		return "[REDACTED]"
	}
	switch v := value.(type) {
	case string:
		return l.capString(l.redactString(v))
	case error:
		return l.capString(l.redactString(v.Error()))
	case map[string]any:
		out := make(map[string]any, len(v))
		for childKey, child := range v {
			out[childKey] = l.sanitize(childKey, child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = l.sanitize(key, child)
		}
		return out
	case []string:
		out := make([]string, len(v))
		for i, child := range v {
			out[i] = l.capString(l.redactString(child))
		}
		return out
	default:
		return value
	}
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	switch lower {
	case "api_key", "apikey", "authorization", "password", "secret", "token", "key", "cookie", "set-cookie", "x-api-key":
		return true
	}
	for _, suffix := range []string{"_key", "_secret", "_token", "_password"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

func (l *Logger) redactString(s string) string {
	for _, secret := range l.secrets {
		s = strings.ReplaceAll(s, secret, "[REDACTED]")
	}
	s = bearerPattern.ReplaceAllString(s, "${1}[REDACTED]")
	s = apiKeyPattern.ReplaceAllString(s, "${1}[REDACTED]")
	s = skPattern.ReplaceAllString(s, "[REDACTED]")
	return s
}

func (l *Logger) capString(s string) string {
	if len(s) <= l.maxLen {
		return s
	}
	const markerReserve = 32
	if l.maxLen <= markerReserve {
		return s[:l.maxLen]
	}
	keep := l.maxLen - markerReserve
	t := s[:keep]
	for len(t) > 0 && !utf8.ValidString(t) {
		t = t[:len(t)-1]
	}
	return fmt.Sprintf("%s...[truncated %d chars]", t, len(s)-len(t))
}
