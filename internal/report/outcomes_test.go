package report

import (
	"fmt"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func observedDecision(observedAt string) string {
	return fmt.Sprintf(`{"kind":"reopened","observed_at":%q}`, observedAt)
}

func followUpDocument(timing, signals string) string {
	return fmt.Sprintf(`{"schema_version":"v1","observed_through":%q,"horizon":"1h","decisions":[
 {"scope":"demo","case_id":"case","case_revision":"a","decided_at":"2026-01-01T12:00:00Z","signals":[%s]}
 ]}`, timing, signals)
}

func TestOutcomesValidateObservationOrderAndLinks(t *testing.T) {
	const cutoff = "2026-01-01T14:00:00Z"
	good := followUpDocument(cutoff, "")
	for _, tc := range []struct{ data, field string }{
		{strings.Replace(good, "1h", "0s", 1), "horizon"},
		{strings.Replace(good, "1h", "-1s", 1), "horizon"},
		{strings.Replace(good, "1h", "1week", 1), "horizon"},
		{followUpDocument("yesterday", ""), "observed_through"},
		{followUpDocument("2026-01-01T11:00:00Z", ""), "decided_at"},
		{followUpDocument(cutoff, observedDecision("2026-01-01T11:59:59.999Z")), "signals[0].observed_at"},
		{followUpDocument(cutoff, observedDecision(cutoff)+","+observedDecision("2026-01-01T14:00:01Z")), "signals[1].observed_at"},
		{followUpDocument(cutoff, `{"kind":"failure","observed_at":"2026-01-01T13:00:00Z"}`), "signals[0].kind"},
		{strings.Replace(good, `"signals":[]`, `"signals":null`, 1), "signals"},
		{strings.Replace(good, `"signals":[]`, `"signals":[],"note":"oops"`, 1), "note"},
	} {
		if _, err := parseOutcomes([]byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("wanted field %s, got %v", tc.field, err)
		}
	}
	start, end := strings.Index(good, "["), strings.LastIndex(good, "]")
	if _, err := parseOutcomes([]byte(good[:end] + "," + good[start+1:])); err == nil || !strings.Contains(err.Error(), "decisions[1]") {
		t.Fatalf("duplicate link: %v", err)
	}
}

func TestOutcomesIncludeBothBoundariesOnce(t *testing.T) {
	const end = "2026-01-01T13:00:00Z"
	const later = "2026-01-01T13:00:00.0000000001Z"
	const before = "2026-01-01T12:59:59.9999999999Z"
	for _, tc := range []struct {
		cutoff, signals string
		want            outcomeState
	}{
		{end, "", outcomeClean},
		{before, "", outcomePending},
		{before, observedDecision("2026-01-01T12:00:00Z"), outcomeAdverse},
		{end, observedDecision("2026-01-01T08:00:00-05:00"), outcomeAdverse},
		{later, observedDecision(later), outcomeClean},
		{later, observedDecision(end) + "," + observedDecision(later), outcomeAdverse},
	} {
		obs, err := parseOutcomes([]byte(followUpDocument(tc.cutoff, tc.signals)))
		if err != nil {
			t.Fatal(err)
		}
		if got := obs.observations[decisionKey{"demo", "case", "a"}]; got != tc.want {
			t.Errorf("%+v got %d", tc, got)
		}
	}
}

func TestOutcomeGroupsIncludeEveryDecisionAndOnlyLinkedSignals(t *testing.T) {
	obs, err := parseOutcomes([]byte(followUpDocument("2026-01-01T12:30:00Z", observedDecision("2026-01-01T12:07:00Z"))))
	if err != nil {
		t.Fatal(err)
	}
	r := backtest.Result{Source: "human", Scope: "demo", CaseID: "case", CaseRevision: "a", DecisionKind: "z", Advice: &format.Advice{Verdict: "recommend"}, Agreed: new(false)}
	related := r
	related.CaseRevision = "b"
	related.Agreed = new(true)
	related.Outcome = "clean"
	automatic := backtest.Result{Source: "automatic", Scope: "other", CaseID: r.CaseID, CaseRevision: r.CaseRevision, DecisionKind: "a"}
	abstained := r
	abstained.CaseID = "abstain"
	abstained.Agreed = nil
	abstained.Advice = &format.Advice{Verdict: "abstain"}
	unscored := r
	unscored.CaseID = "unscored"
	unscored.Agreed = nil
	f, err := obs.Summarize([]backtest.Result{r, related, automatic, abstained, unscored, {}})
	if err != nil {
		t.Fatal(err)
	}
	if f.All != (OutcomeCounts{Decisions: 5, Adverse: 1, Unknown: 4}) || f.Disagreed.Adverse != 1 || f.Agreed.Unknown != 1 || f.Unscored.Unknown != 1 || f.OutsideCohort != 0 {
		t.Fatalf("summary: %+v", f)
	}
	if len(f.ByKind) != 2 || f.ByKind[0].DecisionKind != "a" || f.ByKind[0].All.Unknown != 1 || f.ByKind[1].Disagreed.Adverse != 1 {
		t.Fatalf("by kind: %+v", f.ByKind)
	}
	absent, err := obs.Summarize([]backtest.Result{automatic})
	if err != nil || absent.OutsideCohort != 1 || absent.All.Unknown != 1 {
		t.Fatalf("wrong scope: %+v %v", absent, err)
	}
	if _, err := obs.Summarize([]backtest.Result{r, r}); err == nil {
		t.Fatal("accepted repeated decision")
	}
}
