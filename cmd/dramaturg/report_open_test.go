package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pendingSnapshot(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pending.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const hostManifest = `{
  "schema_version": "host.pending.v1",
  "as_of": "2026-04-10T12:00:00Z",
  "pending": [
    {"scope": "acme", "case_id": "case-acme-export-201", "case_revision": "plan-rev-1", "decision_kind": "plan_approval",
     "asked_at": "2026-04-08T12:00:00Z", "asked_person_id": "person-1", "case_file": "case-acme-export-201.case.json",
     "hold": {"since": "2026-04-09T09:00:00Z", "revisit_at": "2026-04-20T00:00:00Z"}},
    {"scope": "acme", "case_id": "case-acme-export-202", "case_revision": "ask-rev-1", "decision_kind": "question",
     "asked_at": "2026-04-10T09:00:00Z", "asked_person_id": "person-2", "case_file": "case-acme-export-202.case.json"}
  ]
}`

func TestReportCountsOpenQuestionsFromAHostManifest(t *testing.T) {
	open := pendingSnapshot(t, hostManifest)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"report", "--results", resultsDir(t), "--open", open}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	for _, want := range []string{
		"As of 2026-04-10T12:00:00Z, 2 questions are still open.",
		"| Under a documented hold | 1 | 48h0m0s | 48h0m0s | 0 |",
		"| No documented hold | 1 | 3h0m0s | 3h0m0s | 0 |",
		"| `question` | 0 | 1 |",
		"Agreements: 2.",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, stdout.String())
		}
	}

	stdout.Reset()
	if code := run([]string{"report", "--results", resultsDir(t), "--open", open, "--format", "json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var got struct {
		Cases int `json:"cases"`
		Open  struct {
			Total int `json:"total"`
			Held  struct {
				Count int `json:"count"`
			} `json:"held"`
			NotHeld struct {
				Count int `json:"count"`
			} `json:"no_documented_hold"`
		} `json:"open_questions"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Cases != 4 || got.Open.Total != 2 || got.Open.Held.Count != 1 || got.Open.NotHeld.Count != 1 {
		t.Errorf("JSON report: %+v", got)
	}
}

func TestReportFailsOnAnOpenQuestionsSnapshotItCannotCount(t *testing.T) {
	cases := map[string]string{
		"missing file": filepath.Join(t.TempDir(), "missing.json"),
		"no as_of":     pendingSnapshot(t, `{"pending": []}`),
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run([]string{"report", "--results", resultsDir(t), "--open", path}, &stdout, &stderr); code != 1 || stderr.Len() == 0 || stdout.Len() != 0 {
				t.Errorf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestReportShowsOpenQuestionsBeforeAnyDecisionExists(t *testing.T) {
	open := pendingSnapshot(t, hostManifest)
	for name, args := range map[string][]string{
		"no results directory":    {"report", "--open", open},
		"empty results directory": {"report", "--open", open, "--results", t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(args, &stdout, &stderr); code != 0 {
				t.Fatalf("exit %d: %s", code, stderr.String())
			}
			got := stdout.String()
			if !strings.HasPrefix(got, "# Open questions report\n\nNo decision results were given, so this report has no agreement, wait or outcome figures.\n") ||
				!strings.Contains(got, "As of 2026-04-10T12:00:00Z, 2 questions are still open.") {
				t.Errorf("report:\n%s", got)
			}
			for _, absent := range []string{"Agreement", "90th percentile", "waited on a person", "0%", "Usage"} {
				if strings.Contains(got, absent) {
					t.Errorf("a report with no decisions shows %q:\n%s", absent, got)
				}
			}
		})
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"report", "--open", open, "--format", "json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"cases": 0`) || !strings.Contains(stdout.String(), `"open_questions"`) {
		t.Errorf("JSON report: %s", stdout.String())
	}
}

func TestReportWithoutResultsStillNeedsThemUnlessOpenQuestionsAreGiven(t *testing.T) {
	open := pendingSnapshot(t, hostManifest)
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "bad.result.json"), []byte(`{"status":"probably"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		args []string
		code int
	}{
		"neither results nor open":       {[]string{"report"}, 2},
		"empty results without open":     {[]string{"report", "--results", t.TempDir()}, 1},
		"missing results dir with open":  {[]string{"report", "--open", open, "--results", filepath.Join(t.TempDir(), "absent")}, 1},
		"malformed result file and open": {[]string{"report", "--open", open, "--results", broken}, 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(tc.args, &stdout, &stderr); code != tc.code || stderr.Len() == 0 || stdout.Len() != 0 {
				t.Errorf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
		})
	}
}
