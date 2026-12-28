package lessons

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
)

type past struct {
	id, person, chosen, day string
	agreed                  bool
	source                  string
	options                 int
	unscored                bool
	counterfactual          bool
	undecided               bool
	unrecorded              bool
	unscoped                bool
	decidedAs               string
	decidedBy               string
}

func history(t *testing.T, cases ...past) ([]backtest.Result, decisions.Set) {
	t.Helper()
	var results []backtest.Result
	var decided []map[string]any
	for _, c := range cases {
		source := c.source
		if source == "" {
			source = "human"
		}
		agreed := c.agreed
		r := backtest.Result{
			SchemaVersion: format.SchemaVersionV1, Scope: "acme", DecisionKind: "plan_approval", CaseID: c.id, CaseRevision: "r1",
			Source: source, ChosenOption: c.chosen, Status: backtest.StatusExact, Agreed: &agreed, Counterfactual: c.counterfactual,
		}
		if c.chosen == "" {
			r.Status = backtest.StatusJudged
		}
		if c.unscored {
			r.Status, r.Agreed = backtest.StatusAbstained, nil
		}
		options := c.options
		if options == 0 && c.chosen != "" {
			options = 2
		}
		if options < 0 {
			options = 0
		}
		if !c.unrecorded {
			r.OptionCount = &options
		}
		if c.unscoped {
			r.Scope = ""
		}
		results = append(results, r)
		if c.undecided {
			continue
		}
		if c.decidedBy != "" {
			source = c.decidedBy
		}
		d := map[string]any{
			"scope": r.Scope, "case_id": c.id, "case_revision": "r1", "source": source,
			"decided_at": fmt.Sprintf("2026-03-%sT09:00:00Z", c.day),
		}
		if r.Scope == "" {
			delete(d, "scope")
		}
		if c.person != "" && source == "human" {
			d["asked_person_id"] = c.person
		}
		if c.decidedAs != "" {
			d["option_id"] = c.decidedAs
		} else if c.chosen != "" {
			d["option_id"] = c.chosen
		} else {
			d["answer"] = "free text"
		}
		decided = append(decided, d)
	}
	data, err := json.Marshal(map[string]any{"schema_version": "v1", "decisions": decided})
	if err != nil {
		t.Fatal(err)
	}
	set, err := decisions.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return results, set
}

func ids(refs []CaseRef) []string {
	out := []string{}
	for _, ref := range refs {
		out = append(out, ref.CaseID)
	}
	return out
}

func TestADisagreementBecomesAProposalWithItsSupportAndCounterexamples(t *testing.T) {
	results, set := history(t,
		past{id: "c3", person: "owner-a", chosen: "send_back", day: "05"},
		past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		past{id: "c2", person: "owner-a", chosen: "approve", day: "03", agreed: true},
		past{id: "c4", person: "owner-a", chosen: "send_back", day: "06", agreed: true},
		past{id: "c5", person: "owner-b", chosen: "approve", day: "07", agreed: true},
	)

	file, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}

	if len(file.Proposals) != 1 {
		t.Fatalf("proposals %+v, want one", file.Proposals)
	}
	p := file.Proposals[0]
	if p.Status != StatusProposed || p.Scope != "acme" || p.DecisionKind != "plan_approval" || p.PersonID != "owner-a" || p.ChosenOption != "send_back" {
		t.Errorf("proposal %+v", p)
	}
	if got := ids(p.Supporting); !reflect.DeepEqual(got, []string{"c1", "c3"}) {
		t.Errorf("supporting %v, want the disagreements oldest first", got)
	}
	if got := ids(p.Counterexamples); !reflect.DeepEqual(got, []string{"c2"}) {
		t.Errorf("counterexamples %v, want the case the same person decided the other way", got)
	}
	if p.Examined != 4 || p.AlreadyAgreed != 1 {
		t.Errorf("examined %d already agreed %d, want 4 and 1", p.Examined, p.AlreadyAgreed)
	}
	if p.Earliest != "2026-03-02T09:00:00Z" || p.Latest != "2026-03-05T09:00:00Z" {
		t.Errorf("dates %s to %s", p.Earliest, p.Latest)
	}
}

func TestAProposalWithNoCounterexamplesStillSaysHowManyCasesWereExamined(t *testing.T) {
	results, set := history(t,
		past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		past{id: "c2", person: "owner-a", chosen: "send_back", day: "03", agreed: true},
	)

	file, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}

	p := file.Proposals[0]
	if len(p.Counterexamples) != 0 || p.Examined != 2 {
		t.Errorf("counterexamples %v examined %d, want none found among 2", p.Counterexamples, p.Examined)
	}
	data, err := Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"counterexamples": []`) {
		t.Errorf("an empty counterexample list is not written out:\n%s", data)
	}
}

func TestEachPersonGetsTheirOwnProposal(t *testing.T) {
	results, set := history(t,
		past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		past{id: "c2", person: "owner-b", chosen: "send_back", day: "03"},
		past{id: "c3", person: "owner-b", chosen: "approve", day: "04", agreed: true},
	)

	file, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}

	if len(file.Proposals) != 2 || file.Proposals[0].PersonID != "owner-a" || file.Proposals[1].PersonID != "owner-b" {
		t.Fatalf("proposals %+v, want one for each person", file.Proposals)
	}
	if a, b := file.Proposals[0], file.Proposals[1]; a.ID == b.ID || a.Examined != 1 || b.Examined != 2 {
		t.Errorf("one person's cases counted for another: %+v and %+v", a, b)
	}
}

func TestOnlyConsideredHumanDecisionsWithAComparisonAreEvidence(t *testing.T) {
	results, set := history(t,
		past{id: "kept", person: "owner-a", chosen: "send_back", day: "02"},
		past{id: "auto", person: "owner-a", chosen: "send_back", day: "03", source: "automatic"},
		past{id: "forced", person: "owner-a", chosen: "send_back", day: "04", options: 1},
		past{id: "optionless", person: "owner-a", chosen: "send_back", day: "04", options: -1},
		past{id: "abstained", person: "owner-a", chosen: "send_back", day: "05", unscored: true},
		past{id: "simulated", person: "owner-a", chosen: "send_back", day: "06", counterfactual: true},
		past{id: "anonymous", chosen: "send_back", day: "07"},
		past{id: "undecided", person: "owner-a", chosen: "send_back", undecided: true},
		past{id: "unrecorded", person: "owner-a", chosen: "send_back", day: "08", unrecorded: true},
		past{id: "unscoped", person: "owner-a", chosen: "send_back", day: "09", unscoped: true},
	)

	file, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}

	if len(file.Proposals) != 1 || !reflect.DeepEqual(ids(file.Proposals[0].Supporting), []string{"kept"}) {
		t.Fatalf("proposals %+v, want only the considered human decision", file.Proposals)
	}
	want := Skipped{Counterfactual: 1, NotHuman: 1, NoComparison: 1, NoScope: 1, SingleOption: 2, OptionsNotRecorded: 1, NoDecision: 1, NoPerson: 1}
	if file.Skipped != want {
		t.Errorf("skipped %+v, want %+v", file.Skipped, want)
	}
}

func TestProposalsBelowTheMinimumAreCountedAndLeftOut(t *testing.T) {
	results, set := history(t,
		past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		past{id: "c2", person: "owner-b", chosen: "send_back", day: "03"},
		past{id: "c3", person: "owner-b", chosen: "send_back", day: "04"},
	)

	file, err := Build(results, set, 2)
	if err != nil {
		t.Fatal(err)
	}

	if len(file.Proposals) != 1 || file.Proposals[0].PersonID != "owner-b" || file.BelowMinimum != 1 || file.MinCases != 2 {
		t.Errorf("file %+v, want one proposal and one below the minimum of 2", file)
	}
}

func TestFreeTextDisagreementsAreProposedWithoutCounterexamples(t *testing.T) {
	results, set := history(t,
		past{id: "c1", person: "owner-a", day: "02"},
		past{id: "c2", person: "owner-a", day: "03", agreed: true},
	)

	file, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}

	p := file.Proposals[0]
	if p.ChosenOption != "" || !reflect.DeepEqual(ids(p.Supporting), []string{"c1"}) || len(p.Counterexamples) != 0 || p.AlreadyAgreed != 1 || p.Examined != 2 {
		t.Errorf("proposal %+v", p)
	}
}

func TestTheSameHistoryGivesTheSameFile(t *testing.T) {
	cases := []past{
		{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		{id: "c2", person: "owner-a", chosen: "hold", day: "03"},
		{id: "c3", person: "owner-b", chosen: "send_back", day: "04"},
	}
	results, set := history(t, cases...)
	first, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}
	reversed, _ := history(t, cases[2], cases[1], cases[0])
	second, err := Build(reversed, set, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("order of results changed the file:\n%+v\n%+v", first, second)
	}
}

func TestAWrittenFileReadsBackAndIsNotAPlaybook(t *testing.T) {
	results, set := history(t,
		past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		past{id: "c2", person: "owner-a", chosen: "approve", day: "03", agreed: true},
	)
	file, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}
	data, err := Marshal(file)
	if err != nil {
		t.Fatal(err)
	}

	back, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, file) {
		t.Errorf("read back %+v, want %+v", back, file)
	}
	if _, err := playbook.Parse(data); err == nil {
		t.Error("a file of proposals loaded as a playbook")
	}
}

func TestParseRefusesAFileThatContradictsItself(t *testing.T) {
	results, set := history(t,
		past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"},
		past{id: "c2", person: "owner-a", chosen: "send_back", day: "05"},
	)
	file, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*File){
		"fewer examined than listed": func(f *File) { f.Proposals[0].Examined = 1 },
		"latest before earliest":     func(f *File) { f.Proposals[0].Latest = "2026-03-01T09:00:00Z" },
		"duplicate id":               func(f *File) { f.Proposals = append(f.Proposals, f.Proposals[0]) },
		"approved status":            func(f *File) { f.Proposals[0].Status = "approved" },
		"negative count":             func(f *File) { f.Skipped.NoPerson = -1 },
		"no minimum":                 func(f *File) { f.MinCases = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			changed := file
			changed.Proposals = append([]Proposal{}, file.Proposals...)
			change(&changed)
			data, err := Marshal(changed)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Parse(data); err == nil {
				t.Errorf("accepted:\n%s", data)
			}
		})
	}
}

func TestAnApprovedLessonDoesNotReachTheCasesItWasLearnedFrom(t *testing.T) {
	results, set := history(t, past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"})
	file, err := Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}
	p := file.Proposals[0]
	book, err := playbook.Parse([]byte(`{"schema_version":"v1","entries":[{"id":"` + p.ID +
		`","rule":"Send back a plan with no rollback step.","scope":"acme","status":"approved","approved_at":"2026-03-10T09:00:00Z"}]}`))
	if err != nil {
		t.Fatal(err)
	}

	learnedFrom, err := book.Apply(format.Case{Scope: "acme", DecisionKind: "plan_approval", AskedAt: p.Latest}, playbook.Historical)
	if err != nil {
		t.Fatal(err)
	}
	later, err := book.Apply(format.Case{Scope: "acme", DecisionKind: "plan_approval", AskedAt: "2026-03-11T09:00:00Z"}, playbook.Historical)
	if err != nil {
		t.Fatal(err)
	}

	if len(learnedFrom.Playbook) != 0 || len(later.Playbook) != 1 {
		t.Errorf("entries on the case it was learned from: %d, on a later case: %d; want 0 and 1", len(learnedFrom.Playbook), len(later.Playbook))
	}
}

func TestADecisionsFileThatDoesNotMatchTheResultsIsRefused(t *testing.T) {
	for name, changed := range map[string]past{
		"another option": {id: "c1", person: "owner-a", chosen: "send_back", day: "02", decidedAs: "approve"},
		"another source": {id: "c1", person: "owner-a", chosen: "send_back", day: "02", decidedBy: "automatic"},
	} {
		t.Run(name, func(t *testing.T) {
			results, set := history(t, changed, past{id: "c2", person: "owner-a", chosen: "send_back", day: "03"})

			file, err := Build(results, set, 1)

			if err == nil || !strings.Contains(err.Error(), `case "c1"`) || len(file.Proposals) != 0 {
				t.Errorf("error %v, proposals %+v; want the mismatched case refused by name", err, file.Proposals)
			}
		})
	}
}

func TestAResultBoundToAnotherPersonsDecisionIsRefused(t *testing.T) {
	scored := past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"}
	_, original := history(t, scored)
	decision, _ := original.Find("acme", "c1", "r1")
	for name, tc := range map[string]struct {
		later   past
		refused bool
	}{
		"the same decision": {scored, false},
		"another recipient": {past{id: "c1", person: "owner-b", chosen: "send_back", day: "02"}, true},
		"another time":      {past{id: "c1", person: "owner-a", chosen: "send_back", day: "03"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			results, set := history(t, tc.later)
			results[0].DecisionDigest = backtest.DecisionDigest(decision)

			file, err := Build(results, set, 1)

			if refused := err != nil; refused != tc.refused || (refused && (!strings.Contains(err.Error(), `case "c1"`) || len(file.Proposals) != 0)) {
				t.Errorf("error %v, proposals %+v; want refused %v", err, file.Proposals, tc.refused)
			}
		})
	}
}

func TestADecisionWithTwoResultsIsRefusedSoItCannotCountTwice(t *testing.T) {
	results, set := history(t, past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"})

	file, err := Build(append(results, results[0]), set, 2)

	if err == nil || !strings.Contains(err.Error(), `case "c1"`) || len(file.Proposals) != 0 {
		t.Errorf("error %v, proposals %+v; want the repeated case refused by name", err, file.Proposals)
	}
}

func TestASecondResultForADecisionIsRefusedEvenWhenItWouldBeSkipped(t *testing.T) {
	results, set := history(t, past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"})
	one := 1
	for name, change := range map[string]func(*backtest.Result){
		"one allowed option":  func(r *backtest.Result) { r.OptionCount = &one },
		"an automatic source": func(r *backtest.Result) { r.Source = "automatic" },
		"a failed run":        func(r *backtest.Result) { r.Status, r.Agreed = backtest.StatusFailed, nil },
	} {
		t.Run(name, func(t *testing.T) {
			second := results[0]
			change(&second)

			_, err := Build([]backtest.Result{results[0], second}, set, 1)

			if err == nil || !strings.Contains(err.Error(), `case "c1"`) {
				t.Errorf("error %v; a skipped copy could still supply the evidence shown for the counted decision", err)
			}
		})
	}
}

func TestResultsWithNoIdentityMayRepeat(t *testing.T) {
	results, set := history(t, past{id: "c1", person: "owner-a", chosen: "send_back", day: "02"})
	unreadable := backtest.Result{SchemaVersion: format.SchemaVersionV1, Status: backtest.StatusFailed, Failure: "invalid_case"}

	file, err := Build(append(results, unreadable, unreadable), set, 1)

	if err != nil || len(file.Proposals) != 1 || file.Skipped.NotHuman != 2 {
		t.Errorf("error %v, %d proposals, skipped %+v; two results for unreadable cases should be skipped, not refused", err, len(file.Proposals), file.Skipped)
	}
}

func TestBuildRefusesAMinimumBelowOne(t *testing.T) {
	if _, err := Build(nil, decisions.Set{}, 0); err == nil {
		t.Error("accepted a minimum of 0")
	}
}

func TestRoutedAnswerCannotTeachTheRecipientsPlaybook(t *testing.T) {
	results, set := history(t, past{id: "one", day: "01", person: "owner", chosen: "wait"})
	if err := json.Unmarshal([]byte(`{"resolved_via":"routed","resolved_by":"person"}`), &results[0]); err != nil {
		t.Fatal(err)
	}
	file, err := Build(results, set, 1)
	if err != nil || len(file.Proposals) != 0 || file.Skipped.Routed != 1 {
		t.Fatalf("routed proposal: %+v %v", file, err)
	}
}
