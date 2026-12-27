package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/delegation"
)

func personalInputs(t *testing.T, change func([]map[string]string)) []string {
	t.Helper()
	live, replay, outcomes := delegationInputs(t)
	var rows []map[string]string
	for _, id := range []string{"live-0", "live-1", "live-2", "past-0", "past-1"} {
		person := "owner-b"
		if id == "live-1" || id == "past-0" {
			person = "owner-a"
		}
		row := map[string]string{"scope": "acme", "case_id": id, "case_revision": "r1", "source": "human", "option_id": "approve", "decided_at": "2026-03-01T09:00:00Z", "asked_person_id": person}
		if id == "past-1" {
			delete(row, "asked_person_id")
		}
		rows = append(rows, row)
	}
	if change != nil {
		change(rows)
	}
	b, err := json.Marshal(map[string]any{"schema_version": "v1", "decisions": rows})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "decisions.json")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return []string{"delegation", "--results", live, "--results", replay, "--outcomes", outcomes, "--min-decisions", "2", "--min-prospective", "2", "--min-mature", "1", "--decisions", path}
}

func personalReport(t *testing.T, args []string) []byte {
	t.Helper()
	var out, diagnostics bytes.Buffer
	if code := run(args, &out, &diagnostics); code != 0 {
		t.Fatalf("exit %d: %s", code, diagnostics.String())
	}
	if _, err := delegation.Parse(out.Bytes()); err != nil {
		t.Fatalf("parse: %v\n%s", err, out.String())
	}
	return out.Bytes()
}

func TestPersonalDelegationRequiresThePersonsOwnProspectiveEvidence(t *testing.T) {
	args := personalInputs(t, nil)
	pooled := assessed(t, args[1:len(args)-2]...)
	if pooled.DraftRule == nil {
		t.Fatal("pooled control should qualify")
	}
	b := personalReport(t, args)
	var doc struct {
		ByPerson    bool `json:"by_person"`
		Assessments []struct {
			Person      string `json:"asked_person_id"`
			Prospective delegation.Evidence
			Backtest    delegation.Evidence
			Reasons     []string
			Rule        *struct {
				Person string `json:"asked_person_id"`
			} `json:"draft_rule"`
			Outcomes struct{ Clean int } `json:"prospective_agreed_outcomes"`
		}
		Replay struct {
			NoPerson int `json:"no_person"`
		} `json:"backtest_excluded"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || !doc.ByPerson || len(doc.Assessments) != 2 || doc.Replay.NoPerson != 1 {
		t.Fatalf("wrong split %v: %s", err, b)
	}
	a, beta := doc.Assessments[0], doc.Assessments[1]
	if a.Person != "owner-a" || a.Prospective.Recommended != 1 || a.Backtest.Recommended != 1 || a.Outcomes.Clean != 1 || a.Rule != nil || strings.Join(a.Reasons, ",") != "too_few_prospective" {
		t.Fatalf("first person borrowed evidence: %+v", a)
	}
	if beta.Person != "owner-b" || beta.Prospective.Recommended != 2 || beta.Backtest.Recommended != 0 || beta.Outcomes.Clean != 2 || beta.Rule == nil || beta.Rule.Person != "owner-b" {
		t.Fatalf("second person %+v", beta)
	}
}

func TestPersonalDelegationFilterDoesNotExposeOtherPeopleOrFallBack(t *testing.T) {
	args := personalInputs(t, nil)
	one := string(personalReport(t, append(args, "--for-person", "owner-a")))
	if strings.Contains(one, "owner-b") || strings.Contains(one, "draft_rule") || !strings.Contains(one, "too_few_prospective") {
		t.Fatal(one)
	}
	none := string(personalReport(t, append(args, "--for-person", "owner-z")))
	if !strings.Contains(none, `"assessments": []`) || strings.Contains(none, "owner-a") {
		t.Fatal(none)
	}
}

func TestPersonalDelegationRefusesMismatchesEvenOutsideTheFilter(t *testing.T) {
	for field, value := range map[string]string{"case_revision": "r2", "scope": "other", "option_id": "hold", "source": "automatic", "asked_person_id": "private@example.com"} {
		t.Run(field, func(t *testing.T) {
			args := personalInputs(t, func(rows []map[string]string) {
				rows[0][field] = value
				if field == "source" {
					delete(rows[0], "asked_person_id")
				}
			})
			var out, diag bytes.Buffer
			if run(append(args, "--for-person", "owner-a"), &out, &diag) == 0 || out.Len() != 0 || !strings.Contains(diag.String(), "live-0") || strings.Contains(diag.String(), "private@example.com") {
				t.Fatalf("out %s, diagnostic %s", &out, &diag)
			}
		})
	}
}

func TestPersonalDelegationRefusesIncompleteFilters(t *testing.T) {
	args := personalInputs(t, nil)
	for _, suffix := range [][]string{{"--for-person", "owner-a"}, {"--decisions", ""}, {"--decisions", args[len(args)-1], "--for-person", ""}, {"--decisions", args[len(args)-1], "--for-person", "private@example.com"}} {
		var out, diag bytes.Buffer
		if run(append(args[:len(args)-2:len(args)-2], suffix...), &out, &diag) == 0 || out.Len() != 0 || strings.Contains(diag.String(), "private@example.com") {
			t.Fatalf("bad filter: %s %s", &out, &diag)
		}
	}
}

func TestPersonalDelegationRejectsRecipientChangesEvenWhenTheOptionMatches(t *testing.T) {
	args := personalInputs(t, nil)
	path := args[len(args)-1]
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	set, err := decisions.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	d, found := set.Find("acme", "live-0", "r1")
	if !found {
		t.Fatal("missing decision")
	}
	resultPath := filepath.Join(args[2], "live-0.result.json")
	raw, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatal(err)
	}
	var result backtest.Result
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	result.DecisionDigest = backtest.DecisionDigest(d)
	raw, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(resultPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := delegation.Parse(personalReport(t, args))
	if err != nil || doc.LegacyDecisions != 3 {
		t.Fatalf("legacy count %d, err %v", doc.LegacyDecisions, err)
	}
	doc.Assessments[1].DraftRule.AskedPersonID = "owner-a"
	changed, err := delegation.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := delegation.Parse(changed); err == nil {
		t.Fatal("draft crossed people")
	}
	if err := os.WriteFile(path, bytes.Replace(data, []byte("owner-b"), []byte("owner-c"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if run(args, &out, &diag) == 0 || out.Len() != 0 || !strings.Contains(diag.String(), "live-0") {
		t.Fatalf("reassigned decision accepted: %s %s", &out, &diag)
	}
}
