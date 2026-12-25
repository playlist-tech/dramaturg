package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreflightInspectsTheExampleWithoutARunnerOrTelemetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	t.Setenv("DRAMATURG_RECORD_FILE", path)
	args := []string{"preflight", "--cases", "../../examples/backtest/cases", "--decisions", "../../examples/backtest/decisions.json"}
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	for _, s := range []string{"3 cases", "acme", "plan_approval", "owner_question", "0/1", "1950"} {
		if !strings.Contains(stdout.String(), s) {
			t.Fatalf("missing %q in %s", s, stdout.String())
		}
	}
	stdout.Reset()
	if code := run(append(args, "--format", "json"), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var summary struct {
		Cases  int
		Groups []struct {
			Scope      string
			Kind       string `json:"decision_kind"`
			HumanFixed int    `json:"human_fixed"`
			HumanText  int    `json:"human_text"`
			WithKey    int    `json:"with_blocker_key"`
			Majority   struct{ Predicted, Correct int }
		}
	}
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Cases != 3 || len(summary.Groups) != 2 || summary.Groups[0].HumanText != 1 {
		t.Fatal(stdout.String())
	}
	plan := summary.Groups[1]
	if plan.Scope != "acme" || plan.Kind != "plan_approval" || plan.HumanFixed != 2 || plan.WithKey != 2 || plan.Majority.Predicted != 1 || plan.Majority.Correct != 0 {
		t.Fatal(stdout.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected record file: %v", err)
	}
}

func TestPreflightRejectsRunnerAndMissingInput(t *testing.T) {
	for _, args := range [][]string{{}, {"--cases", "d"}, {"--decisions", "f"}, {"--cases", "d", "--decisions", "f", "--runner", "false"}, {"--cases", "d", "--decisions", "f", "--format", "csv"}} {
		var stdout, stderr bytes.Buffer
		if code := run(append([]string{"preflight"}, args...), &stdout, &stderr); code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "dramaturg preflight") {
			t.Errorf("args %q: exit %d stderr %s", args, code, stderr.String())
		}
	}
}

func TestPreflightFailsWithoutPublishingAPartialSummary(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"preflight", "--cases", "../../examples/backtest/cases", "--decisions", filepath.Join(t.TempDir(), "missing")}
	if code := run(args, &stdout, &stderr); code != 1 || stdout.Len() != 0 || stderr.Len() == 0 {
		t.Fatalf("exit %d output %q error %q", code, stdout.String(), stderr.String())
	}
}

func TestPreflightMakesCohortTotalsComparableInMarkdown(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"preflight", "--cases", "../../examples/backtest/cases", "--decisions", "../../examples/backtest/decisions.json"}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	for _, want := range []string{"| Scope | Decision kind | Cases |", "| `acme` | `plan_approval` | 2 | 2 | 0 | 0 | 0 | 0 |", "1950s", "3600s", "0/1"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("missing %q in %s", want, stdout.String())
		}
	}
}
