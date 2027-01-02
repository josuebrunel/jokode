//go:build !windows

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHeadlessSignalCancellation(t *testing.T) {
	setupHeadlessTest(t)
	fp := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Errorf("send SIGTERM: %v", err)
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	ctx, stop := signal.NotifyContext(context.Background(), headlessSignals()...)
	defer stop()

	var stdout, stderr bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- runHeadlessWithContext(ctx, cliOptions{
			command:    cmdRun,
			runMessage: "stop on signal",
			overrides:  RuntimeOverrides{BaseURL: fp.server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
	}()
	select {
	case err := <-done:
		if err == nil || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "run cancelled") {
			t.Fatalf("err = %v, want run cancelled", err)
		}
		if exitCodeForError(err) != 130 {
			t.Errorf("exit code = %d, want 130", exitCodeForError(err))
		}
		if strings.Contains(stdout.String(), fmt.Sprint("jokod:")) {
			t.Errorf("unexpected stdout: %q", stdout.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runHeadless did not return after SIGTERM")
	}
}
