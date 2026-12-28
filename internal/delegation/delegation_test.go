package delegation

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
	"github.com/playlist-tech/dramaturg/internal/report"
)

var strict = Thresholds{
	MinDecisions: 6, MinProspective: 4, MinAgreementPercent: 75, MinMature: 3, MaxAdverse: 0,
	AuditSamplePercent: 25, ExpiresAfter: "240h",
}

type shape struct {
	recorded, simulated     bool
	advised, chosen, source string
	kind                    string
	options                 int
	abstained, unscored     bool
	unrecorded, unscoped    bool
	noLead                  bool
}

func decided(prefix string, count int, s shape) []backtest.Result {
	var results []backtest.Result
	for i := range count {
		r := backtest.Result{
			SchemaVersion: "v1", CaseID: fmt.Sprintf("%s-%d", prefix, i), CaseRevision: "r1", Scope: "acme",
			DecisionKind: orElse(s.kind, "plan_approval"), Source: orElse(s.source, "human"), ChosenOption: s.chosen,
			RecordedAdvice: s.recorded, Counterfactual: s.simulated, Status: backtest.StatusExact,
		}
		if s.recorded && !s.noLead {
			r.AdviceLead = "1h0m0s"
		}
		options := s.options
		if options == 0 {
			options = 2
		}
		if options < 0 {
			options = 0
		}
		if !s.unrecorded {
			r.OptionCount = &options
		}
		if s.unscoped {
			r.Scope = ""
		}
		switch {
		case s.abstained:
			r.Advice = &format.Advice{Verdict: format.VerdictAbstain}
		default:
			r.Advice = &format.Advice{Verdict: format.VerdictRecommend, RecommendedOption: s.advised}
		}
		if !s.abstained && !s.unscored && s.chosen != "" {
			agreed := s.advised == s.chosen
			r.Agreed = &agreed
		}
		results = append(results, r)
	}
	return results
}

func orElse(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func observed(t *testing.T, clean, pending, adverse []backtest.Result) *report.Outcomes {
	t.Helper()
	var rows []map[string]any
	add := func(results []backtest.Result, decidedAt string, signals []map[string]string) {
		for _, r := range results {
			rows = append(rows, map[string]any{
				"scope": r.Scope, "case_id": r.CaseID, "case_revision": r.CaseRevision,
				"decided_at": decidedAt, "signals": signals,
			})
		}
	}
	add(clean, "2026-03-01T09:00:00Z", []map[string]string{})
	add(pending, "2026-03-19T09:00:00Z", []map[string]string{})
	add(adverse, "2026-03-01T09:00:00Z", []map[string]string{{"kind": "reverted", "observed_at": "2026-03-02T09:00:00Z"}})
	data, err := json.Marshal(map[string]any{
		"schema_version": "v1", "observed_through": "2026-03-20T09:00:00Z", "horizon": "168h", "decisions": rows,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "outcomes.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	outcomes, err := report.ReadOutcomes(path)
	if err != nil {
		t.Fatal(err)
	}
	return &outcomes
}

func only(t *testing.T, file File, err error) Assessment {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if len(file.Assessments) != 1 {
		t.Fatalf("got %d assessments, want 1: %+v", len(file.Assessments), file.Assessments)
	}
	return file.Assessments[0]
}

var (
	approving = shape{recorded: true, advised: "approve", chosen: "approve"}
	replayed  = shape{advised: "approve", chosen: "approve"}
)

func TestEvidenceThatMeetsEveryThresholdSupportsDelegationWithADraftRule(t *testing.T) {
	recorded := decided("live", 4, approving)
	results := slices.Concat(recorded, decided("past", 2, replayed))

	file, err := Assess(results, observed(t, recorded, nil, nil), strict)
	got := only(t, file, err)

	if got.Finding != FindingSupports || len(got.Reasons) != 0 {
		t.Fatalf("finding %q, reasons %v; want delegation supported", got.Finding, got.Reasons)
	}
	if got.Prospective != (Evidence{4, 4, 0}) || got.Backtest != (Evidence{2, 2, 0}) {
		t.Errorf("prospective %+v, backtest %+v", got.Prospective, got.Backtest)
	}
	if want := (report.OutcomeCounts{Decisions: 4, Clean: 4}); *got.AgreedOutcomes != want {
		t.Errorf("outcomes %+v, want %+v", *got.AgreedOutcomes, want)
	}
	rule := got.DraftRule
	if rule == nil || rule.Status != StatusDraft || rule.Scope != "acme" || rule.DecisionKind != "plan_approval" || rule.RecommendedOption != "approve" {
		t.Fatalf("draft rule %+v", rule)
	}
	if rule.ExpiresAfter != "240h" || rule.AuditSamplePercent != 25 || len(rule.Conditions) == 0 || len(rule.Limits) == 0 || len(rule.RestoreReviewWhen) == 0 {
		t.Errorf("draft rule lacks an expiry, a sample rate, conditions, limits or restore conditions: %+v", rule)
	}
}

func TestTheAnswerStaysNotEnoughEvidenceUntilEveryThresholdIsMet(t *testing.T) {
	live := func(n int) []backtest.Result { return decided("live", n, approving) }
	against := func(n int) []backtest.Result {
		return decided("against", n, shape{recorded: true, advised: "approve", chosen: "send_back"})
	}
	for name, tc := range map[string]struct {
		results []backtest.Result
		follow  func(t *testing.T, results []backtest.Result) *report.Outcomes
		want    []string
	}{
		"too few decisions": {
			results: live(5),
			follow:  func(t *testing.T, r []backtest.Result) *report.Outcomes { return observed(t, r, nil, nil) },
			want:    []string{ReasonTooFewDecisions},
		},
		"too few prospective decisions": {
			results: slices.Concat(live(3), decided("past", 3, replayed)),
			follow:  func(t *testing.T, r []backtest.Result) *report.Outcomes { return observed(t, r[:3], nil, nil) },
			want:    []string{ReasonTooFewProspective},
		},
		"agreement below the threshold": {
			results: slices.Concat(live(4), against(2)),
			follow:  func(t *testing.T, r []backtest.Result) *report.Outcomes { return observed(t, r[:4], nil, nil) },
			want:    []string{ReasonAgreementBelow, ReasonProspectiveAgreementBelow},
		},
		"backtest evidence only": {
			results: decided("past", 8, replayed),
			follow:  func(t *testing.T, r []backtest.Result) *report.Outcomes { return observed(t, r, nil, nil) },
			want:    []string{ReasonNoProspectiveEvidence, ReasonOutcomesImmature},
		},
		"backtest disagreement lowers agreement": {
			results: slices.Concat(live(4), decided("past", 4, shape{advised: "approve", chosen: "send_back"})),
			follow:  func(t *testing.T, r []backtest.Result) *report.Outcomes { return observed(t, r[:4], nil, nil) },
			want:    []string{ReasonAgreementBelow},
		},
		"immature outcomes": {
			results: live(6),
			follow:  func(t *testing.T, r []backtest.Result) *report.Outcomes { return observed(t, r[:2], r[2:], nil) },
			want:    []string{ReasonOutcomesImmature},
		},
		"outcomes never observed": {
			results: live(6),
			follow:  func(t *testing.T, r []backtest.Result) *report.Outcomes { return observed(t, r[:2], nil, nil) },
			want:    []string{ReasonOutcomesImmature},
		},
		"an adverse outcome": {
			results: live(6),
			follow:  func(t *testing.T, r []backtest.Result) *report.Outcomes { return observed(t, r[:5], nil, r[5:]) },
			want:    []string{ReasonAdverseOutcomes},
		},
		"an adverse outcome is not a mature one": {
			results: live(6),
			follow:  func(t *testing.T, r []backtest.Result) *report.Outcomes { return observed(t, r[:2], r[3:], r[2:3]) },
			want:    []string{ReasonOutcomesImmature, ReasonAdverseOutcomes},
		},
		"outcomes not supplied": {
			results: live(6),
			follow:  func(*testing.T, []backtest.Result) *report.Outcomes { return nil },
			want:    []string{ReasonOutcomesNotSupplied},
		},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := Assess(tc.results, tc.follow(t, tc.results), strict)
			got := only(t, file, err)

			if got.Finding != FindingNotEnough || !reflect.DeepEqual(got.Reasons, tc.want) || got.DraftRule != nil {
				t.Errorf("finding %q, reasons %v, draft %+v; want not enough evidence for %v and no draft", got.Finding, got.Reasons, got.DraftRule, tc.want)
			}
		})
	}
}

func TestAnAllowedAdverseOutcomeDoesNotCountAsAClosedFollowUpWindow(t *testing.T) {
	lenient := Thresholds{MinDecisions: 1, MinProspective: 1, MinAgreementPercent: 100, MinMature: 1, MaxAdverse: 1, AuditSamplePercent: 25, ExpiresAfter: "240h"}
	recorded := decided("live", 1, approving)

	file, err := Assess(recorded, observed(t, nil, nil, recorded), lenient)
	got := only(t, file, err)

	if got.Finding != FindingNotEnough || !reflect.DeepEqual(got.Reasons, []string{ReasonOutcomesImmature}) {
		t.Errorf("finding %q, reasons %v; an adverse outcome within the limit must not stand in for a closed window", got.Finding, got.Reasons)
	}
}

func TestDecisionsThatAreNotEvidenceAreLeftOutAndCounted(t *testing.T) {
	results := slices.Concat(
		decided("auto", 1, shape{recorded: true, advised: "approve", chosen: "approve", source: "automatic"}),
		decided("unknown", 1, shape{recorded: true, advised: "approve", chosen: "approve", source: "imported"}),
		decided("unscoped", 1, shape{recorded: true, advised: "approve", chosen: "approve", unscoped: true}),
		decided("single", 1, shape{recorded: true, advised: "approve", chosen: "approve", options: 1}),
		decided("none", 1, shape{recorded: true, advised: "approve", chosen: "approve", options: -1}),
		decided("late", 1, shape{recorded: true, advised: "approve", chosen: "approve", noLead: true}),
		decided("text", 1, shape{recorded: true}),
		decided("unrecorded", 1, shape{recorded: true, advised: "approve", chosen: "approve", unrecorded: true}),
		decided("abstained", 1, shape{recorded: true, chosen: "approve", abstained: true}),
		decided("unscored", 1, shape{recorded: true, advised: "approve", chosen: "approve", unscored: true}),
		decided("past-single", 2, shape{advised: "approve", chosen: "approve", options: 1}),
		decided("simulated", 3, shape{simulated: true, recorded: true, advised: "approve", chosen: "approve"}),
	)

	file, err := Assess(results, nil, strict)
	if err != nil {
		t.Fatal(err)
	}

	want := Excluded{NotHuman: 1, UnknownSource: 1, NoScope: 1, SingleOption: 2, FreeText: 1, OptionsNotRecorded: 1, Abstained: 1, NoComparison: 1, NoAdviceLead: 1}
	if file.ProspectiveExcluded != want || file.BacktestExcluded != (Excluded{SingleOption: 2}) || file.Counterfactual != 3 {
		t.Errorf("prospective %+v, backtest %+v, counterfactual %d", file.ProspectiveExcluded, file.BacktestExcluded, file.Counterfactual)
	}
	if len(file.Assessments) != 0 {
		t.Errorf("excluded decisions produced assessments: %+v", file.Assessments)
	}
}

func TestABacktestOfADecisionWithRecordedAdviceIsNotCountedTwice(t *testing.T) {
	recorded := decided("live", 4, approving)
	again := decided("live", 4, shape{advised: "approve", chosen: "approve"})

	file, err := Assess(slices.Concat(again, recorded), nil, strict)
	got := only(t, file, err)

	if got.Prospective.Recommended != 4 || got.Backtest.Recommended != 0 || file.BacktestAlsoRecorded != 4 {
		t.Errorf("prospective %+v, backtest %+v, also recorded %d", got.Prospective, got.Backtest, file.BacktestAlsoRecorded)
	}
}

func TestARepeatedResultIsRefused(t *testing.T) {
	for name, s := range map[string]shape{"recorded": approving, "backtest": replayed} {
		t.Run(name, func(t *testing.T) {
			once := decided("case", 1, s)

			_, err := Assess(slices.Concat(once, once), nil, strict)

			if err == nil || !strings.Contains(err.Error(), `case "case-0"`) {
				t.Errorf("error %v, want the repeated case refused by name", err)
			}
		})
	}
}

func TestEachRecommendedOptionIsAssessedApartInAStableOrder(t *testing.T) {
	results := slices.Concat(
		decided("b", 2, shape{recorded: true, advised: "send_back", chosen: "send_back"}),
		decided("a", 2, approving),
		decided("c", 2, shape{recorded: true, advised: "approve", chosen: "approve", kind: "merge"}),
	)
	reversed := slices.Clone(results)
	slices.Reverse(reversed)

	first, err := Assess(results, nil, strict)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Assess(reversed, nil, strict)
	if err != nil {
		t.Fatal(err)
	}

	var order []string
	for _, a := range first.Assessments {
		order = append(order, a.DecisionKind+"/"+a.RecommendedOption)
	}
	if want := []string{"merge/approve", "plan_approval/approve", "plan_approval/send_back"}; !reflect.DeepEqual(order, want) {
		t.Errorf("order %v, want %v", order, want)
	}
	if !reflect.DeepEqual(first, second) {
		t.Error("the order of the results changed the assessment")
	}
}

func TestTheWrittenFileReadsBackAndIsNotAPlaybook(t *testing.T) {
	recorded := decided("live", 6, approving)
	results := slices.Concat(recorded, decided("other", 2, shape{recorded: true, advised: "send_back", chosen: "approve"}))
	file, err := Assess(results, observed(t, recorded, nil, nil), strict)
	if err != nil {
		t.Fatal(err)
	}

	data, err := Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(data)

	if err != nil || !reflect.DeepEqual(back, file) {
		t.Fatalf("round trip: error %v\n got %+v\nwant %+v", err, back, file)
	}
	if _, err := playbook.Parse(data); err == nil {
		t.Error("the playbook loader accepted a delegation evidence file")
	}
}

func TestParseRefusesAFileThatContradictsItself(t *testing.T) {
	recorded := decided("live", 6, approving)
	file, err := Assess(recorded, observed(t, recorded, nil, nil), strict)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*File){
		"support despite a reason":   func(f *File) { f.Assessments[0].Reasons = []string{ReasonTooFewDecisions} },
		"a draft without support":    func(f *File) { f.Assessments[0].Finding = FindingNotEnough },
		"support without a draft":    func(f *File) { f.Assessments[0].DraftRule = nil },
		"a rule that is not a draft": func(f *File) { f.Assessments[0].DraftRule.Status = "granted" },
		"counts that do not add up":  func(f *File) { f.Assessments[0].Prospective.Agreed = 5 },
		"outcomes for other cases":   func(f *File) { f.Assessments[0].AgreedOutcomes.Decisions = 9 },
		"a negative count":           func(f *File) { f.Counterfactual = -1 },
		"an unknown reason":          func(f *File) { f.Assessments[0].Reasons = []string{"looks fine"} },
		"thresholds out of range":    func(f *File) { f.Thresholds.MinAgreementPercent = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			data, err := Marshal(file)
			if err != nil {
				t.Fatal(err)
			}
			changed, err := Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			change(&changed)
			data, err = Marshal(changed)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := Parse(data); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestThresholdsOutOfRangeAreRefused(t *testing.T) {
	for name, change := range map[string]func(*Thresholds){
		"no decisions needed":      func(th *Thresholds) { th.MinDecisions = 0 },
		"no prospective needed":    func(th *Thresholds) { th.MinProspective = 0 },
		"no mature outcome needed": func(th *Thresholds) { th.MinMature = 0 },
		"agreement above 100":      func(th *Thresholds) { th.MinAgreementPercent = 101 },
		"negative adverse limit":   func(th *Thresholds) { th.MaxAdverse = -1 },
		"no audit sample":          func(th *Thresholds) { th.AuditSamplePercent = 0 },
		"no expiry":                func(th *Thresholds) { th.ExpiresAfter = "0s" },
		"an unreadable expiry":     func(th *Thresholds) { th.ExpiresAfter = "a month" },
	} {
		t.Run(name, func(t *testing.T) {
			thresholds := Defaults()
			change(&thresholds)

			if _, err := Assess(nil, nil, thresholds); err == nil {
				t.Error("accepted")
			}
		})
	}
	if _, err := Assess(nil, nil, Defaults()); err != nil {
		t.Errorf("the defaults were refused: %v", err)
	}
}

func TestRoutedAgreementCannotSupportLocalDelegation(t *testing.T) {
	results := decided("via", 6, shape{recorded: true, advised: "accept", chosen: "accept"})
	for i := range results {
		if err := json.Unmarshal([]byte(`{"resolved_via":"routed","resolved_by":"person"}`), &results[i]); err != nil {
			t.Fatal(err)
		}
	}
	f, err := Assess(results, observed(t, results, nil, nil), strict)
	if err != nil || len(f.Assessments) != 0 || f.ProspectiveExcluded.Routed != 6 {
		t.Fatalf("routed agreement credited: %+v %v", f, err)
	}
}
