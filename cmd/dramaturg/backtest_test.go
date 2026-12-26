package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixturePath(t *testing.T, name string) string {
	t.Helper()
	return examplePath(t, filepath.Join("backtest", name))
}

func replayFixtures(t *testing.T, dir, runner string, extra ...string) (int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	args := []string{"backtest", "--cases", fixturePath(t, "cases"), "--decisions", fixturePath(t, "decisions.json"), "--runner", runner, "--out", filepath.Join(dir, "results"), "--record", filepath.Join(dir, "runs.jsonl")}
	code := run(append(args, extra...), &stdout, &stderr)
	return code, stderr.String()
}

func readBacktestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func backtestResult(t *testing.T, dir, id string) map[string]any {
	t.Helper()
	var r map[string]any
	if err := json.Unmarshal([]byte(readBacktestFile(t, filepath.Join(dir, "results", id+".result.json"))), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestBacktestKeepsLabelsOutOfAssessmentAndScoresBothKinds(t *testing.T) {
	dir := t.TempDir()
	runner := fakeRunner(t, "set -eu\n"+`
if grep -q '"decision_kind": "answer_comparison"' "$DRAMATURG_CASE_FILE"; then
  sink='`+dir+`/judge'
else
  sink='`+dir+`/assess'
fi
cat >> "$sink"
cat "$DRAMATURG_CASE_FILE" >> "$sink"
sh '`+fixturePath(t, "runner.sh")+`'
`)
	if code, msg := replayFixtures(t, dir, runner); code != 0 {
		t.Fatalf("exit %d: %s", code, msg)
	}
	for _, tt := range []struct {
		id, status string
		agreed     bool
	}{{"export", "exact", true}, {"rollout", "exact", false}, {"retention", "judged", true}} {
		r := backtestResult(t, dir, tt.id)
		if r["case_id"] != tt.id || r["status"] != tt.status || r["agreed"] != tt.agreed || r["advice"] == nil || r["run_id"] == nil || r["duration_ms"] == nil {
			t.Errorf("%s: %+v", tt.id, r)
		}
	}
	retention := backtestResult(t, dir, "retention")
	if retention["judge_run_id"] == nil || retention["outcome"] != "reopened" || retention["human_wait"] != "3m" {
		t.Errorf("incomplete judged result: %v", retention)
	}
	input := readBacktestFile(t, filepath.Join(dir, "assess"))
	judge := readBacktestFile(t, filepath.Join(dir, "judge"))
	records := readBacktestFile(t, filepath.Join(dir, "runs.jsonl"))
	const answer = "Keep failed deliveries for 14 days."
	if strings.Contains(input, answer) || !strings.Contains(judge, answer) || !strings.Contains(judge, "two weeks") || !strings.Contains(judge, "material") {
		t.Fatal("the answer and the fixed comparison rubric belong only in the judging call")
	}
	for _, s := range []string{"owner-a", "owner-b", "reopened", "2026-02-02T10:18:00Z", `"human_wait"`, `"decided_at"`, `"option_id"`} {
		if strings.Contains(input, s) || strings.Contains(judge, s) || strings.Contains(records, s) {
			t.Fatalf("private decision field leaked: %s", s)
		}
	}
	if strings.Count(records, "\n") != 4 || strings.Contains(records, answer) || strings.Contains(records, "two weeks") {
		t.Fatal("want four content-free records")
	}
	kinds := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(records), "\n") {
		var entry struct {
			Command string `json:"command"`
			RunID   string `json:"run_id"`
			Kind    string `json:"decision_kind"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil || entry.Command != "backtest" {
			t.Fatalf("unexpected record: %v, %v", entry, err)
		}
		kinds[entry.RunID] = entry.Kind
	}
	if kinds[retention["run_id"].(string)] != "owner_question" || kinds[retention["judge_run_id"].(string)] != "answer_comparison" {
		t.Fatal("missing run links for the free-text result")
	}
	if code, msg := replayFixtures(t, dir, runner, "--resume"); code != 0 {
		t.Fatalf("resume: exit %d: %s", code, msg)
	}
	if records != readBacktestFile(t, filepath.Join(dir, "runs.jsonl")) {
		t.Error("resume invoked runners again")
	}
}

func TestBacktestResultsRecordTheOptionThePersonChose(t *testing.T) {
	dir := t.TempDir()
	if code, msg := replayFixtures(t, dir, "sh '"+fixturePath(t, "runner.sh")+"'"); code != 0 {
		t.Fatalf("exit %d: %s", code, msg)
	}
	for id, want := range map[string]any{"export": "approve", "rollout": "hold", "retention": nil} {
		if got := backtestResult(t, dir, id)["chosen_option"]; got != want {
			t.Errorf("%s: chosen_option %v, want %v", id, got, want)
		}
	}
}

func TestBacktestContinuesAfterFailedCase(t *testing.T) {
	dir := t.TempDir()
	runner := fakeRunner(t, `if grep -q '"id": "export"' "$DRAMATURG_CASE_FILE"; then exit 2; fi
sh '`+fixturePath(t, "runner.sh")+`'`)
	if code, msg := replayFixtures(t, dir, runner); code != 1 {
		t.Fatalf("exit %d, %s", code, msg)
	}
	r := backtestResult(t, dir, "export")
	if r["status"] != "failed" || r["failure"] != "runner_failed" || r["agreed"] != nil {
		t.Errorf("unexpected failure: %v", r)
	}
	if backtestResult(t, dir, "rollout")["status"] != "exact" {
		t.Error("case after failure was skipped")
	}
}

func TestBacktestResumeRetriesFailuresAndRejectsChangedInputs(t *testing.T) {
	dir := t.TempDir()
	runner := fakeRunner(t, `if grep -q '"id": "export"' "$DRAMATURG_CASE_FILE" && ! test -f '`+dir+`/attempted'; then
  touch '`+dir+`/attempted'
  exit 3
fi
sh '`+fixturePath(t, "runner.sh")+`'`)
	if code, _ := replayFixtures(t, dir, runner); code != 1 {
		t.Fatalf("initial exit %d", code)
	}
	if code, msg := replayFixtures(t, dir, runner, "--resume"); code != 0 {
		t.Fatalf("retry: exit %d: %s", code, msg)
	}
	if backtestResult(t, dir, "export")["status"] != "exact" {
		t.Fatal("failed result not replaced")
	}
	for _, flags := range [][]string{nil, {"--resume", "--runner-label", "other"}} {
		if code, _ := replayFixtures(t, dir, runner, flags...); code != 1 {
			t.Fatalf("should refuse overwrite for %v", flags)
		}
	}
	lines := readBacktestFile(t, filepath.Join(dir, "runs.jsonl"))
	if strings.Count(lines, "\n") != 5 {
		t.Fatal("expected four initial calls and exactly one retry")
	}
}

func TestBacktestInvalidCaseAndUnmatchedCaseDoNotStopBatch(t *testing.T) {
	dir := t.TempDir()
	cases := t.TempDir()
	for name, data := range map[string]string{
		"invalid": "{}",
		"other":   strings.Replace(readBacktestFile(t, fixturePath(t, "cases/export.case.json")), `"acme"`, `"other"`, 1),
		"rollout": readBacktestFile(t, fixturePath(t, "cases/rollout.case.json")),
	} {
		if err := os.WriteFile(filepath.Join(cases, name+".case.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DO_NOT_TRACK", "1")
	runner := "sh '" + fixturePath(t, "runner.sh") + "'"
	if code, _ := replayFixtures(t, dir, runner, "--cases", cases); code != 1 {
		t.Fatalf("want partial failure, got %d", code)
	}
	if backtestResult(t, dir, "invalid")["failure"] != "invalid_case" || backtestResult(t, dir, "other")["status"] != "not_scored" || backtestResult(t, dir, "rollout")["status"] != "exact" {
		t.Fatal("wrong result categories")
	}
	if _, err := os.Stat(filepath.Join(dir, "runs.jsonl")); !os.IsNotExist(err) {
		t.Fatal("opt-out wrote records")
	}
}

func TestBacktestRefusesToAppendTelemetryToDecisionFile(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "labels.json")
	data := readBacktestFile(t, fixturePath(t, "decisions.json"))
	if err := os.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	code, _ := replayFixtures(t, dir, "sh '"+fixturePath(t, "runner.sh")+"'", "--decisions", name, "--record", name)
	if code == 0 || readBacktestFile(t, name) != data {
		t.Fatal("must not append records to input files")
	}
}

func TestBacktestRejectsMissingFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"backtest", "--out", "results"}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "--decisions") {
		t.Fatalf("usage: exit %d, %s", code, stderr.String())
	}
}

func TestBacktestResumeRejectsCorruptAndContradictoryResults(t *testing.T) {
	dir := t.TempDir()
	runner := "sh '" + fixturePath(t, "runner.sh") + "'"
	if code, msg := replayFixtures(t, dir, runner); code != 0 {
		t.Fatalf("initial exit %d: %s", code, msg)
	}
	path := filepath.Join(dir, "results", "export.result.json")
	data := readBacktestFile(t, path)
	for name, edited := range map[string]string{
		"truncated":      data[:len(data)/2],
		"wrong score":    strings.Replace(data, `"agreed":true`, `"agreed":false`, 1),
		"wrong status":   strings.Replace(data, `"status":"exact"`, `"status":"judged"`, 1),
		"wrong outcome":  strings.Replace(data, `"outcome":"unknown"`, `"outcome":"clean"`, 1),
		"missing choice": strings.Replace(data, `"chosen_option":"approve",`, "", 1),
		"wrong choice":   strings.Replace(data, `"chosen_option":"approve"`, `"chosen_option":"hold"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if edited == data {
				t.Fatal("fixture unchanged")
			}
			if err := os.WriteFile(path, []byte(edited), 0600); err != nil {
				t.Fatal(err)
			}
			if code, _ := replayFixtures(t, dir, runner, "--resume"); code != 1 {
				t.Fatalf("resumed inconsistent result, exit %d", code)
			}
		})
	}
}
