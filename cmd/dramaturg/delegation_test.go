package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/delegation"
)

func delegationInputs(t *testing.T) (recorded, replayed, outcomes string) {
	t.Helper()
	dir := t.TempDir()
	agreed, options := true, 2
	var observed []string
	write := func(name string, count int, live bool) string {
		results := filepath.Join(dir, name)
		if err := os.Mkdir(results, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := range count {
			id := fmt.Sprintf("%s-%d", name, i)
			result := backtest.Result{
				SchemaVersion: "v1", Scope: "acme", CaseID: id, CaseRevision: "r1", DecisionKind: "plan_approval",
				Source: "human", ChosenOption: "approve", Outcome: "unknown", Status: backtest.StatusExact,
				Agreed: &agreed, OptionCount: &options, RecordedAdvice: live, Advice: recommending(id),
			}
			if live {
				result.RunID = "run-" + id
				result.AdviceLead = "1h0m0s"
				observed = append(observed, fmt.Sprintf(`{"scope":"acme","case_id":%q,"case_revision":"r1","decided_at":"2026-03-01T09:00:00Z","signals":[]}`, id))
			}
			data, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(results, id+".result.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return results
	}
	recorded, replayed = write("live", 3, true), write("past", 2, false)
	outcomes = filepath.Join(dir, "outcomes.json")
	body := `{"schema_version":"v1","observed_through":"2026-03-20T09:00:00Z","horizon":"168h","decisions":[` + strings.Join(observed, ",") + `]}`
	if err := os.WriteFile(outcomes, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return recorded, replayed, outcomes
}

func assessed(t *testing.T, args ...string) delegation.Assessment {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := run(append([]string{"delegation"}, args...), &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, &errOut)
	}
	file, err := delegation.Parse(out.Bytes())
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if len(file.Assessments) != 1 {
		t.Fatalf("got %d assessments, want 1\n%s", len(file.Assessments), &out)
	}
	return file.Assessments[0]
}

func TestDelegationSaysNotEnoughEvidenceByDefault(t *testing.T) {
	recorded, replayed, outcomes := delegationInputs(t)

	got := assessed(t, "--results", recorded, "--results", replayed, "--outcomes", outcomes)

	if got.Finding != delegation.FindingNotEnough || got.DraftRule != nil {
		t.Errorf("finding %q with draft %+v; the default thresholds need far more than five decisions", got.Finding, got.DraftRule)
	}
	if got.Prospective.Recommended != 3 || got.Backtest.Recommended != 2 {
		t.Errorf("prospective %+v, backtest %+v", got.Prospective, got.Backtest)
	}
}

func TestDelegationDraftsARuleOnceTheConfiguredThresholdsAreMet(t *testing.T) {
	recorded, replayed, outcomes := delegationInputs(t)

	got := assessed(t, "--results", recorded, "--results", replayed, "--outcomes", outcomes,
		"--min-decisions", "5", "--min-prospective", "3", "--min-agreement", "100", "--min-mature", "3",
		"--audit-sample", "50", "--expires-after", "48h")

	rule := got.DraftRule
	if got.Finding != delegation.FindingSupports || rule == nil {
		t.Fatalf("finding %q, reasons %v", got.Finding, got.Reasons)
	}
	if rule.Status != delegation.StatusDraft || rule.AuditSamplePercent != 50 || rule.ExpiresAfter != "48h" {
		t.Errorf("draft rule %+v", rule)
	}
}

func TestDelegationWithoutOutcomesNeverSupports(t *testing.T) {
	recorded, _, _ := delegationInputs(t)

	got := assessed(t, "--results", recorded, "--min-decisions", "1", "--min-prospective", "1", "--min-mature", "1")

	if got.Finding != delegation.FindingNotEnough || len(got.Reasons) != 1 || got.Reasons[0] != delegation.ReasonOutcomesNotSupplied {
		t.Errorf("finding %q, reasons %v", got.Finding, got.Reasons)
	}
}

func TestDelegationWritesANewFileAndNeverReplacesOne(t *testing.T) {
	recorded, _, _ := delegationInputs(t)
	target := filepath.Join(t.TempDir(), "delegation.json")
	var out, errOut bytes.Buffer

	if code := run([]string{"delegation", "--results", recorded, "--out", target}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, &errOut)
	}
	written, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := delegation.Parse(written); err != nil || out.Len() != 0 {
		t.Fatalf("parse error %v, stdout %q", err, &out)
	}

	if code := run([]string{"delegation", "--results", recorded, "--out", target}, &out, &errOut); code != 1 {
		t.Errorf("exit %d on an existing file, want 1", code)
	}
	after, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(after, written) {
		t.Errorf("the existing file changed (read error %v)", err)
	}
}

func TestDelegationFailures(t *testing.T) {
	recorded, _, _ := delegationInputs(t)
	missing := filepath.Join(t.TempDir(), "absent")
	for name, tc := range map[string]struct {
		args []string
		code int
	}{
		"no results":             {nil, 2},
		"an extra argument":      {[]string{"--results", recorded, "more"}, 2},
		"an unknown flag":        {[]string{"--results", recorded, "--grant"}, 2},
		"a missing directory":    {[]string{"--results", missing}, 1},
		"a missing outcomes":     {[]string{"--results", recorded, "--outcomes", missing}, 1},
		"agreement above 100":    {[]string{"--results", recorded, "--min-agreement", "101"}, 1},
		"an unreadable expiry":   {[]string{"--results", recorded, "--expires-after", "a month"}, 1},
		"the same results twice": {[]string{"--results", recorded, "--results", recorded}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer

			code := run(append([]string{"delegation"}, tc.args...), &out, &errOut)

			if code != tc.code || out.Len() != 0 || errOut.Len() == 0 {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit %d with an error and no output", code, &out, &errOut, tc.code)
			}
		})
	}
}
