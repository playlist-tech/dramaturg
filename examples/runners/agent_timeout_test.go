package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func TestTimeoutRemovesEveryAgentSessionEvenWhenTheClientIgnoresTermination(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := format.ReadCaseFile("../fixed-option-plan.case.json")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Cleanup(func() {
		if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
			t.Errorf("temporary files left after timeouts: %v, %v", entries, err)
		}
	})
	for name := range agentClients {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			work := t.TempDir()
			client := filepath.Join(work, "client")
			started := filepath.Join(work, "started")
			script := "#!/bin/sh\nset -e\ntrap '' TERM INT\ncat >session\ntest -s session\npwd >'" + started + "'\nexec sleep 30\n"
			if err := os.WriteFile(client, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			req := assess.Request{
				Case:    c,
				Runner:  "'" + exe + "' runner agent " + name + " '" + client + "' test",
				Timeout: 5 * time.Second,
			}
			start := time.Now()
			result, err := assess.Run(t.Context(), req)
			if !errors.Is(err, assess.ErrTimeout) || len(result.JSON) != 0 {
				t.Fatalf("expected timeout without advice, got %v, %d bytes", err, len(result.JSON))
			}
			if elapsed := time.Since(start); elapsed > req.Timeout+3*time.Second {
				t.Errorf("runner exceeded shutdown budget: %s", elapsed)
			}
			saved, err := os.ReadFile(started)
			if err != nil || len(saved) == 0 {
				t.Fatalf("client did not save its session before timeout: %v", err)
			}
			if _, err := os.Stat(strings.TrimSpace(string(saved))); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("session directory survived timeout: %v", err)
			}
		})
	}
}
