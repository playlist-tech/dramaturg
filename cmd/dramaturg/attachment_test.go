package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func TestBoundAdviceOnlyValidatesForTheCurrentRecipient(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "1")
	c := examplePath(t, "fixed-option-plan.case.json")
	out := filepath.Join(t.TempDir(), "plan.attachment.json")
	runner := goodRunner(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"assess", "--case", c, "--runner", runner, "--bind-to", "slot-a", "--out", out}, &stdout, &stderr); code != 0 {
		t.Fatalf("assess exit %d: %s", code, stderr.String())
	}
	for _, tc := range []struct {
		key  string
		want int
	}{{"slot-a", 0}, {"slot-b", 1}, {"slot-a", 0}} {
		stderr.Reset()
		if code := run([]string{"validate", "--case", c, "--attachment", out, "--bind-to", tc.key}, &stdout, &stderr); code != tc.want {
			t.Fatalf("validate exit %d, want %d: %s", code, tc.want, stderr.String())
		}
	}
	if stdout.Len() != 0 {
		t.Fatal("unexpected output")
	}
}

func TestBindingKeepsRunIdentityAndOnlyAppliedRules(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "runs.jsonl")
	c := fixturePath(t, "cases/export.case.json")
	runner := fakeRunner(t, `if grep -q "opaque-47" || grep -q "opaque-47" "$DRAMATURG_CASE_FILE"; then exit 7; fi
sh '`+fixturePath(t, "runner.sh")+`'`)
	var stdout, stderr bytes.Buffer
	args := []string{"assess", "--case", c, "--runner", runner, "--work-dir", dir, "--record", log, "--bind-to", "opaque-47", "--playbook", writeBook(t, testBook)}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("assess exit %d: %s", code, stderr.String())
	}
	a, err := attachment.Parse(stdout.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	fields, line := onlyRecord(t, log)
	if fields["run_id"] != a.RunID || fields["playbook_digest"] != a.PlaybookDigest || len(a.PlaybookIDs) != 1 || a.PlaybookIDs[0] != "fixture" || a.CaseDigest == a.InputDigest || a.Advice.ID == "" {
		t.Fatal("missing run, advice or rule identity")
	}
	if strings.Contains(line, "opaque-47") || strings.Contains(line, a.RecipientDigest) || strings.Contains(line, "SHARED_RULE") {
		t.Fatal("recipient or rule in run record")
	}
	original, err := format.ReadCaseFile(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CheckCase(original); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "export.attachment.json")
	if err := os.WriteFile(path, stdout.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	compact, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(dir, "fresh.json")
	if err := os.WriteFile(fresh, compact, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		rule string
		want int
	}{{"LATER_RULE", 0}, {"OTHER_RULE", 0}, {"SHARED_RULE", 1}} {
		book := writeBook(t, strings.Replace(testBook, tc.rule, "UPDATED", 1))
		check := []string{"validate", "--case", fresh, "--attachment", path, "--bind-to", "opaque-47", "--playbook", book}
		if code := run(check, io.Discard, io.Discard); code != tc.want {
			t.Errorf("changed %s: got %d, want %d", tc.rule, code, tc.want)
		}
	}
}

func TestBindingNeverSilentlyFallsBackToPlainAdvice(t *testing.T) {
	c := examplePath(t, "fixed-option-plan.case.json")
	for _, args := range [][]string{
		{"assess", "--case", c, "--runner", "false", "--bind-to", ""},
		{"assess", "--case", c, "--runner", "false", "--bind-to", "*"},
		{"validate", "--case", c, "--attachment", "file"},
		{"validate", "--case", c, "--bind-to", "a"},
		{"validate", "--case", c, "--playbook", "file"},
		{"validate", "--bind-to", "a", "--attachment", "file"},
		{"validate", "--case", c, "--attachment", "", "--bind-to", "a"},
		{"validate", "--case", c, "--attachment", "file", "--bind-to", "a", "--advice", "file"},
	} {
		if got := run(args, io.Discard, io.Discard); got != 2 {
			t.Errorf("%q: exit %d, want 2", args, got)
		}
	}
}

func TestBoundOutputCannotOverwriteACompletedAssessment(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "case.attachment.json")
	args := []string{"assess", "--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", goodRunner(t), "--bind-to", "slot", "--out", out}
	if code := run(args, io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit %d", code)
	}
	info, err := os.Stat(out)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("expected private attachment file")
	}
	original, err := attachment.Read(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"--record", out}} {
		if code := run(append(args, extra...), io.Discard, io.Discard); code != 1 {
			t.Fatalf("exit %d, want 1", code)
		}
		again, err := attachment.Read(out)
		if err != nil || again.RunID != original.RunID {
			t.Fatal("attachment modified")
		}
	}
}

func TestBoundOutputStaysSeparateFromTheRunnerAndLog(t *testing.T) {
	for _, name := range []string{"case.json", "advice.json", "usage.json", "runs.jsonl"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, name)
			args := []string{"assess", "--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", goodRunner(t), "--work-dir", dir, "--record", filepath.Join(dir, "runs.jsonl"), "--bind-to", "slot", "--out", out}
			if code := run(args, io.Discard, io.Discard); code != 1 {
				t.Fatalf("exit %d, want 1", code)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("reserved path written")
			}
		})
	}
}

func TestFutureQuestionRejectedBeforeStartingRunner(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "future.case.json")
	c, err := format.ReadCaseFile(examplePath(t, "fixed-option-plan.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	c.AskedAt = "9999-01-01T00:00:00Z"
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "runs.jsonl")
	marker := filepath.Join(dir, "invoked")
	runner := fakeRunner(t, "touch '"+marker+"'; exit 1")
	code, msg := assessWithRecord(t, log, "--case", path, "--bind-to", "slot", "--runner", runner)
	fields, _ := onlyRecord(t, log)
	if code != 1 || !strings.Contains(msg, "asked_at") || fields["outcome"] != "invalid_case" || fields["runner_invoked"] != false {
		t.Fatalf("exit %d, outcome %v, invoked %v: %s", code, fields["outcome"], fields["runner_invoked"], msg)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("runner started")
	}
}
