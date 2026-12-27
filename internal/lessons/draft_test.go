package lessons

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func advised(results []backtest.Result, set decisions.Set) []backtest.Result {
	for i, r := range results {
		if d, found := set.Find(r.Scope, r.CaseID, r.CaseRevision); found {
			results[i].DecisionDigest = backtest.DecisionDigest(d)
		}
		advice := &format.Advice{Verdict: format.VerdictRecommend, Reason: "The checks passed for " + r.CaseID + "."}
		switch {
		case r.ChosenOption == "":
			advice.RecommendedAnswer = "Ship it on Friday."
		case r.Agreed != nil && *r.Agreed:
			advice.RecommendedOption = r.ChosenOption
		default:
			advice.RecommendedOption = "approve"
		}
		results[i].Advice = advice
	}
	return results
}

func reasonsFor(t *testing.T, stated map[string]string) Reasons {
	t.Helper()
	rows := []map[string]string{}
	for id, reason := range stated {
		rows = append(rows, map[string]string{"scope": "acme", "case_id": id, "case_revision": "r1", "reason": reason})
	}
	data, err := json.Marshal(map[string]any{"schema_version": "v1", "reasons": rows})
	if err != nil {
		t.Fatal(err)
	}
	reasons, err := ParseReasons(data)
	if err != nil {
		t.Fatal(err)
	}
	return reasons
}

func drafting(t *testing.T, stated map[string]string, cases ...past) (Sources, File) {
	t.Helper()
	results, set := history(t, cases...)
	results = advised(results, set)
	file, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}
	return NewSources(results, set, reasonsFor(t, stated)), file
}

func TestTheDraftCaseDescribesOnePersonsDecisionsWithoutNamingThem(t *testing.T) {
	sources, file := drafting(t,
		map[string]string{"c1": "The rollback plan was missing.", "b1": "Too large for one change."},
		past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		past{id: "c2", person: "owner-a", chosen: "send_back", day: "03"},
		past{id: "c3", person: "owner-a", chosen: "approve", day: "04", agreed: true},
		past{id: "c4", person: "owner-a", chosen: "hold", day: "05"},
		past{id: "b1", person: "owner-b", chosen: "send_back", day: "06"},
	)
	var proposal Proposal
	for _, p := range file.Proposals {
		if p.PersonID == "owner-a" && p.ChosenOption == "send_back" {
			proposal = p
		}
	}

	c, stated, err := sources.DraftCase(proposal)
	if err != nil {
		t.Fatal(err)
	}

	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := format.ParseCase(data); err != nil {
		t.Fatalf("the draft case is not a valid case: %v", err)
	}
	if c.DecisionKind != DraftKind || c.Scope != "acme" || c.ID != proposal.ID || len(c.Options) != 0 {
		t.Errorf("case %+v", c)
	}
	var labels []string
	for _, e := range c.Evidence {
		labels = append(labels, e.ID)
	}
	if want := "supporting-1 supporting-2 counterexample-1 counterexample-2"; strings.Join(labels, " ") != want {
		t.Errorf("evidence %v, want %s", labels, want)
	}
	text := string(data)
	if stated != 1 || !strings.Contains(text, "The rollback plan was missing.") || strings.Count(text, "No reason was recorded.") != 3 {
		t.Errorf("stated %d; the case should carry the one stated reason and say three have none:\n%s", stated, text)
	}
	for _, private := range []string{"owner-a", "owner-b", "Too large for one change.", "b1"} {
		if strings.Contains(text, private) {
			t.Errorf("the draft case holds %q, which belongs to a person or to another person's decision", private)
		}
	}
}

func TestAFreeTextDraftCaseShowsWhatWasAdvisedAndWhatThePersonAnswered(t *testing.T) {
	sources, file := drafting(t, nil, past{id: "q1", person: "owner-a", day: "02"})

	c, _, err := sources.DraftCase(file.Proposals[0])
	if err != nil {
		t.Fatal(err)
	}

	if len(c.Evidence) != 1 || !strings.Contains(c.Evidence[0].Summary, "Ship it on Friday.") || !strings.Contains(c.Evidence[0].Summary, "The person answered: free text") {
		t.Errorf("evidence %+v", c.Evidence)
	}
}

func TestTheDraftCaseShowsTheMostRecentDecisionsAndSaysHowManyThereWere(t *testing.T) {
	var cases []past
	for i := 1; i <= 15; i++ {
		cases = append(cases, past{id: fmt.Sprintf("s%02d", i), person: "owner-a", chosen: "send_back", day: fmt.Sprintf("%02d", i)})
	}
	sources, file := drafting(t, nil, cases...)

	c, _, err := sources.DraftCase(file.Proposals[0])
	if err != nil {
		t.Fatal(err)
	}

	if len(c.Evidence) != 12 || !strings.Contains(c.Evidence[0].Label, "2026-03-04") || !strings.Contains(c.Context, "15 supporting decisions were found and the most recent 12 are shown") {
		t.Errorf("%d evidence items, first %q, context %q", len(c.Evidence), c.Evidence[0].Label, c.Context)
	}
}

func TestAProposalIsOnlyBoundWhenEveryShownDecisionCarriesItsDigest(t *testing.T) {
	cases := []past{
		{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		{id: "c2", person: "owner-a", chosen: "approve", day: "03", agreed: true},
	}
	sources, file := drafting(t, nil, cases...)
	if !sources.Bound(file.Proposals[0]) {
		t.Fatal("a proposal whose results all carry a digest is not bound")
	}
	for _, unbound := range []string{"c1", "c2"} {
		results, set := history(t, cases...)
		results = advised(results, set)
		for i := range results {
			if results[i].CaseID == unbound {
				results[i].DecisionDigest = ""
			}
		}

		if NewSources(results, set, nil).Bound(file.Proposals[0]) {
			t.Errorf("bound although the result for %s carries no digest", unbound)
		}
	}
}

func TestTheDraftCaseRevisionFollowsItsEvidence(t *testing.T) {
	history := []past{{id: "c1", person: "owner-a", chosen: "send_back", day: "02"}}
	revision := func(stated map[string]string) string {
		sources, file := drafting(t, stated, history...)
		c, _, err := sources.DraftCase(file.Proposals[0])
		if err != nil {
			t.Fatal(err)
		}
		return c.Revision
	}

	plain, again, explained := revision(nil), revision(nil), revision(map[string]string{"c1": "No rollback plan."})

	if plain == "" || plain != again || plain == explained {
		t.Errorf("revisions %q, %q and with a reason %q", plain, again, explained)
	}
}

func TestADraftCaseNeedsTheResultsTheProposalCameFrom(t *testing.T) {
	_, file := drafting(t, nil, past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"})
	elsewhere, _ := drafting(t, nil, past{id: "c9", person: "owner-a", chosen: "send_back", day: "02"})

	if _, _, err := elsewhere.DraftCase(file.Proposals[0]); err == nil || !strings.Contains(err.Error(), `case "c1"`) {
		t.Errorf("error %v, want the missing case named", err)
	}
}

func TestADraftCaseNeedsARecommendationOnEveryShownResult(t *testing.T) {
	for name, tc := range map[string]struct {
		decision past
		spoil    func(*backtest.Result)
	}{
		"no advice":                     {past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"}, func(r *backtest.Result) { r.Advice = nil }},
		"an abstention":                 {past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"}, func(r *backtest.Result) { r.Advice.Verdict = format.VerdictAbstain }},
		"no recommended option":         {past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"}, func(r *backtest.Result) { r.Advice.RecommendedOption = " " }},
		"no recommended answer":         {past{id: "c1", person: "owner-a", day: "02"}, func(r *backtest.Result) { r.Advice.RecommendedAnswer = "" }},
		"an option where text is asked": {past{id: "c1", person: "owner-a", day: "02"}, func(r *backtest.Result) { r.Advice.RecommendedAnswer, r.Advice.RecommendedOption = "", "approve" }},
	} {
		t.Run(name, func(t *testing.T) {
			results, set := history(t, tc.decision)
			results = advised(results, set)
			file, err := Build(results, set, 1)
			if err != nil {
				t.Fatal(err)
			}
			tc.spoil(&results[0])

			_, _, err = NewSources(results, set, nil).DraftCase(file.Proposals[0])

			if err == nil || !strings.Contains(err.Error(), `case "c1"`) {
				t.Errorf("error %v, want the case with no usable recommendation named", err)
			}
		})
	}
}

func TestADraftIsRecordedOnTheProposalAndSurvivesARoundTrip(t *testing.T) {
	_, file := drafting(t, nil,
		past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		past{id: "c2", person: "owner-a", chosen: "hold", day: "03"},
		past{id: "c3", person: "owner-b", chosen: "hold", day: "04"},
	)
	file.Proposals[0].Drafted(format.Advice{Verdict: format.VerdictRecommend, RecommendedAnswer: " Send back plans with no rollback step. "}, "run-1", 1)
	file.Proposals[1].Drafted(format.Advice{Verdict: format.VerdictAbstain}, "run-2", 0)
	file.Proposals[2].DraftFailed("timeout", "run-3", 0)

	data, err := Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}

	got := []string{back.Proposals[0].Draft.Status, back.Proposals[0].ProposedText, back.Proposals[1].Draft.Status, back.Proposals[1].ProposedText, back.Proposals[2].Draft.Status, back.Proposals[2].Draft.Failure}
	want := []string{DraftDrafted, "Send back plans with no rollback step.", DraftAbstained, "", DraftFailed, "timeout"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q, want %q", got, want)
	}
	for _, p := range back.Proposals {
		if p.Status != StatusProposed {
			t.Errorf("proposal %s has status %q after drafting", p.ID, p.Status)
		}
	}
}

func TestParseRefusesADraftThatContradictsItself(t *testing.T) {
	for name, change := range map[string]func(*Proposal){
		"text with no draft":            func(p *Proposal) { p.ProposedText = "Always send back." },
		"text on an abstention":         func(p *Proposal) { p.ProposedText, p.Draft = "Always send back.", &Draft{Status: DraftAbstained} },
		"a draft with no text":          func(p *Proposal) { p.Draft = &Draft{Status: DraftDrafted} },
		"a failure that did not fail":   func(p *Proposal) { p.Draft = &Draft{Status: DraftAbstained, Failure: "timeout"} },
		"a failed draft with no reason": func(p *Proposal) { p.Draft = &Draft{Status: DraftFailed} },
		"more reasons than cases":       func(p *Proposal) { p.Draft = &Draft{Status: DraftAbstained, StatedReasons: 2} },
		"an unknown status":             func(p *Proposal) { p.Draft = &Draft{Status: "approved"} },
	} {
		t.Run(name, func(t *testing.T) {
			_, file := drafting(t, nil, past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"})
			change(&file.Proposals[0])
			data, err := Marshal(file)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := Parse(data); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestParseReasonsRefusesWhatItCannotAttribute(t *testing.T) {
	row := `{"scope":"acme","case_id":"c1","case_revision":"r1","reason":"No rollback plan."}`
	for name, body := range map[string]string{
		"a repeated decision": `{"schema_version":"v1","reasons":[` + row + `,` + row + `]}`,
		"a blank reason":      `{"schema_version":"v1","reasons":[{"scope":"acme","case_id":"c1","case_revision":"r1","reason":" "}]}`,
		"no scope":            `{"schema_version":"v1","reasons":[{"case_id":"c1","case_revision":"r1","reason":"No rollback plan."}]}`,
		"an unknown field":    `{"schema_version":"v1","reasons":[],"person":"owner-a"}`,
		"another version":     `{"schema_version":"v2","reasons":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseReasons([]byte(body)); err == nil {
				t.Error("accepted")
			}
		})
	}
	if reasons, err := ParseReasons([]byte(`{"schema_version":"v1","reasons":[` + row + `]}`)); err != nil || len(reasons) != 1 {
		t.Errorf("a valid file: %v, %d reasons", err, len(reasons))
	}
}
