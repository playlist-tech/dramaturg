//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInterruptingAssessStopsTheRunner(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "runner.pid")
	runner := fakeRunner(t, "echo $$ >'"+pidFile+"'\nsleep 30")
	done := make(chan int, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		done <- run([]string{"assess", "--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", runner}, &stdout, &stderr)
	}()

	deadline := time.Now().Add(10 * time.Second)
	var pid int
	for pid == 0 {
		if data, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if time.Now().After(deadline) {
			t.Fatal("the runner did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	select {
	case code := <-done:
		if code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("assess did not return after the signal")
	}
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("runner %d is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
