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

func TestPreflightChecksEachRequiredSummaryForTheRightKind(t *testing.T) {
	args := []string{"preflight", "--cases", "../../examples/backtest/cases", "--decisions", "../../examples/backtest/decisions.json", "--require-evidence", "plan_approval=review", "--require-evidence", "plan_approval=criteria", "--require-evidence", "plan_approval=criteria"}
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "| `acme` | `plan_approval` | 0/2 | `review` | 2 | 0 | 0 |") {
		t.Fatalf("missing review counts in %s", stdout.String())
	}
	stdout.Reset()
	if code := run(append(args, "--format", "json"), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var summary struct {
		Groups []struct {
			Evidence *struct {
				Checked, Covered int
				Requirements     []struct {
					ID      string
					Missing int
				}
			} `json:"evidence_check"`
		}
	}
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if len(summary.Groups) != 2 || summary.Groups[0].Evidence != nil {
		t.Fatalf("unexpected groups %s", stdout.String())
	}
	check := summary.Groups[1].Evidence
	if check == nil || check.Checked != 2 || check.Covered != 0 || len(check.Requirements) != 2 || check.Requirements[0].ID != "criteria" || check.Requirements[0].Missing != 1 || check.Requirements[1].ID != "review" || check.Requirements[1].Missing != 2 {
		t.Fatalf("wrong evidence counts in %s", stdout.String())
	}
}

func TestPreflightRejectsMalformedEvidenceRequirements(t *testing.T) {
	for _, rule := range []string{"", "approval", "=plan", "kind=", "kind=  "} {
		var stdout, stderr bytes.Buffer
		code := run([]string{"preflight", "--cases", "../../examples/backtest/cases", "--decisions", "../../examples/backtest/decisions.json", "--require-evidence", rule}, &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "--require-evidence") {
			t.Fatalf("rule %q exit %d stderr %q", rule, code, stderr.String())
		}
	}
}

func TestPreflightSurfacesRequirementsForAnAbsentKind(t *testing.T) {
	for _, output := range []string{"markdown", "json"} {
		var stdout, stderr bytes.Buffer
		args := []string{"preflight", "--cases", "../../examples/backtest/cases", "--decisions", "../../examples/backtest/decisions.json", "--format", output, "--require-evidence", "missing_kind=review"}
		if code := run(args, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "missing_kind") {
			t.Errorf("absent kind was silently dropped: exit %d: %s", code, stderr.String())
		}
	}
}
