package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateCommandAcceptsCheckedInExamplesIndividuallyAndPaired(t *testing.T) {
	examplesDir := filepath.Join("..", "..", "examples")
	casePath := filepath.Join(examplesDir, "fixed-option-plan.case.json")
	advicePath := filepath.Join(examplesDir, "fixed-option-plan.advice.json")

	for _, args := range [][]string{
		{"validate", "--case", casePath},
		{"validate", "--advice", advicePath},
		{"validate", "--case", casePath, "--advice", advicePath},
	} {
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr)
		if code != 0 || stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("args %v: exit %d, stdout %q, stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestValidateCommandReportsFieldNameOnSchemaCrossFileAndReadFailures(t *testing.T) {
	dir := t.TempDir()
	casePath := filepath.Join(dir, "case.json")
	badCasePath := filepath.Join(dir, "bad-case.json")
	staleAdvicePath := filepath.Join(dir, "stale-advice.json")

	if err := os.WriteFile(casePath, []byte(`{
		"schema_version": "v1",
		"id": "case-1",
		"revision": "rev-2",
		"decision_kind": "plan_approval",
		"question": "Approve?",
		"options": [{"id": "approve", "label": "Approve"}],
		"evidence": []
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badCasePath, []byte(`{
		"schema_version": "v1",
		"id": "case-1",
		"revision": "rev-2",
		"decision_kind": "plan_approval",
		"evidence": []
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staleAdvicePath, []byte(`{
		"schema_version": "v1",
		"case_id": "case-1",
		"case_revision": "rev-1",
		"verdict": "recommend",
		"recommended_option": "approve",
		"reason": "Matches criteria.",
		"confidence": "high"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"validate", "--case", badCasePath}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "question") {
		t.Fatalf("expected exit 1 naming question, got exit %d stderr %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"validate", "--case", casePath, "--advice", staleAdvicePath}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "case_revision") {
		t.Fatalf("expected exit 1 naming case_revision, got exit %d stderr %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"validate", "--case", filepath.Join(dir, "missing.json")}, &stdout, &stderr); code != 1 || stderr.Len() == 0 {
		t.Fatalf("expected exit 1 on missing file, got exit %d stderr %q", code, stderr.String())
	}
}

func TestValidateCommandRejectsMissingTargetFlagsWithUsageExitCode(t *testing.T) {
	examplesDir := filepath.Join("..", "..", "examples")
	casePath := filepath.Join(examplesDir, "fixed-option-plan.case.json")
	advicePath := filepath.Join(examplesDir, "fixed-option-plan.advice.json")

	for _, args := range [][]string{
		{"validate"},
		{"validate", "positional.json"},
		{"validate", "--unknown", "file.json"},
		{"validate", "--case", ""},
		{"validate", "--advice", ""},
		{"validate", "--case", "   "},
		{"validate", "--case", "", "--advice", advicePath},
		{"validate", "--case", casePath, "--advice", ""},
	} {
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("args %v: expected exit 2 with stderr usage, got exit %d stdout %q stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
}
