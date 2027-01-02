package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/format"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/output"
)

const (
	maxBashCapture     = 64 * 1024
	maxBashLine        = 320
	bashStreamInterval = 100 * time.Millisecond
	maxBashJobs        = 16
)

type bashTimeoutError struct {
	Duration time.Duration
}

func (e *bashTimeoutError) Error() string {
	return fmt.Sprintf("bash command timed out after %s", e.Duration)
}

func (e *bashTimeoutError) ExitCode() int { return 124 }

type bashCancelledError struct {
	Err error
}

func (e *bashCancelledError) Error() string {
	if e.Err == nil {
		return "bash command cancelled"
	}
	return "bash command cancelled: " + e.Err.Error()
}

func (e *bashCancelledError) ExitCode() int { return 130 }
func (e *bashCancelledError) Unwrap() error { return e.Err }

// bashOutput captures a bounded tail of command output while streaming
// complete lines (rate-limited) for live display. Memory stays capped at
// maxBashCapture no matter how much the command writes.
type bashOutput struct {
	mu       sync.Mutex
	buf      []byte
	total    int64
	readPos  int64
	pending  string
	lastEmit time.Time
	onLine   func(string)
}

func newBashOutput(onLine func(string)) *bashOutput {
	return &bashOutput{onLine: onLine}
}

func (b *bashOutput) Write(p []byte) (int, error) {
	if b == nil {
		return len(p), nil
	}
	b.mu.Lock()
	b.total += int64(len(p))
	b.buf = append(b.buf, p...)
	if len(b.buf) > maxBashCapture {
		excess := len(b.buf) - maxBashCapture
		trimmed := make([]byte, maxBashCapture)
		copy(trimmed, b.buf[excess:])
		b.buf = trimmed
	}
	b.pending += string(p)
	var latest string
	for {
		idx := strings.IndexByte(b.pending, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(b.pending[:idx], "\r")
		b.pending = b.pending[idx+1:]
		if strings.TrimSpace(line) != "" {
			latest = line
		}
	}
	if len(b.pending) > maxBashLine*4 {
		latest = b.pending
		b.pending = ""
	}
	emit := ""
	if latest != "" && b.onLine != nil {
		now := time.Now()
		if b.lastEmit.IsZero() || now.Sub(b.lastEmit) >= bashStreamInterval {
			b.lastEmit = now
			emit = format.Short(format.Clean(latest), maxBashLine)
		}
	}
	cb := b.onLine
	b.mu.Unlock()
	if emit != "" && cb != nil {
		cb(emit)
	}
	return len(p), nil
}

// Flush emits any trailing partial line.
func (b *bashOutput) Flush() {
	if b == nil {
		return
	}
	b.mu.Lock()
	line := strings.TrimRight(b.pending, "\r")
	b.pending = ""
	cb := b.onLine
	b.mu.Unlock()
	if strings.TrimSpace(line) != "" && cb != nil {
		cb(format.Short(format.Clean(line), maxBashLine))
	}
}

// Snapshot returns the retained tail and whether older output was dropped.
func (b *bashOutput) Snapshot() (string, bool) {
	if b == nil {
		return "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf), b.total > int64(len(b.buf))
}

// ReadNew returns output written since the previous ReadNew call. missed is
// true when older output had to be dropped before it could be read.
func (b *bashOutput) ReadNew() (string, bool) {
	if b == nil {
		return "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	dropped := b.total - int64(len(b.buf))
	missed := b.readPos < dropped
	start := b.readPos
	if start < dropped {
		start = dropped
	}
	idx := int(start - dropped)
	chunk := string(b.buf[idx:])
	b.readPos = b.total
	return chunk, missed
}

func shortBashCommand(command string) string {
	return format.Short(format.Clean(strings.ReplaceAll(command, "\n", " ")), 160)
}

// effectiveBashTimeout resolves the per-call timeout (seconds), then the
// configured Agent timeout, then the built-in default.
func (a *Agent) effectiveBashTimeout(seconds int) (time.Duration, error) {
	if seconds < 0 {
		return 0, fmt.Errorf("timeout_seconds must be zero or positive")
	}
	if seconds > 0 {
		return time.Duration(seconds) * time.Second, nil
	}
	if a != nil && a.BashTimeout > 0 {
		return a.BashTimeout, nil
	}
	return domain.DefaultBashTimeout, nil
}

func processExitCode(err error) int {
	if err == nil {
		return 0
	}
	var coder interface{ ExitCode() int }
	if errors.As(err, &coder) {
		return coder.ExitCode()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

func bashLineSender(send func(tea.Msg)) func(string) {
	if send == nil {
		return nil
	}
	return func(line string) {
		send(ToolOutputMsg{Name: "bash", Line: line})
	}
}

func (a *Agent) runBash(ctx context.Context, args toolArgs, send func(tea.Msg)) (string, error) {
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "" {
		action = "run"
	}
	switch action {
	case "run":
		if strings.TrimSpace(args.Command) == "" {
			return "", fmt.Errorf("command is required")
		}
		return a.runBashForeground(ctx, args.Command, args.TimeoutSeconds, send)
	case "start":
		return a.startBashJob(args.Command, args.TimeoutSeconds)
	case "poll":
		return a.pollBashJob(args.JobID)
	case "kill":
		return a.killBashJob(args.JobID)
	case "list":
		return a.listBashJobs(), nil
	default:
		return "", fmt.Errorf("unknown bash action %q (use run, start, poll, kill or list)", args.Action)
	}
}

func (a *Agent) runBashForeground(ctx context.Context, command string, timeoutSeconds int, send func(tea.Msg)) (string, error) {
	timeout, err := a.effectiveBashTimeout(timeoutSeconds)
	if err != nil {
		return "", err
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	capture := newBashOutput(bashLineSender(send))
	cmd := exec.CommandContext(runCtx, "bash", "-c", command)
	cmd.Dir = a.Root.Name()
	configureProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdout = capture
	cmd.Stderr = capture
	runErr := cmd.Run()
	capture.Flush()

	raw, truncated := capture.Snapshot()
	if truncated {
		raw = "[output truncated: kept last 64 KB]\n" + raw
	}
	exitCode := processExitCode(runErr)
	var resultErr error = runErr
	switch {
	case ctx.Err() != nil:
		exitCode = 130
		resultErr = &bashCancelledError{Err: ctx.Err()}
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		exitCode = 124
		resultErr = &bashTimeoutError{Duration: timeout}
	}
	filtered, _ := output.FilterOutput(command, raw, exitCode)
	output.EnsureGitignore()
	return filtered, resultErr
}

type bashJob struct {
	id        string
	seq       int
	command   string
	startedAt time.Time
	out       *bashOutput
	cancel    context.CancelFunc
	cmd       *exec.Cmd
	done      chan struct{}

	mu       sync.Mutex
	finished bool
	status   string
	exitCode int
	err      error
}

func (j *bashJob) snapshot() (finished bool, status string, exitCode int, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.finished, j.status, j.exitCode, j.err
}

func (j *bashJob) statusLine() string {
	finished, status, exitCode, err := j.snapshot()
	elapsed := time.Since(j.startedAt).Round(time.Millisecond)
	if !finished {
		return fmt.Sprintf("running (%s)", elapsed)
	}
	switch status {
	case "timed out":
		if err != nil {
			return fmt.Sprintf("%s after %s", err.Error(), elapsed)
		}
		return fmt.Sprintf("timed out after %s", elapsed)
	case "killed":
		return fmt.Sprintf("killed (exit code %d) after %s", exitCode, elapsed)
	default:
		return fmt.Sprintf("exited code %d after %s", exitCode, elapsed)
	}
}

func (a *Agent) startBashJob(command string, timeoutSeconds int) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", fmt.Errorf("command is required")
	}
	if timeoutSeconds < 0 {
		return "", fmt.Errorf("timeout_seconds must be zero or positive")
	}
	a.bashJobsMu.Lock()
	if len(a.bashJobs) >= maxBashJobs {
		a.bashJobsMu.Unlock()
		return "", fmt.Errorf("too many background bash jobs (max %d); kill finished jobs first", maxBashJobs)
	}
	a.bashNextJob++
	seq := a.bashNextJob
	id := fmt.Sprintf("job-%d", seq)
	if a.bashJobs == nil {
		a.bashJobs = map[string]*bashJob{}
	}
	// Reserve the slot so concurrent starts cannot exceed the cap.
	a.bashJobs[id] = nil
	a.bashJobsMu.Unlock()

	var jobCtx context.Context
	var cancel context.CancelFunc
	var jobTimeout time.Duration
	if timeoutSeconds > 0 {
		jobTimeout = time.Duration(timeoutSeconds) * time.Second
		jobCtx, cancel = context.WithTimeout(context.Background(), jobTimeout)
	} else {
		jobCtx, cancel = context.WithCancel(context.Background())
	}
	capture := newBashOutput(nil)
	cmd := exec.CommandContext(jobCtx, "bash", "-c", command)
	cmd.Dir = a.Root.Name()
	configureProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdout = capture
	cmd.Stderr = capture
	if err := cmd.Start(); err != nil {
		cancel()
		a.bashJobsMu.Lock()
		delete(a.bashJobs, id)
		a.bashJobsMu.Unlock()
		return "", err
	}

	job := &bashJob{
		id: id, seq: seq, command: command, startedAt: time.Now(),
		out: capture, cancel: cancel, cmd: cmd, done: make(chan struct{}),
	}
	a.bashJobsMu.Lock()
	a.bashJobs[id] = job
	a.bashJobsMu.Unlock()

	go func() {
		waitErr := cmd.Wait()
		capture.Flush()
		finishedStatus := "exited"
		exitCode := processExitCode(waitErr)
		var jobErr error = waitErr
		switch {
		case errors.Is(jobCtx.Err(), context.DeadlineExceeded):
			finishedStatus = "timed out"
			exitCode = 124
			jobErr = &bashTimeoutError{Duration: jobTimeout}
		case errors.Is(jobCtx.Err(), context.Canceled):
			finishedStatus = "killed"
			exitCode = 130
			jobErr = &bashCancelledError{Err: jobCtx.Err()}
		}
		job.mu.Lock()
		job.finished = true
		job.status = finishedStatus
		job.exitCode = exitCode
		job.err = jobErr
		job.mu.Unlock()
		close(job.done)
	}()

	return fmt.Sprintf("started bash %s: %s (pid %d)", id, command, cmd.Process.Pid), nil
}

func (a *Agent) getBashJob(id string) (*bashJob, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("job_id is required for this bash action")
	}
	a.bashJobsMu.Lock()
	defer a.bashJobsMu.Unlock()
	job := a.bashJobs[id]
	if job == nil {
		return nil, fmt.Errorf("unknown bash job %q (use action list to see background jobs)", id)
	}
	return job, nil
}

func (a *Agent) pollBashJob(id string) (string, error) {
	job, err := a.getBashJob(id)
	if err != nil {
		return "", err
	}
	chunk, missed := job.out.ReadNew()
	finished, status, exitCode, jobErr := job.snapshot()
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s", job.id, job.statusLine())
	if missed {
		b.WriteString("\n[earlier output omitted]")
	}
	if chunk != "" {
		b.WriteString("\n")
		b.WriteString(chunk)
	} else {
		b.WriteString("\n(no new output)")
	}
	if finished && status == "exited" && exitCode != 0 {
		fmt.Fprintf(&b, "\n[exit status: %d]", exitCode)
	}
	if finished && jobErr != nil && status != "exited" {
		b.WriteString("\nerror: " + jobErr.Error())
	}
	return b.String(), nil
}

func (a *Agent) killBashJob(id string) (string, error) {
	job, err := a.getBashJob(id)
	if err != nil {
		return "", err
	}
	finished, _, exitCode, _ := job.snapshot()
	if finished {
		return fmt.Sprintf("%s already finished (exit code %d)", job.id, exitCode), nil
	}
	job.cancel()
	select {
	case <-job.done:
	case <-time.After(2 * time.Second):
		return fmt.Sprintf("kill requested for %s, but it has not stopped yet", job.id), nil
	}
	return fmt.Sprintf("killed bash %s: %s", job.id, job.statusLine()), nil
}

func (a *Agent) listBashJobs() string {
	a.bashJobsMu.Lock()
	jobs := make([]*bashJob, 0, len(a.bashJobs))
	for _, job := range a.bashJobs {
		if job != nil {
			jobs = append(jobs, job)
		}
	}
	a.bashJobsMu.Unlock()
	if len(jobs) == 0 {
		return "no background bash jobs"
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].seq < jobs[j].seq })
	lines := make([]string, 0, len(jobs))
	for _, job := range jobs {
		lines = append(lines, fmt.Sprintf("%s  %s  %s", job.id, job.statusLine(), shortBashCommand(job.command)))
	}
	return strings.Join(lines, "\n")
}

// stopBashJobs terminates all background jobs owned by the agent.
func (a *Agent) StopBashJobs() {
	if a == nil {
		return
	}
	a.bashJobsMu.Lock()
	jobs := make([]*bashJob, 0, len(a.bashJobs))
	for _, job := range a.bashJobs {
		if job != nil {
			jobs = append(jobs, job)
		}
	}
	a.bashJobsMu.Unlock()
	for _, job := range jobs {
		job.cancel()
	}
	deadline := time.After(2 * time.Second)
	for _, job := range jobs {
		select {
		case <-job.done:
		case <-deadline:
			return
		}
	}
}
