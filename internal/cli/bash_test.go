package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestParseBashTimeoutFlag(t *testing.T) {
	opts, err := parseArgs([]string{"run", "--bash-timeout", "90s", "hello"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if opts.overrides.BashTimeout != 90*time.Second {
		t.Errorf("bash timeout = %v, want 90s", opts.overrides.BashTimeout)
	}
	if _, err := parseArgs([]string{"run", "--bash-timeout", "-1s", "hello"}); err == nil {
		t.Error("negative --bash-timeout should fail")
	}
	var usage bytes.Buffer
	printUsage(&usage)
	if !strings.Contains(usage.String(), "--bash-timeout") {
		t.Error("help missing --bash-timeout")
	}
}

func TestHeadlessStreamsBashOutput(t *testing.T) {
	t.Run("plain stderr", func(t *testing.T) {
		testutil.SetupHeadlessTest(t)
		fp := testutil.NewFakeProvider(t,
			testutil.SSEHandler(
				testutil.ToolCallChunk(0, "call_1", "bash", `{"command":"echo stream-one; sleep 0.25; echo stream-two"}`),
				testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
				"[DONE]",
			),
			testutil.SSEHandler(
				testutil.ContentChunk("done"),
				testutil.FinishChunk("stop", 10, 0, 5, 15),
				"[DONE]",
			),
		)
		var stdout, stderr bytes.Buffer
		err := runHeadless(cliOptions{
			command:    cmdRun,
			runMessage: "run command",
			overrides:  domain.RuntimeOverrides{BaseURL: fp.Server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err != nil {
			t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), "done") {
			t.Errorf("stdout = %q", stdout.String())
		}
		for _, want := range []string{"[bash] stream-one", "[bash] stream-two"} {
			if !strings.Contains(stderr.String(), want) {
				t.Errorf("stderr missing %q:\n%s", want, stderr.String())
			}
		}
	})

	t.Run("json event", func(t *testing.T) {
		testutil.SetupHeadlessTest(t)
		fp := testutil.NewFakeProvider(t,
			testutil.SSEHandler(
				testutil.ToolCallChunk(0, "call_1", "bash", `{"command":"echo stream-one; sleep 0.25; echo stream-two"}`),
				testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
				"[DONE]",
			),
			testutil.SSEHandler(
				testutil.ContentChunk("done"),
				testutil.FinishChunk("stop", 10, 0, 5, 15),
				"[DONE]",
			),
		)
		var stdout, stderr bytes.Buffer
		err := runHeadless(cliOptions{
			command:    cmdRun,
			runMessage: "run command",
			jsonOutput: true,
			overrides:  domain.RuntimeOverrides{BaseURL: fp.Server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err != nil {
			t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
		}
		byType := testutil.EventsByType(testutil.ParseNDJSONEvents(t, stdout.String()))
		if len(byType["tool_output"]) == 0 {
			t.Fatalf("missing tool_output events: %s", stdout.String())
		}
		found := false
		for _, event := range byType["tool_output"] {
			if event["name"] == "bash" && event["line"] == "stream-two" {
				found = true
			}
		}
		if !found {
			t.Errorf("tool_output events missing stream-two tail: %#v", byType["tool_output"])
		}
		if strings.Contains(stderr.String(), "[bash]") {
			t.Errorf("JSON mode should not write bash stream lines to stderr: %q", stderr.String())
		}
	})
}
