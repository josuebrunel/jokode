package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func traceEntries(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var entries []map[string]any
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("parse trace line %q: %v", line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

func findTraceEvent(entries []map[string]any, event string) map[string]any {
	for _, entry := range entries {
		if entry["event"] == event {
			return entry
		}
	}
	return nil
}

func TestParseArgsDebugAndLogFileFlags(t *testing.T) {
	opts, err := parseArgs([]string{"run", "--debug", "--log-file", "/tmp/jokod-trace.log", "hello"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if !opts.debug || opts.logFile != "/tmp/jokod-trace.log" || opts.command != cmdRun {
		t.Errorf("opts = %+v", opts)
	}
	opts, err = parseArgs([]string{"run", "--verbose", "hello"})
	if err != nil || !opts.debug {
		t.Errorf("verbose parse = %+v, %v", opts, err)
	}
}

func TestResolveLogSettingsPrecedence(t *testing.T) {
	t.Setenv("JOKOD_DEBUG", "")
	t.Setenv("JOKOD_LOG", "")
	t.Setenv("JOKOD_LOG_FILE", "")

	if got := resolveLogSettings(cliOptions{}, nil); got.enabled {
		t.Errorf("default logging should be disabled: %+v", got)
	}
	if got := resolveLogSettings(cliOptions{debug: true}, nil); !got.enabled || got.dest != "" {
		t.Errorf("--debug settings = %+v", got)
	}
	t.Setenv("JOKOD_DEBUG", "1")
	if got := resolveLogSettings(cliOptions{}, nil); !got.enabled {
		t.Errorf("JOKOD_DEBUG settings = %+v", got)
	}
	if got := resolveLogSettings(cliOptions{}, &domain.RuntimeConfig{Debug: true}); !got.enabled {
		t.Errorf("config debug settings = %+v", got)
	}
	t.Setenv("JOKOD_LOG_FILE", "/tmp/from-env.log")
	if got := resolveLogSettings(cliOptions{logFile: "/tmp/from-cli.log"}, nil); !got.enabled || got.dest != "/tmp/from-cli.log" {
		t.Errorf("CLI log file should win: %+v", got)
	}
	if got := resolveLogSettings(cliOptions{debug: true, logFile: "off"}, nil); got.enabled {
		t.Errorf("log-file off should disable logging: %+v", got)
	}
	t.Setenv("JOKOD_LOG_FILE", "")
	t.Setenv("JOKOD_LOG", "STDERR")
	if got := resolveLogSettings(cliOptions{}, nil); !got.enabled || !strings.EqualFold(got.dest, "stderr") {
		t.Errorf("JOKOD_LOG settings = %+v", got)
	}
}

func TestOpenTraceLoggerHeadlessDefaultsToStderrAndRedacts(t *testing.T) {
	secret := "sk-very-secret-value"
	var stderr bytes.Buffer
	logger, closeLog, settings, err := openTraceLogger("headless", cliOptions{debug: true}, nil, &stderr, secret)
	if err != nil {
		t.Fatalf("openTraceLogger: %v", err)
	}
	defer closeLog()
	if !settings.enabled || settings.dest != "" {
		t.Errorf("settings = %+v", settings)
	}
	logger.Log("probe", map[string]any{"note": "using " + secret, "api_key": "raw-key"})
	out := stderr.String()
	if !strings.Contains(out, `"event":"probe"`) {
		t.Errorf("stderr missing trace event: %q", out)
	}
	if strings.Contains(out, secret) || strings.Contains(out, "raw-key") {
		t.Errorf("trace leaked secret: %q", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Errorf("trace missing redaction marker: %q", out)
	}
}

func TestOpenTraceLoggerTUIFileRouting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("JOKOD_DEBUG", "")
	t.Setenv("JOKOD_LOG", "")
	t.Setenv("JOKOD_LOG_FILE", "")

	var stderr bytes.Buffer
	logger, closeLog, settings, err := openTraceLogger("tui", cliOptions{debug: true}, nil, &stderr, "")
	if err != nil {
		t.Fatalf("openTraceLogger: %v", err)
	}
	if !settings.enabled {
		t.Fatal("logging not enabled")
	}
	logger.Log("tui.event", map[string]any{"mode": "tui"})
	closeLog()
	if stderr.Len() != 0 {
		t.Errorf("TUI logging should not write to stderr: %q", stderr.String())
	}
	path := filepath.Join(home, ".jokod", "jokod.log")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read default TUI log: %v", err)
	}
	if !strings.Contains(string(data), `"event":"tui.event"`) {
		t.Errorf("log file missing event: %q", data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("log file mode = %o, want 600", info.Mode().Perm())
	}

	// Explicit log file path overrides the TUI default.
	explicit := filepath.Join(t.TempDir(), "nested", "trace.log")
	logger, closeLog, _, err = openTraceLogger("tui", cliOptions{debug: true, logFile: explicit}, nil, &stderr, "")
	if err != nil {
		t.Fatalf("openTraceLogger explicit: %v", err)
	}
	logger.Log("explicit.event", nil)
	closeLog()
	data, err = os.ReadFile(explicit)
	if err != nil {
		t.Fatalf("read explicit log: %v", err)
	}
	if !strings.Contains(string(data), `"event":"explicit.event"`) {
		t.Errorf("explicit log missing event: %q", data)
	}
}

func TestRunHeadlessDebugLogsToStderr(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	t.Setenv("JOKOD_DEBUG", "")
	t.Setenv("JOKOD_LOG", "")
	t.Setenv("JOKOD_LOG_FILE", "")
	t.Setenv("OPENAI_API_KEY", "sk-headless-secret")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2,\"total_tokens\":6}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "say hi",
		debug:      true,
		overrides:  domain.RuntimeOverrides{BaseURL: server.URL},
	}, &stdout, &stderr, strings.NewReader(""))
	if err != nil {
		t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "Hello" {
		t.Errorf("stdout = %q", stdout.String())
	}
	entries := traceEntries(t, stderr.String())
	if findTraceEvent(entries, "request.start") == nil || findTraceEvent(entries, "request.end") == nil || findTraceEvent(entries, "session.save") == nil {
		t.Errorf("stderr missing expected trace events:\n%s", stderr.String())
	}
	if strings.Contains(stderr.String(), "sk-headless-secret") {
		t.Errorf("debug stderr leaked API key:\n%s", stderr.String())
	}
}
