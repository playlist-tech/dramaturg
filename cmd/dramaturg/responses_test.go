package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResponseReportRequiresReceiptsAndExplicitActions(t *testing.T) {
	dir := t.TempDir()
	example := "../../examples/responses.json"
	var out, errOut bytes.Buffer
	if code := run([]string{"validate", "--responses", example}, &out, &errOut); code != 0 {
		t.Fatalf("validate: %d %s", code, &errOut)
	}
	body := `{"schema_version":"v1","recorded_advice":true,"scope":"demo","case_id":"export","case_revision":"v2","decision_kind":"plan","source":"human","run_id":"run-4","advice":{"id":"rec-4","verdict":"recommend","recommended_option":"approve"},"status":"exact","chosen_option":"approve","agreed":true}`
	if err := os.WriteFile(filepath.Join(dir, "one.result.json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"report", "--results", dir, "--responses", example}
	if code := run(append(args, "--format", "json"), &out, &errOut); code != 0 {
		t.Fatalf("report: %d %s", code, &errOut)
	}
	var got struct {
		Responses map[string]int `json:"responses"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int{"current": 6, "shown": 5, "accepted_unchanged": 1, "edited": 1, "rejected": 1, "unanswered": 2, "open": 1, "closed_without_decision": 1, "no_receipt": 1, "superseded": 1, "matched_without_response": 1} {
		if got.Responses[key] != want {
			t.Errorf("%s: want %d, got %+v", key, want, got.Responses)
		}
	}
	out.Reset()
	if code := run(args, &out, &errOut); code != 0 || !strings.Contains(out.String(), "5 of 6") || strings.Contains(out.String(), "rec-4") {
		t.Fatalf("markdown: %d %s %s", code, &out, &errOut)
	}
}
