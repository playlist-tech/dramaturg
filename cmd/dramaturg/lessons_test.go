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
	"github.com/playlist-tech/dramaturg/internal/lessons"
)

func recommending(caseID string) *format.Advice {
	return &format.Advice{SchemaVersion: "v1", CaseID: caseID, CaseRevision: "r1", Verdict: "recommend", RecommendedOption: "approve"}
}

func lessonInputs(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	results := filepath.Join(dir, "results")
	if err := os.Mkdir(results, 0o700); err != nil {
		t.Fatal(err)
	}
	agreed, disagreed, options := true, false, 2
	for _, result := range []backtest.Result{
		{SchemaVersion: "v1", Scope: "acme", CaseID: "plan-101", CaseRevision: "r1", DecisionKind: "plan_approval", Source: "human", ChosenOption: "send_back", Outcome: "unknown", Status: backtest.StatusExact, Agreed: &disagreed, OptionCount: &options, RunID: "run-101", Advice: recommending("plan-101")},
		{SchemaVersion: "v1", Scope: "acme", CaseID: "plan-102", CaseRevision: "r1", DecisionKind: "plan_approval", Source: "human", ChosenOption: "approve", Outcome: "unknown", Status: backtest.StatusExact, Agreed: &agreed, OptionCount: &options, RunID: "run-102", Advice: recommending("plan-102")},
	} {
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(results, result.CaseID+".result.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	decided := filepath.Join(dir, "decisions.json")
	body := `{"schema_version":"v1","decisions":[` +
		`{"scope":"acme","case_id":"plan-101","case_revision":"r1","source":"human","decided_at":"2026-03-02T09:00:00Z","asked_person_id":"owner-a","option_id":"send_back"},` +
		`{"scope":"acme","case_id":"plan-102","case_revision":"r1","source":"human","decided_at":"2026-03-03T09:00:00Z","asked_person_id":"owner-a","option_id":"approve"}]}`
	if err := os.WriteFile(decided, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return results, decided
}

func TestLessonsPrintsProposalsForReview(t *testing.T) {
	results, decided := lessonInputs(t)
	var out, errOut bytes.Buffer

	if code := run([]string{"lessons", "--results", results, "--decisions", decided}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, &errOut)
	}

	file, err := lessons.Parse(out.Bytes())
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if len(file.Proposals) != 1 {
		t.Fatalf("proposals %+v, want one", file.Proposals)
	}
	p := file.Proposals[0]
	if p.Status != "proposed" || p.PersonID != "owner-a" || p.ChosenOption != "send_back" || len(p.Supporting) != 1 || len(p.Counterexamples) != 1 || p.Examined != 2 {
		t.Errorf("proposal %+v", p)
	}
}

func TestLessonsWritesANewFileAndNeverReplacesOne(t *testing.T) {
	results, decided := lessonInputs(t)
	target := filepath.Join(t.TempDir(), "proposals.json")
	var out, errOut bytes.Buffer

	if code := run([]string{"lessons", "--results", results, "--decisions", decided, "--out", target}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, &errOut)
	}
	written, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lessons.Parse(written); err != nil || out.Len() != 0 {
		t.Fatalf("written file: %v, stdout %q", err, &out)
	}

	playbookFile := filepath.Join(t.TempDir(), "playbook.json")
	approved := []byte(`{"schema_version":"v1","entries":[]}`)
	if err := os.WriteFile(playbookFile, approved, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"lessons", "--results", results, "--decisions", decided, "--out", playbookFile}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1 when the file exists", code)
	}
	kept, err := os.ReadFile(playbookFile)
	if err != nil || !bytes.Equal(kept, approved) {
		t.Errorf("an existing file was changed: %s (%v)", kept, err)
	}
}

func TestLessonsFailsOnInputsItCannotRead(t *testing.T) {
	results, decided := lessonInputs(t)
	for name, args := range map[string][]string{
		"no results":         {"lessons", "--results", t.TempDir(), "--decisions", decided},
		"missing decisions":  {"lessons", "--results", results, "--decisions", filepath.Join(t.TempDir(), "none.json")},
		"decisions not JSON": {"lessons", "--results", results, "--decisions", filepath.Join(results, "plan-101.result.json")},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(args, &out, &errOut); code != 1 || errOut.Len() == 0 || out.Len() != 0 {
				t.Errorf("exit %d, stderr %q, stdout %q", code, &errOut, &out)
			}
		})
	}
}

func TestLessonsUsageErrors(t *testing.T) {
	results, decided := lessonInputs(t)
	for name, args := range map[string][]string{
		"no results flag":   {"lessons", "--decisions", decided},
		"no decisions flag": {"lessons", "--results", results},
		"minimum of zero":   {"lessons", "--results", results, "--decisions", decided, "--min-cases", "0"},
		"extra argument":    {"lessons", "--results", results, "--decisions", decided, "extra"},
		"unknown flag":      {"lessons", "--results", results, "--decisions", decided, "--playbook", "book.json"},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "dramaturg lessons") {
				t.Errorf("exit %d, stderr %q", code, &errOut)
			}
		})
	}
}
