package app

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func makeToolCall(id, name, args string) domain.ToolCall {
	var tc domain.ToolCall
	tc.ID = id
	tc.Type = "function"
	tc.Function.Name = name
	tc.Function.Arguments = args
	return tc
}

func TestCallBatchRunsReadOnlyToolsConcurrently(t *testing.T) {
	project := testutil.NewProject(t, nil)
	calls := []domain.ToolCall{
		makeToolCall("call_1", "read", `{"path":"a.txt"}`),
		makeToolCall("call_2", "grep", `{"pattern":"needle"}`),
		makeToolCall("call_3", "glob", `{"pattern":"*.go"}`),
		makeToolCall("call_4", "ls", `{}`),
		makeToolCall("call_5", "search", `{"query":"query"}`),
		makeToolCall("call_6", "fetch", `{"url":"https://example.com"}`),
	}
	wantSummaries := []string{
		"read a.txt", "grep needle", "glob *.go", "ls .", "search query", "fetch https://example.com",
	}
	var active, maxActive atomic.Int32
	hook := func(ctx context.Context, name string, args toolArgs) (string, error) {
		n := active.Add(1)
		for {
			m := maxActive.Load()
			if n <= m || maxActive.CompareAndSwap(m, n) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(60 * time.Millisecond)
		return name + ":" + toolPermissionTarget(name, args), nil
	}
	var mu sync.Mutex
	var summaries, starts, ends []string
	agent := &Agent{
		Root:       project.Root,
		toolRunner: hook,
		Send: func(msg tea.Msg) {
			mu.Lock()
			defer mu.Unlock()
			switch m := msg.(type) {
			case ToolMsg:
				summaries = append(summaries, string(m))
			case ToolStartMsg:
				starts = append(starts, m.Name)
			case ToolEndMsg:
				ends = append(ends, m.Name)
			}
		},
	}

	results := agent.callBatch(context.Background(), calls)
	for i, tc := range calls {
		var args toolArgs
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
			t.Fatalf("unmarshal args: %v", err)
		}
		want := tc.Function.Name + ":" + toolPermissionTarget(tc.Function.Name, args)
		if results[i] != want {
			t.Errorf("result[%d] = %q, want %q", i, results[i], want)
		}
	}
	if got := maxActive.Load(); got <= 1 || got > maxParallelTools {
		t.Errorf("max concurrent tools = %d, want between 2 and %d", got, maxParallelTools)
	}
	if strings.Join(summaries, "\n") != strings.Join(wantSummaries, "\n") {
		t.Errorf("ToolMsg order = %v, want %v", summaries, wantSummaries)
	}
	wantNames := []string{"read", "grep", "glob", "ls", "search", "fetch"}
	if strings.Join(starts, ",") != strings.Join(wantNames, ",") {
		t.Errorf("toolStart order = %v, want %v", starts, wantNames)
	}
	if strings.Join(ends, ",") != strings.Join(wantNames, ",") {
		t.Errorf("toolEnd order = %v, want %v", ends, wantNames)
	}
}

func TestCallBatchKeepsBarriersAndResultOrder(t *testing.T) {
	project := testutil.NewProject(t, nil)
	calls := []domain.ToolCall{
		makeToolCall("call_1", "read", `{"path":"a.txt"}`),
		makeToolCall("call_2", "read", `{"path":"b.txt"}`),
		makeToolCall("call_3", "write", `{"path":"out.txt","content":"x"}`),
		makeToolCall("call_4", "read", `{"path":"c.txt"}`),
	}
	var mu sync.Mutex
	var events []string
	active, maxActive := 0, 0
	hook := func(ctx context.Context, name string, args toolArgs) (string, error) {
		target := toolPermissionTarget(name, args)
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		events = append(events, "start:"+name+":"+target)
		mu.Unlock()
		if name == "read" && target == "a.txt" {
			time.Sleep(80 * time.Millisecond)
		} else {
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		active--
		events = append(events, "end:"+name+":"+target)
		mu.Unlock()
		return name + ":" + target, nil
	}
	agent := &Agent{Root: project.Root, toolRunner: hook, Send: func(tea.Msg) {}}

	results := agent.callBatch(context.Background(), calls)
	want := []string{"read:a.txt", "read:b.txt", "write:out.txt", "read:c.txt"}
	if strings.Join(results, ",") != strings.Join(want, ",") {
		t.Errorf("results = %v, want %v", results, want)
	}
	if maxActive < 2 || maxActive > maxParallelTools {
		t.Errorf("max concurrent tools = %d, want between 2 and %d", maxActive, maxParallelTools)
	}
	index := func(event string) int {
		for i, e := range events {
			if e == event {
				return i
			}
		}
		return -1
	}
	writeStart := index("start:write:out.txt")
	writeEnd := index("end:write:out.txt")
	readAEnd := index("end:read:a.txt")
	readBEnd := index("end:read:b.txt")
	readCStart := index("start:read:c.txt")
	if writeStart < readAEnd || writeStart < readBEnd {
		t.Errorf("write started before reads finished: %v", events)
	}
	if writeEnd < 0 || readCStart < writeEnd {
		t.Errorf("read after write started before write ended: %v", events)
	}
}

func TestCallBatchCancelsInFlightParallelCalls(t *testing.T) {
	project := testutil.NewProject(t, nil)
	calls := make([]domain.ToolCall, 8)
	for i := range calls {
		calls[i] = makeToolCall("call_"+itoa(i), "read", `{"path":"file.txt"}`)
	}
	ctx, cancel := context.WithCancel(context.Background())
	allStarted := make(chan struct{})
	var started, active atomic.Int32
	var once sync.Once
	hook := func(ctx context.Context, name string, args toolArgs) (string, error) {
		started.Add(1)
		active.Add(1)
		defer active.Add(-1)
		if started.Load() == maxParallelTools {
			once.Do(func() { close(allStarted) })
		}
		<-ctx.Done()
		return "", ctx.Err()
	}
	agent := &Agent{Root: project.Root, toolRunner: hook, Send: func(tea.Msg) {}}

	done := make(chan []string, 1)
	go func() { done <- agent.callBatch(ctx, calls) }()
	select {
	case <-allStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("parallel calls did not start")
	}
	cancel()
	var results []string
	select {
	case results = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("callBatch did not return after cancellation")
	}
	if got := started.Load(); got != maxParallelTools {
		t.Errorf("started calls = %d, want %d (no new calls after cancel)", got, maxParallelTools)
	}
	if got := active.Load(); got != 0 {
		t.Errorf("active calls after return = %d, want 0", got)
	}
	for i, result := range results {
		if !strings.Contains(strings.ToLower(result), "cancel") {
			t.Errorf("result[%d] = %q, want cancellation", i, result)
		}
	}
}

func TestApprovalPromptsAreSerialized(t *testing.T) {
	project := testutil.NewProject(t, nil)
	var mu sync.Mutex
	inFlight, maxInFlight, prompts := 0, 0, 0
	hook := func(ctx context.Context, name string, args toolArgs) (string, error) {
		return "written", nil
	}
	agent := &Agent{
		Root:                project.Root,
		PermissionOverrides: map[string]string{"write": "ask"},
		toolRunner:          hook,
	}
	agent.Send = func(msg tea.Msg) {
		approval, ok := msg.(ApprovalMsg)
		if !ok {
			return
		}
		mu.Lock()
		prompts++
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()
		go func() {
			time.Sleep(40 * time.Millisecond)
			mu.Lock()
			inFlight--
			mu.Unlock()
			approval.Reply <- true
		}()
	}

	var wg sync.WaitGroup
	outputs := make([]string, 2)
	for i, path := range []string{"a.txt", "b.txt"} {
		wg.Add(1)
		go func(i int, path string) {
			defer wg.Done()
			outputs[i] = agent.call(context.Background(), makeToolCall("call_"+itoa(i), "write", `{"path":"`+path+`","content":"x"}`))
		}(i, path)
	}
	wg.Wait()
	if prompts != 2 {
		t.Errorf("approval prompts = %d, want 2", prompts)
	}
	if maxInFlight != 1 {
		t.Errorf("max concurrent approval prompts = %d, want 1", maxInFlight)
	}
	for i, out := range outputs {
		if out != "written" {
			t.Errorf("output[%d] = %q, want written", i, out)
		}
	}
}

func TestAgentRunPreservesToolResultOrder(t *testing.T) {
	project := testutil.NewProject(t, nil)
	fp := testutil.NewFakeProvider(t,
		testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_1", "read", `{"path":"a.txt"}`),
			testutil.ToolCallChunk(1, "call_2", "grep", `{"pattern":"needle"}`),
			testutil.ToolCallChunk(2, "call_3", "glob", `{"pattern":"*.go"}`),
			testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ContentChunk("done"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	hook := func(ctx context.Context, name string, args toolArgs) (string, error) {
		target := toolPermissionTarget(name, args)
		if name == "read" && target == "a.txt" {
			time.Sleep(60 * time.Millisecond)
		} else {
			time.Sleep(5 * time.Millisecond)
		}
		return "result:" + name + ":" + target, nil
	}
	var mu sync.Mutex
	var summaries, starts, ends []string
	agent := &Agent{
		Provider:   "openai",
		BaseURL:    fp.Server.URL,
		Key:        "sk-e2e",
		Model:      "test-model",
		Root:       project.Root,
		History:    []domain.Message{{Role: "system", Content: "sys"}},
		toolRunner: hook,
		MaxRetries: 0,
	}
	agent.Send = func(msg tea.Msg) {
		mu.Lock()
		defer mu.Unlock()
		switch m := msg.(type) {
		case ToolMsg:
			summaries = append(summaries, string(m))
		case ToolStartMsg:
			starts = append(starts, m.Name)
		case ToolEndMsg:
			ends = append(ends, m.Name)
		}
	}
	agent.Run(context.Background(), "run tools", false)

	requests := fp.Requests()
	if len(requests) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(requests))
	}
	var ids, contents []string
	for _, message := range requests[1].Messages {
		if testutil.MessageRole(message) != "tool" {
			continue
		}
		id, _ := message["tool_call_id"].(string)
		ids = append(ids, id)
		contents = append(contents, testutil.MessageContent(message))
	}
	wantIDs := []string{"call_1", "call_2", "call_3"}
	wantContents := []string{"result:read:a.txt", "result:grep:needle", "result:glob:*.go"}
	if strings.Join(ids, ",") != strings.Join(wantIDs, ",") {
		t.Errorf("tool result ids = %v, want %v", ids, wantIDs)
	}
	if strings.Join(contents, ",") != strings.Join(wantContents, ",") {
		t.Errorf("tool result contents = %v, want %v", contents, wantContents)
	}
	wantSummaries := []string{"read a.txt", "grep needle", "glob *.go"}
	if strings.Join(summaries, ",") != strings.Join(wantSummaries, ",") {
		t.Errorf("transcript tool summary order = %v, want %v", summaries, wantSummaries)
	}
	wantNames := []string{"read", "grep", "glob"}
	if strings.Join(starts, ",") != strings.Join(wantNames, ",") || strings.Join(ends, ",") != strings.Join(wantNames, ",") {
		t.Errorf("tool start/end order = %v / %v, want %v", starts, ends, wantNames)
	}
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
