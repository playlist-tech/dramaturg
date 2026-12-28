//go:build unix

package assess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func waitUntilGone(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("process %d started by the runner is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if info, err := os.Stat(path); err == nil && info.Size() > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was not written", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCancellingTheAssessmentStopsTheRunnerAndItsChildren(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	runner := fakeRunner(t, "sleep 30 &\necho $! >'"+pidFile+"'\nwait")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := Run(ctx, request(t, runner))
		done <- err
	}()
	waitForFile(t, pidFile)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
	waitUntilGone(t, pidFile)
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Fatalf("temporary files left after cancellation: %v, %v", entries, err)
	}
}

func TestAdviceIsAcceptedWhenTheRunnerLeavesAHelperHoldingItsOutput(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "helper.pid")
	runner := fakeRunner(t, strings.Join([]string{
		"cat >/dev/null",
		"sleep 30 &",
		"echo $! >'" + pidFile + "'",
		"cat '" + absExample(t, exampleAdvice) + "'",
	}, "\n"))

	result, err := Run(context.Background(), request(t, runner))
	if err != nil {
		t.Fatal(err)
	}
	if result.Advice.RecommendedOption != "approve_with_fixtures" {
		t.Errorf("recommended option %q", result.Advice.RecommendedOption)
	}
	waitUntilGone(t, pidFile)
}

func TestAUsagePipeCannotKeepATimedOutRunnerWaiting(t *testing.T) {
	req := request(t, fakeRunner(t, `set -e
mkfifo "$DRAMATURG_USAGE_FILE"
sleep 30`))
	req.WorkDir = t.TempDir()
	req.Timeout = 5 * time.Second
	done := make(chan error, 1)
	go func() {
		_, err := Run(t.Context(), req)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("expected timeout, got %v", err)
		}
	case <-time.After(req.Timeout + 2*stopGrace + time.Second):
		t.Fatal("blocked on usage pipe after timeout")
	}
	info, err := os.Stat(filepath.Join(req.WorkDir, usageFileName))
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("runner did not create the usage pipe: %v", err)
	}
}
