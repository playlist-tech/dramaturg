package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func resultsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	agreed, disagreed := true, false
	results := []backtest.Result{
		{SchemaVersion: "v1", CaseID: "case-acme-export-101", DecisionKind: "plan_approval", Source: "human", HumanWait: "3h", Outcome: "clean", Status: backtest.StatusExact, Agreed: &agreed, DurationMS: 4000, RunID: "run-101"},
		{SchemaVersion: "v1", CaseID: "case-acme-export-102", DecisionKind: "plan_approval", Source: "human", HumanWait: "1h", Outcome: "reverted", Status: backtest.StatusJudged, Agreed: &agreed, DurationMS: 6000, RunID: "run-102", JudgeRunID: "run-102-judge"},
		{SchemaVersion: "v1", CaseID: "case-acme-export-103", DecisionKind: "plan_approval", Source: "automatic", Outcome: "unknown", Status: backtest.StatusExact, Agreed: &disagreed, DurationMS: 5000, RunID: "run-103"},
		{SchemaVersion: "v1", CaseID: "case-acme-export-104", DecisionKind: "question", Source: "human", Outcome: "unknown", Status: backtest.StatusFailed, Failure: "timeout", DurationMS: 30000, RunID: "run-104", BlockerKey: "sandbox-down"},
	}
	for _, result := range results {
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, result.CaseID+".result.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReportPrintsMarkdownByDefault(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"report", "--results", resultsDir(t), "--min-cases", "3"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	for _, want := range []string{
		"# Backtest report\n\n4 cases.",
		"| `plan_approval` | 3 | 1 (33%) | 1 (33%) | 1 (33%) | 0 (0%) | 0 (0%) | 0 (0%) | 0 (0%) |",
		"| `question` (not enough data) | 1 | 0 | 0 | 0 | 0 | 1 | 0 | 0 |",
		"Agreements: 2. With a decision that later went wrong: 1.",
		"| `timeout` | 1 |",
		"Median 2h0m0s, 90th percentile 3h0m0s, over 2 measured decisions.",
		"Not applicable (decided automatically): 1. Wait not known: 1.",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), "Usage from run records") {
		t.Error("usage section printed without --records")
	}
}

func TestReportAsJSONHoldsTheSameNumbers(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"report", "--results", resultsDir(t), "--min-cases", "3", "--format", "json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var report struct {
		SchemaVersion string `json:"schema_version"`
		Cases         int    `json:"cases"`
		Kinds         []struct {
			DecisionKind string `json:"decision_kind"`
			EnoughData   bool   `json:"enough_data"`
			ExactMatch   struct {
				Count int      `json:"count"`
				Rate  *float64 `json:"rate"`
			} `json:"exact_match"`
		} `json:"kinds"`
		Agreements struct {
			WentWrong int `json:"went_wrong"`
		} `json:"agreements"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.SchemaVersion != "v1" || report.Cases != 4 || len(report.Kinds) != 2 || report.Agreements.WentWrong != 1 {
		t.Errorf("report %+v", report)
	}
	if plan := report.Kinds[0]; plan.DecisionKind != "plan_approval" || !plan.EnoughData || plan.ExactMatch.Count != 1 || plan.ExactMatch.Rate == nil {
		t.Errorf("plan approval kind %+v", plan)
	}
	if question := report.Kinds[1]; question.EnoughData || question.ExactMatch.Rate != nil {
		t.Errorf("question kind %+v", question)
	}
}

func TestReportAddsUsageFromRunRecords(t *testing.T) {
	recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
	tokens, cost := int64(1500), 0.03
	for _, entry := range []record.Run{
		{RunID: "run-101", Command: "backtest", Outcome: record.OutcomeAdvice, InputTokens: &tokens, CostUSD: &cost},
		{RunID: "run-102", Command: "backtest", Outcome: record.OutcomeAdvice},
	} {
		if err := record.Append(recordPath, entry); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"report", "--results", resultsDir(t), "--records", recordPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	for _, want := range []string{"2 of 5 runs were found in the run records.", "| Input tokens | 1500 | 1 |", "| Cost in US dollars | 0.0300 | 1 |"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, stdout.String())
		}
	}
}

func TestReportWritesToTheOutFile(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "report.md")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"report", "--results", resultsDir(t), "--out", outPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if stdout.Len() != 0 || !strings.HasPrefix(string(data), "# Backtest report") {
		t.Errorf("stdout %q, file %q", stdout.String(), data)
	}
}

func TestReportFailsOnResultsOrRecordsItCannotRead(t *testing.T) {
	cases := map[string][]string{
		"no result files":  {"report", "--results", t.TempDir()},
		"missing records":  {"report", "--results", resultsDir(t), "--records", filepath.Join(t.TempDir(), "missing.jsonl")},
		"missing out path": {"report", "--results", resultsDir(t), "--out", filepath.Join(t.TempDir(), "missing", "report.md")},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(args, &stdout, &stderr); code != 1 || stderr.Len() == 0 || stdout.Len() != 0 {
				t.Errorf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestReportCountsDecisionsFasterThanTheMinimumWaitApart(t *testing.T) {
	dir := t.TempDir()
	agreed := true
	for id, wait := range map[string]string{"considered": "1s", "rapid": "20ms"} {
		result := backtest.Result{SchemaVersion: "v1", CaseID: id, DecisionKind: "plan_approval", Source: "human", HumanWait: wait, ChosenOption: "approve", Outcome: "clean", Status: backtest.StatusExact, Agreed: &agreed, RunID: "run-" + id,
			Advice: &format.Advice{SchemaVersion: "v1", CaseID: id, CaseRevision: "r1", Verdict: format.VerdictRecommend, RecommendedOption: "approve", Reason: "The criteria are met.", Confidence: "medium"}}
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".result.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"report", "--results", dir, "--min-cases", "1", "--min-human-wait", "1s"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if want := "A decision is considered when a person made it after a measured wait of at least 1s: 1 of 2 cases. Decided faster: 1. No measured wait: 0. Automatic: 0. No recorded decision: 0."; !strings.Contains(stdout.String(), want) {
		t.Errorf("report is missing %q:\n%s", want, stdout.String())
	}

	stdout.Reset()
	if code := run([]string{"report", "--results", dir, "--min-cases", "1", "--min-human-wait", "1s", "--format", "json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var built struct {
		MinHumanWait string `json:"min_human_wait"`
		Cohorts      struct {
			Considered int `json:"considered"`
			Rapid      int `json:"rapid"`
		} `json:"cohorts"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &built); err != nil {
		t.Fatal(err)
	}
	if built.MinHumanWait != "1s" || built.Cohorts.Considered != 1 || built.Cohorts.Rapid != 1 {
		t.Errorf("json report: %+v", built)
	}
}

func TestReportUsageErrors(t *testing.T) {
	dir := resultsDir(t)
	for name, args := range map[string][]string{
		"no results":          {"report"},
		"unknown format":      {"report", "--results", dir, "--format", "yaml"},
		"zero minimum":        {"report", "--results", dir, "--min-cases", "0"},
		"extra argument":      {"report", "--results", dir, "extra"},
		"unknown flag":        {"report", "--results", dir, "--verbose"},
		"negative minimum":    {"report", "--results", dir, "--min-cases", "-2"},
		"wait not a duration": {"report", "--results", dir, "--min-human-wait", "soon"},
		"negative wait":       {"report", "--results", dir, "--min-human-wait", "-1s"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(args, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage:") {
				t.Errorf("exit %d, stderr %q", code, stderr.String())
			}
		})
	}
}
