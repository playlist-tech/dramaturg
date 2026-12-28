package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIAdviseReadsStdinBatchAndRejectsInvalidUsage(t *testing.T) {
	emptyLookup := func(string) (string, bool) { return "", false }

	for _, badArgs := range [][]string{
		{},
		{"--runner", ""},
		{"--runner", "true", "--jobs", "0"},
		{"--runner", "true", "--timeout", "0s"},
		{"--runner", "true", "--attachments-dir", "   "},
		{"--runner", "true", "extra-arg"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(badArgs, strings.NewReader("{}"), emptyLookup, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v: want exit 2, got %d (stderr=%q)", badArgs, code, stderr.String())
		}
	}

	runnerPath := filepath.Join(t.TempDir(), "runner.sh")
	runnerScript := `#!/bin/sh
set -eu
cat >/dev/null
cat <<'EOF'
{"schema_version":"v1","case_id":"plan-I4","case_revision":"seq-44","verdict":"recommend","recommended_option":"send_back","reason":"Needs a migration slice first.","confidence":"high"}
EOF
`
	if err := os.WriteFile(runnerPath, []byte(runnerScript), 0o700); err != nil {
		t.Fatal(err)
	}

	batch := map[string]any{
		"schema_version": 1,
		"workstream":     "acme",
		"advisor":        "dramaturg",
		"as_of":          "2026-11-26T09:00:00Z",
		"as_of_seq":      45,
		"asks": []map[string]any{
			{
				"flag_id":      "F9",
				"token":        "v1.d125924d36b434bf85a48fa245ac6751",
				"delivery":     1,
				"kind":         "approve",
				"subject":      map[string]any{"kind": "item", "id": "I4"},
				"item_id":      "I4",
				"question":     "Approve plan for item 4?",
				"choices":      []map[string]any{{"id": "approve", "label": "Approve the plan"}, {"id": "send-back", "label": "Send the plan back"}},
				"owner":        "o_cb4d11d56e9e3ecf10f2e3e3",
				"raised_seq":   45,
				"raised_at":    "2026-11-26T09:00:00Z",
				"proposal_seq": 44,
				"proposal_at":  "2026-11-26T09:00:00Z",
				"context": []map[string]any{
					{"id": "item", "label": "Item", "data": map[string]any{"id": "I4", "title": "item 4", "status": "planning", "tier": 2}},
					{"id": "proposal", "label": "Proposed plan", "data": []map[string]any{{"title": "slice 1", "repo": "acme/app", "criteria": []string{}}}},
				},
			},
		},
	}
	rawBatch, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}

	attachmentsDir := filepath.Join(t.TempDir(), "attachments")
	recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--runner", runnerPath,
		"--attachments-dir", attachmentsDir,
		"--record", recordPath,
		"--runner-label", "fake-cli",
	}, bytes.NewReader(rawBatch), func(key string) (string, bool) {
		switch key {
		case "DO_NOT_TRACK", "DRAMATURG_TELEMETRY", "DRAMATURG_RECORD_FILE":
			return "", false
		default:
			return os.LookupEnv(key)
		}
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("CLI advise failed: exit %d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"choice":"send-back"`) || !strings.Contains(stdout.String(), `"flag_id":"F9"`) {
		t.Fatalf("unexpected CLI stdout:\n%s", stdout.String())
	}
	entries, err := os.ReadDir(attachmentsDir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected archived case + attachment in %s, got %v (err=%v)", attachmentsDir, entries, err)
	}
	rawRecord, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatalf("expected --record JSONL file written: %v", err)
	}
	if !strings.Contains(string(rawRecord), `"command":"advise"`) || !strings.Contains(string(rawRecord), `"runner_label":"fake-cli"`) {
		t.Fatalf("unexpected --record contents:\n%s", string(rawRecord))
	}
}
