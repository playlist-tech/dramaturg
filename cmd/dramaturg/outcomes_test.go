package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFollowUpReportNeedsExplicitLinksAndMatureObservations(t *testing.T) {
	dir := t.TempDir()
	example := "../../examples/outcomes.json"
	var out, errs bytes.Buffer
	if code := run([]string{"validate", "--outcomes", example}, &out, &errs); code != 0 {
		t.Fatalf("validate: %d %s", code, &errs)
	}
	for _, id := range []string{"export", "queue", "store", "unlinked"} {
		body := `{"schema_version":"v1","case_id":"` + id + `","scope":"demo","case_revision":"v1","decision_kind":"plan","source":"human","status":"exact","chosen_option":"approve","advice":{"verdict":"recommend","recommended_option":"approve"},"agreed":true,"outcome":"clean"}`
		if err := os.WriteFile(filepath.Join(dir, id+".result.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"report", "--results", dir, "--outcomes", example}
	if code := run(append(args, "--format", "json"), &out, &errs); code != 0 {
		t.Fatalf("report: %d %s", code, &errs)
	}
	var r struct {
		FollowUp struct{ All, Agreed map[string]int } `json:"follow_up"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"adverse", "clean", "pending", "unknown"} {
		if r.FollowUp.All[name] != 1 || r.FollowUp.Agreed[name] != 1 {
			t.Errorf("want one %s: %s", name, &out)
		}
	}
	out.Reset()
	if code := run(args, &out, &errs); code != 0 || !strings.Contains(out.String(), "| All decisions | All | 4 | 1 | 1 | 1 | 1 |") || strings.Contains(out.String(), "unlinked") {
		t.Fatalf("markdown: %d %s %s", code, &errs, &out)
	}
}
