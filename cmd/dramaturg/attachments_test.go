package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func saveAssessment(t *testing.T, dir, name, caseName, recipient, runID, stamp string, advice format.Advice) {
	t.Helper()
	saveAssessmentOf(t, dir, name, fixturePath(t, filepath.Join("cases", caseName+".case.json")), recipient, runID, stamp, advice)
}

func saveAssessmentOf(t *testing.T, dir, name, casePath, recipient, runID, stamp string, advice format.Advice) {
	t.Helper()
	c, err := format.ReadCaseFile(casePath)
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		t.Fatal(err)
	}
	advice.SchemaVersion, advice.ID, advice.CaseID, advice.CaseRevision = "v1", "adv-"+runID, c.ID, c.Revision
	advice.Reason, advice.Confidence = "The criteria are met.", "high"
	data, err := attachment.Encode(c, c, advice, recipient, runID, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+attachmentSuffix), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func recordedFixtures(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	attachments := filepath.Join(dir, "attachments")
	if err := os.Mkdir(attachments, 0o700); err != nil {
		t.Fatal(err)
	}
	option := func(id string) format.Advice { return format.Advice{Verdict: "recommend", RecommendedOption: id} }
	saveAssessment(t, attachments, "export-first", "export", "owner-a-key", "run-first", "2026-02-01T09:06:00Z", option("hold"))
	shown := option("approve")
	shown.EvidenceIDs = []string{"criteria"}
	saveAssessment(t, attachments, "export-shown", "export", "owner-a-key", "run-shown", "2026-02-01T09:08:00Z", shown)
	saveAssessment(t, attachments, "export-late", "export", "owner-b-key", "run-late", "2026-02-01T09:10:00Z", option("hold"))
	saveAssessment(t, attachments, "rollout-a", "rollout", "owner-a-key", "run-a", "2026-02-01T09:20:00Z", option("hold"))
	saveAssessment(t, attachments, "rollout-b", "rollout", "owner-b-key", "run-b", "2026-02-01T09:30:00Z", option("hold"))
	saveAssessment(t, attachments, "retention", "retention", "owner-b-key", "run-text", "2026-02-02T10:16:00Z",
		format.Advice{Verdict: "recommend", RecommendedAnswer: "Retain them for two weeks."})
	return dir, attachments
}

func TestBacktestScoresRecordedAttachmentsWithoutAssessingAgain(t *testing.T) {
	dir, attachments := recordedFixtures(t)
	runner := fakeRunner(t, "set -eu\n"+`grep -q '"decision_kind": "answer_comparison"' "$DRAMATURG_CASE_FILE"
sh '`+fixturePath(t, "runner.sh")+`'`)
	code, msg := replayFixtures(t, dir, runner, "--attachments", attachments)
	if code != 1 {
		t.Fatalf("exit %d: %s", code, msg)
	}
	export := backtestResult(t, dir, "export")
	if export["status"] != "exact" || export["agreed"] != true || export["run_id"] != "run-shown" || export["advice_lead"] != "2m0s" || export["recorded_advice"] != true {
		t.Errorf("export: %v", export)
	}
	rollout := backtestResult(t, dir, "rollout")
	if rollout["status"] != "failed" || rollout["failure"] != "recipient_changed" || rollout["advice"] != nil || rollout["recorded_advice"] != true {
		t.Errorf("rollout: %v", rollout)
	}
	retention := backtestResult(t, dir, "retention")
	if retention["status"] != "judged" || retention["agreed"] != true || retention["run_id"] != "run-text" || retention["judge_run_id"] == nil {
		t.Errorf("retention: %v", retention)
	}
	if records := readBacktestFile(t, filepath.Join(dir, "runs.jsonl")); strings.Count(records, "\n") != 1 || !strings.Contains(records, "answer_comparison") {
		t.Errorf("want one comparison record and no assessment: %s", records)
	}

	var out, errs bytes.Buffer
	if code := run([]string{"report", "--results", filepath.Join(dir, "results"), "--min-cases", "1"}, &out, &errs); code != 0 || !strings.HasPrefix(out.String(), "# Recorded advice report") {
		t.Fatalf("report: %d %s %s", code, out.String(), errs.String())
	}
}

func TestRecordedAdviceIsCheckedAgainstTheSnapshotItWasAssessedOn(t *testing.T) {
	dir, attachments := recordedFixtures(t)
	cases := filepath.Join(dir, "cases")
	if err := os.Mkdir(cases, 0o700); err != nil {
		t.Fatal(err)
	}
	assessed := readBacktestFile(t, fixturePath(t, filepath.Join("cases", "export.case.json")))
	asAsked := strings.Replace(assessed, `"id": "criteria"`, `"id": "criteria-when-asked"`, 1)
	if asAsked == assessed {
		t.Fatal("fixture no longer has the expected evidence")
	}
	if err := os.WriteFile(filepath.Join(cases, "export.case.json"), []byte(asAsked), 0o600); err != nil {
		t.Fatal(err)
	}
	score := func(out string) map[string]any {
		t.Helper()
		var stdout, stderr bytes.Buffer
		run([]string{"backtest", "--cases", cases, "--decisions", fixturePath(t, "decisions.json"), "--runner", "false",
			"--out", filepath.Join(dir, out, "results"), "--record", filepath.Join(dir, "runs.jsonl"), "--attachments", attachments}, &stdout, &stderr)
		return backtestResult(t, filepath.Join(dir, out), "export")
	}

	if export := score("unarchived"); export["status"] != "failed" || export["failure"] != "invalid_advice" || export["advice"] != nil {
		t.Fatalf("advice assessed on another snapshot was scored: %v", export)
	}

	if err := os.WriteFile(filepath.Join(attachments, "export-shown.case.json"), []byte(assessed), 0o600); err != nil {
		t.Fatal(err)
	}
	if export := score("archived"); export["status"] != "exact" || export["agreed"] != true || export["run_id"] != "run-shown" {
		t.Fatalf("advice was not scored against its archived snapshot: %v", export)
	}

	otherOptions := filepath.Join(attachments, "export-other.case.json")
	if err := os.WriteFile(otherOptions, []byte(strings.Replace(assessed, `"id": "hold"`, `"id": "wait"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	saveAssessmentOf(t, attachments, "export-other", otherOptions, "owner-a-key", "run-other", "2026-02-01T09:09:00Z",
		format.Advice{Verdict: "recommend", RecommendedOption: "approve"})
	if export := score("other-options"); export["status"] != "failed" || export["failure"] != "invalid_advice" {
		t.Fatalf("advice on a snapshot with other options was scored: %v", export)
	}
}

func TestAttachmentsCannotBeCombinedWithAPlaybookOrReadFromAnEmptyDirectory(t *testing.T) {
	dir, attachments := recordedFixtures(t)
	if code, _ := replayFixtures(t, dir, "false", "--attachments", attachments, "--playbook", examplePath(t, "playbook.json")); code != 2 {
		t.Errorf("playbook with attachments: exit %d", code)
	}
	if code, msg := replayFixtures(t, dir, "false", "--attachments", t.TempDir()); code != 1 || !strings.Contains(msg, "attachment.json") {
		t.Errorf("empty directory: exit %d: %s", code, msg)
	}
	if err := os.WriteFile(filepath.Join(attachments, "broken"+attachmentSuffix), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, msg := replayFixtures(t, dir, "false", "--attachments", attachments); code != 1 || !strings.Contains(msg, "broken"+attachmentSuffix) {
		t.Errorf("broken attachment: exit %d: %s", code, msg)
	}
}

func TestAnAssessmentBoundToARecipientIsScoredOnceThePersonDecides(t *testing.T) {
	dir := t.TempDir()
	pilot, cohort := filepath.Join(dir, "pilot"), filepath.Join(dir, "cases")
	for _, path := range []string{pilot, cohort} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pending := readBacktestFile(t, examplePath(t, "fixed-option-plan.case.json"))
	for _, path := range []string{filepath.Join(pilot, "plan-1.case.json"), filepath.Join(cohort, "plan.case.json")} {
		if err := os.WriteFile(path, []byte(pending), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runner := fakeRunner(t, "cat >/dev/null; cat '"+examplePath(t, "fixed-option-plan.advice.json")+"'")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"assess", "--case", filepath.Join(pilot, "plan-1.case.json"), "--runner", runner, "--bind-to", "slot-a",
		"--out", filepath.Join(pilot, "plan-1.attachment.json"), "--record", filepath.Join(dir, "runs.jsonl")}, &stdout, &stderr); code != 0 {
		t.Fatalf("assess: %d %s", code, stderr.String())
	}
	decisions := filepath.Join(dir, "decisions.json")
	if err := os.WriteFile(decisions, []byte(`{"schema_version":"v1","decisions":[{"scope":"acme-ledger","case_id":"case-acme-export-101","case_revision":"plan-rev-3",
		"source":"human","decided_at":"2999-01-01T00:00:00Z","option_id":"send_back","human_wait":"1h","outcome":"clean"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"backtest", "--cases", cohort, "--decisions", decisions, "--attachments", pilot, "--runner", "false",
		"--out", filepath.Join(dir, "results"), "--record", filepath.Join(dir, "scoring.jsonl")}, &stdout, &stderr); code != 0 {
		t.Fatalf("backtest: %d %s", code, stderr.String())
	}
	plan := backtestResult(t, dir, "plan")
	if plan["status"] != "exact" || plan["agreed"] != false || plan["recorded_advice"] != true || plan["run_id"] == nil || plan["advice_lead"] == nil {
		t.Fatalf("plan: %v", plan)
	}
	if !strings.Contains(readBacktestFile(t, filepath.Join(dir, "runs.jsonl")), plan["run_id"].(string)) {
		t.Error("the result does not name the assessment run")
	}
	checked := filepath.Join(dir, "checked")
	if code := run([]string{"backtest", "--cases", cohort, "--decisions", decisions, "--attachments", pilot, "--match-asked-person", "--runner", "false",
		"--out", filepath.Join(checked, "results")}, &stdout, &stderr); code != 1 {
		t.Fatalf("missing asked_person_id: exit %d %s", code, stderr.String())
	}
	if result := backtestResult(t, checked, "plan"); result["failure"] != "recipient_unverified" {
		t.Fatalf("missing recipient: %v", result)
	}
}

func TestMatchAskedPersonChecksTheDecisionEvenWithOnlyOneRecipientInTheArchive(t *testing.T) {
	dir := t.TempDir()
	attempts := t.TempDir()
	saveAssessment(t, attempts, "export", "export", "owner-a", "run-export", "2026-02-01T09:09:00Z", format.Advice{Verdict: "recommend", RecommendedOption: "approve"})
	saveAssessment(t, attempts, "late", "export", "owner-b", "run-late", "2026-02-01T09:10:00Z", format.Advice{Verdict: "recommend", RecommendedOption: "hold"})
	saveAssessment(t, attempts, "rollout", "rollout", "owner-b", "run-rollout", "2026-02-01T09:20:00Z", format.Advice{Verdict: "recommend", RecommendedOption: "hold"})
	saveAssessment(t, attempts, "retention", "retention", "owner-a", "run-retention", "2026-02-02T10:16:00Z", format.Advice{Verdict: "recommend", RecommendedAnswer: "Keep them for two weeks."})
	if code, msg := replayFixtures(t, dir, "false", "--attachments", attempts, "--match-asked-person"); code != 1 {
		t.Fatalf("exit %d: %s", code, msg)
	}
	if result := backtestResult(t, dir, "export"); result["agreed"] != true || result["run_id"] != "run-export" {
		t.Fatalf("matching recipient: %v", result)
	}
	for _, id := range []string{"rollout", "retention"} {
		result := backtestResult(t, dir, id)
		if result["failure"] != "recipient_unverified" || result["status"] != "failed" || result["agreed"] != nil || result["advice"] != nil || result["run_id"] != nil || result["judge_run_id"] != nil {
			t.Errorf("wrong recipient: %v", result)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "runs.jsonl")); !os.IsNotExist(err) {
		t.Fatal("runner invoked")
	}
	var out, stderr bytes.Buffer
	if code := run([]string{"report", "--results", filepath.Join(dir, "results"), "--min-cases", "1"}, &out, &stderr); code != 0 || !strings.Contains(out.String(), "| `recipient_unverified` | 2 |") {
		t.Fatalf("missing recipient failures: %s %s", out.String(), stderr.String())
	}
}

func TestMatchAskedPersonRequiresRecordedAdvice(t *testing.T) {
	if code, msg := replayFixtures(t, t.TempDir(), "false", "--match-asked-person"); code != 2 || !strings.Contains(msg, "--attachments") {
		t.Fatalf("exit %d: %s", code, msg)
	}
}

func TestChangingRecipientCheckCannotResumeUncheckedAdvice(t *testing.T) {
	dir, attempts := recordedFixtures(t)
	if code, _ := replayFixtures(t, dir, "false", "--attachments", attempts); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if backtestResult(t, dir, "export")["status"] != "exact" {
		t.Fatal("expected completed result with independent keys")
	}
	if code, msg := replayFixtures(t, dir, "false", "--attachments", attempts, "--match-asked-person", "--resume"); code != 1 || !strings.Contains(msg, "inputs changed") {
		t.Fatalf("exit %d: %s", code, msg)
	}
}
