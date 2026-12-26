package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testBook = `{"schema_version":"v1","entries":[
 {"id":"fixture","rule":"SHARED_RULE","scope":"acme","status":"approved","approved_at":"2026-02-01T09:05:00Z","decision_kinds":["plan_approval"]},
 {"id":"later","rule":"LATER_RULE","scope":"acme","status":"approved","approved_at":"2027-01-01T00:00:00Z"},
 {"id":"other","rule":"OTHER_RULE","scope":"another","status":"approved","approved_at":"2025-01-01T00:00:00Z"}
]}`

func writeBook(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "book.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAssessSuppliesOnlyApplicablePlaybookRules(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "run.jsonl")
	runner := fakeRunner(t, `set -eu
input=$(cat)
for data in "$input" "$(cat "$DRAMATURG_CASE_FILE")"; do
 echo "$data" | grep -q SHARED_RULE
 if echo "$data" | grep -Eq 'LATER_RULE|OTHER_RULE'; then exit 7; fi
done
sh '`+fixturePath(t, "runner.sh")+`'`)
	code, msg := assessWithRecord(t, record, "--case", fixturePath(t, "cases/export.case.json"), "--runner", runner, "--work-dir", dir, "--playbook", writeBook(t, testBook))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, msg)
	}
	fields, line := onlyRecord(t, record)
	if fields["playbook_digest"] == nil || !strings.Contains(line, `"playbook_ids":["fixture"]`) || strings.Contains(line, "_RULE") {
		t.Fatal(line)
	}
}

func TestPlaybookBacktestSeparatesPolicySimulations(t *testing.T) {
	dir := t.TempDir()
	rules := writeBook(t, testBook)
	runner := fakeRunner(t, `set -eu
case_file=$DRAMATURG_CASE_FILE
if grep -q '"id": "compare"' "$case_file"; then
 if grep -q '_RULE' "$case_file"; then exit 5; fi
else
 grep -q LATER_RULE "$case_file"
 if grep -q OTHER_RULE "$case_file"; then exit 6; fi
fi
sh '`+fixturePath(t, "runner.sh")+`'`)
	if code, msg := replayFixtures(t, dir, runner, "--playbook", rules, "--counterfactual", "--jobs", "2"); code != 0 {
		t.Fatalf("exit %d: %s", code, msg)
	}
	result := backtestResult(t, dir, "export")
	if result["counterfactual"] != true || result["playbook_digest"] == nil {
		t.Fatal(result)
	}
	rec := readBacktestFile(t, filepath.Join(dir, "runs.jsonl"))
	if strings.Contains(rec, "_RULE") || strings.Count(rec, `"counterfactual":true`) != 4 || strings.Count(rec, `"playbook_digest"`) != 3 {
		t.Fatal(rec)
	}
	if code, _ := replayFixtures(t, dir, runner, "--playbook", rules, "--resume"); code == 0 {
		t.Fatal("simulation reused as history")
	}
	results := filepath.Join(dir, "results")
	for _, kind := range []string{"json", "markdown"} {
		var out, errs bytes.Buffer
		if code := run([]string{"report", "--results", results, "--format", kind}, &out, &errs); code != 0 || !strings.Contains(strings.ToLower(out.String()), "counterfactual") || strings.Contains(out.String(), "_RULE") {
			t.Fatalf("report: %s %s", out.String(), errs.String())
		}
	}
	delete(result, "counterfactual")
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(results, "export.result.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	if code := run([]string{"report", "--results", results}, &out, &errs); code == 0 || out.Len() != 0 {
		t.Fatal("mixed report")
	}
}

func TestInlinePlaybookRejectsWrongScope(t *testing.T) {
	raw := readBacktestFile(t, examplePath(t, "fixed-option-plan.case.json"))
	bad := strings.Replace(raw, `"scope": "acme-ledger"`, `"scope": "another"`, 1)
	var out, errs bytes.Buffer
	if code := run([]string{"validate", "--case", writeBook(t, bad)}, &out, &errs); code == 0 || !strings.Contains(errs.String(), "playbook[0].scope") {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
}

func TestPlaybookInputIsSeparateFromEveryWritablePath(t *testing.T) {
	for _, name := range []string{"out", "record", "work-dir", "batch-record"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "case.json")
			if err := os.WriteFile(path, []byte(testBook), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"assess", "--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", goodRunner(t), "--playbook", path}
			switch name {
			case "work-dir":
				args = append(args, "--work-dir", dir)
			case "batch-record":
				args = []string{"backtest", "--cases", fixturePath(t, "cases"), "--decisions", fixturePath(t, "decisions.json"), "--runner", "false", "--out", filepath.Join(dir, "results"), "--playbook", path, "--record", path}
			default:
				args = append(args, "--"+name, path)
			}
			var out, errs bytes.Buffer
			if code := run(args, &out, &errs); code != 1 || !strings.Contains(errs.String(), "playbook") || readBacktestFile(t, path) != testBook {
				t.Fatalf("writable %s: exit %d: %s", name, code, errs.String())
			}
		})
	}
}

func TestResumeDependsOnlyOnSelectedPlaybookRulesAndMode(t *testing.T) {
	dir := t.TempDir()
	runner := "sh '" + fixturePath(t, "runner.sh") + "'"
	first := writeBook(t, testBook)
	if code, msg := replayFixtures(t, dir, runner, "--playbook", first); code != 0 {
		t.Fatal(msg)
	}
	for _, tc := range []struct {
		from, to string
		exit     int
	}{
		{"OTHER_RULE", "unused", 0}, {"LATER_RULE", "future", 0}, {"SHARED_RULE", "changed", 1},
	} {
		updated := writeBook(t, strings.Replace(testBook, tc.from, tc.to, 1))
		if code, msg := replayFixtures(t, dir, runner, "--playbook", updated, "--resume"); code != tc.exit {
			t.Fatalf("%s: %d: %s", tc.from, code, msg)
		}
	}
	onlyHistorical := writeBook(t, strings.Replace(testBook, `"status":"approved","approved_at":"2027`, `"status":"retired","approved_at":"2027`, 1))
	if code, _ := replayFixtures(t, dir, runner, "--playbook", onlyHistorical, "--counterfactual", "--resume"); code == 0 {
		t.Fatal("simulated identical rules reused historical results")
	}
}
