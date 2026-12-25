package preflight

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/format"
)

func TestMissingReferencesAndRedactionsRemainSeparateFromUsableSummaries(t *testing.T) {
	const instant = "2026-01-01T00:00:00Z"
	dir, file := dataset(t, []sample{
		{id: "one", asked: instant, decided: instant, choice: "a"},
		{id: "two", asked: instant, decided: instant, choice: "a"},
		{id: "three", asked: instant, decided: instant, choice: "a"},
		{id: "four", asked: instant, decided: instant, choice: "a"},
		{id: "five", asked: instant, decided: instant, choice: "a", source: "automatic"},
		{id: "six", asked: instant},
	})
	for i, summary := range []string{"", "[redacted summary abcdef123456]", "private content"} {
		path := filepath.Join(dir, []string{"00.case.json", "01.case.json", "02.case.json"}[i])
		c, err := format.ReadCaseFile(path)
		if err != nil {
			t.Fatal(err)
		}
		c.Evidence = []format.Evidence{{ID: "review", Label: "Private findings", Ref: "urn:example:review", Summary: summary}, {ID: "item", Label: "Summary", Ref: "urn:example:item", Summary: "This summary cannot replace the review."}}
		writeJSON(t, path, c)
	}
	got, err := Inspect(dir, file, Options{Rules: Requirements{"approval": {"review"}}})
	if err != nil {
		t.Fatal(err)
	}
	g := got.Groups[0]
	check := g.EvidenceCheck
	if check == nil || check.Checked != 6 || check.Covered != 1 || len(check.Requirements) != 1 {
		t.Fatalf("wrong check %+v", check)
	}
	if r := check.Requirements[0]; r.ID != "review" || r.Missing != 3 || r.ReferenceOnly != 1 || r.Redacted != 1 {
		t.Fatalf("wrong requirement %+v", r)
	}
	encoded, err := json.Marshal(got)
	if err != nil || strings.Contains(string(encoded), "abcdef") || strings.Contains(string(encoded), "private") || strings.Contains(string(encoded), "urn:example") {
		t.Fatalf("unsafe output %s %v", encoded, err)
	}
	if g.Baseline.NoHistory != 4 || g.HumanFixed != 4 || g.Automatic != 1 || g.Unmatched != 1 {
		t.Fatalf("evidence check changed scoring: %+v", g)
	}
}
