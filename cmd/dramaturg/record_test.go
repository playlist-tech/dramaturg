package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "dramaturg-test-home")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	for _, name := range []string{"DO_NOT_TRACK", record.TelemetryVariable, record.FileVariable} {
		os.Unsetenv(name)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

func goodRunner(t *testing.T) string {
	t.Helper()
	return fakeRunner(t, "cat >/dev/null; cat '"+examplePath(t, "fixed-option-plan.advice.json")+"'")
}

func assessWithRecord(t *testing.T, recordPath string, args ...string) (int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	full := append([]string{"assess", "--record", recordPath}, args...)
	return run(full, &stdout, &stderr), stderr.String()
}

func onlyRecord(t *testing.T, path string) (map[string]any, string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("%d records, want 1", len(lines))
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &fields); err != nil {
		t.Fatal(err)
	}
	return fields, lines[0]
}

func TestAssessAppendsARunRecordWithIdentifiersAndNoText(t *testing.T) {
	casePath := examplePath(t, "fixed-option-plan.case.json")
	recordPath := filepath.Join(t.TempDir(), "runs.jsonl")

	code, stderr := assessWithRecord(t, recordPath, "--case", casePath, "--runner", goodRunner(t), "--runner-label", "fake-runner")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}

	fields, line := onlyRecord(t, recordPath)
	want := map[string]any{
		"schema_version": "v1", "command": "assess", "outcome": "advice", "case_id": "case-acme-export-101",
		"case_revision": "plan-rev-3", "runner_label": "fake-runner", "runner_invoked": true,
		"runner_exit_status": float64(0), "advice_valid": true, "advice_id": record.Opaque("adv-acme-export-101-r3"),
		"verdict": "recommend", "confidence": "high", "case_schema_version": "v1", "advice_schema_version": "v1",
	}
	for name, value := range want {
		if fields[name] != value {
			t.Errorf("%s = %v, want %v", name, fields[name], value)
		}
	}
	for _, name := range []string{"run_id", "started_at", "contract_digest", "playbook_digest", "decision_kind", "duration_ms"} {
		if _, present := fields[name]; !present {
			t.Errorf("record lacks %s", name)
		}
	}

	parsedCase, err := format.ReadCaseFile(casePath)
	if err != nil {
		t.Fatal(err)
	}
	advice, err := format.ReadAdviceFile(examplePath(t, "fixed-option-plan.advice.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{parsedCase.Question, advice.Reason, parsedCase.Evidence[0].Summary, parsedCase.Playbook[0].Rule} {
		if text != "" && strings.Contains(line, text) {
			t.Errorf("record carries text from the case or advice: %q", text)
		}
	}
}

func TestFailedAssessmentsAreRecordedWithTheirOutcome(t *testing.T) {
	casePath := examplePath(t, "fixed-option-plan.case.json")
	cases := map[string]struct {
		casePath   string
		runner     string
		timeout    string
		outcome    string
		invoked    bool
		exitStatus any
	}{
		"no output":      {casePath, "cat >/dev/null", "1m", "no_advice", true, float64(0)},
		"not advice":     {casePath, "cat >/dev/null; echo 'I would approve it.'", "1m", "invalid_advice", true, float64(0)},
		"failure status": {casePath, "cat >/dev/null; exit 3", "1m", "runner_failed", true, float64(3)},
		"too slow":       {casePath, "sleep 30", "500ms", "timeout", true, nil},
		"unusable case":  {filepath.Join(t.TempDir(), "missing.json"), "cat >/dev/null", "1m", "invalid_case", false, nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
			code, _ := assessWithRecord(t, recordPath, "--case", tc.casePath, "--runner", fakeRunner(t, tc.runner), "--timeout", tc.timeout)
			if code != 1 {
				t.Fatalf("exit %d, want 1", code)
			}
			fields, _ := onlyRecord(t, recordPath)
			if fields["outcome"] != tc.outcome || fields["runner_invoked"] != tc.invoked || fields["advice_valid"] != false {
				t.Errorf("record %v, want outcome %s and runner_invoked %v", fields, tc.outcome, tc.invoked)
			}
			if fields["runner_exit_status"] != tc.exitStatus {
				t.Errorf("runner_exit_status = %v, want %v", fields["runner_exit_status"], tc.exitStatus)
			}
		})
	}
}

func TestRecordingCanBeTurnedOff(t *testing.T) {
	for name, value := range map[string]string{"DO_NOT_TRACK": "1", record.TelemetryVariable: "off"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
			code, stderr := assessWithRecord(t, recordPath, "--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", goodRunner(t))
			if code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
				t.Errorf("a record was written (stat error %v)", err)
			}
		})
	}
}

func TestRecordGoesUnderTheHomeDirectoryByDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var stdout, stderr bytes.Buffer
	args := []string{"assess", "--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", goodRunner(t)}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	onlyRecord(t, filepath.Join(home, ".dramaturg", "runs.jsonl"))
}

func TestAnUnwritableRecordFileWarnsWithoutChangingTheResult(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{
		"assess", "--record", filepath.Join(blocker, "runs.jsonl"),
		"--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", goodRunner(t),
	}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if _, err := format.ParseAdvice(stdout.Bytes()); err != nil {
		t.Errorf("standard output is not advice: %v", err)
	}
	if !strings.Contains(stderr.String(), "run record not written") {
		t.Errorf("no warning about the record: %q", stderr.String())
	}
}

func TestUsageTheRunnerReportsIsRecordedAndMissingUsageIsLeftOut(t *testing.T) {
	advice := examplePath(t, "fixed-option-plan.advice.json")
	casePath := examplePath(t, "fixed-option-plan.case.json")

	reporting := fakeRunner(t, strings.Join([]string{
		"cat >/dev/null",
		`printf '{"input_tokens": 1200, "output_tokens": 340, "cost_usd": 0.0125}' >"$DRAMATURG_USAGE_FILE"`,
		"cat '" + advice + "'",
	}, "\n"))
	recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
	if code, stderr := assessWithRecord(t, recordPath, "--case", casePath, "--runner", reporting, "--work-dir", t.TempDir()); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	fields, _ := onlyRecord(t, recordPath)
	if fields["input_tokens"] != float64(1200) || fields["output_tokens"] != float64(340) || fields["cost_usd"] != 0.0125 {
		t.Errorf("usage in record: %v", fields)
	}

	silentPath := filepath.Join(t.TempDir(), "runs.jsonl")
	if code, stderr := assessWithRecord(t, silentPath, "--case", casePath, "--runner", goodRunner(t), "--work-dir", t.TempDir()); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	fields, _ = onlyRecord(t, silentPath)
	for _, name := range []string{"input_tokens", "output_tokens", "cost_usd"} {
		if _, present := fields[name]; present {
			t.Errorf("%s recorded without a report: %v", name, fields[name])
		}
	}
}

func TestUsageErrorsWriteNoRecord(t *testing.T) {
	recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
	if code, _ := assessWithRecord(t, recordPath, "--case", examplePath(t, "fixed-option-plan.case.json")); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
		t.Errorf("a record was written for a usage error (stat error %v)", err)
	}
}

func TestAnEmailAddressUsedAsARunnerLabelIsNotStoredAsWritten(t *testing.T) {
	recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
	code, stderr := assessWithRecord(t, recordPath,
		"--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", goodRunner(t), "--runner-label", "owner@example.com")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	fields, line := onlyRecord(t, recordPath)
	if strings.Contains(line, "example.com") || !strings.HasPrefix(fields["runner_label"].(string), "sha256:") {
		t.Errorf("runner_label = %v", fields["runner_label"])
	}
}

func TestAdviceIDChosenByTheRunnerIsRecordedOnlyAsADigest(t *testing.T) {
	advice, err := os.ReadFile(examplePath(t, "fixed-option-plan.advice.json"))
	if err != nil {
		t.Fatal(err)
	}
	smuggled := filepath.Join(t.TempDir(), "advice.json")
	rewritten := strings.Replace(string(advice), "adv-acme-export-101-r3", "approve-with-fixtures-because-sandbox-is-down", 1)
	if rewritten == string(advice) {
		t.Fatal("the example advice id changed")
	}
	if err := os.WriteFile(smuggled, []byte(rewritten), 0o600); err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
	runner := fakeRunner(t, "cat >/dev/null; cat '"+smuggled+"'")
	if code, stderr := assessWithRecord(t, recordPath, "--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", runner); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if _, line := onlyRecord(t, recordPath); strings.Contains(line, "sandbox-is-down") {
		t.Errorf("record carries the runner's advice id: %s", line)
	}
}

func TestAdviceThatCouldNotBeDeliveredIsNotRecordedAsAdvice(t *testing.T) {
	recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
	missingDir := filepath.Join(t.TempDir(), "missing", "advice.json")
	code, _ := assessWithRecord(t, recordPath,
		"--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", goodRunner(t), "--out", missingDir)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	fields, _ := onlyRecord(t, recordPath)
	if fields["outcome"] != "output_failed" || fields["advice_valid"] != true {
		t.Errorf("outcome %v, advice_valid %v", fields["outcome"], fields["advice_valid"])
	}
}

func TestUsageIsRecordedForARunnerThatReportsItAndThenFails(t *testing.T) {
	runner := fakeRunner(t, strings.Join([]string{
		"cat >/dev/null",
		`printf '{"input_tokens": 900, "cost_usd": 0.01}' >"$DRAMATURG_USAGE_FILE"`,
		"exit 4",
	}, "\n"))
	recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
	code, _ := assessWithRecord(t, recordPath,
		"--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", runner, "--work-dir", t.TempDir())
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	fields, _ := onlyRecord(t, recordPath)
	if fields["outcome"] != "runner_failed" || fields["input_tokens"] != float64(900) || fields["cost_usd"] != 0.01 {
		t.Errorf("record %v", fields)
	}
}
