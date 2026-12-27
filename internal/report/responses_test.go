package report

import (
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func TestHostResponseValidation(t *testing.T) {
	const row = `{"scope":"team","case_id":"change","case_revision":"v2","recommendation_id":"rec","state":"decided"}`
	extra := func(s string) string { return strings.TrimSuffix(row, "}") + "," + s + "}" }
	for _, tc := range []struct{ rows, field string }{
		{row + "," + row, "recommendation_id"},
		{row + "," + strings.Replace(row, "rec\"", "other\"", 1), "state"},
		{extra(`"shown_at":"yesterday"`), "shown_at"},
		{extra(`"response":"edited"`), "responded_at"},
		{extra(`"responded_at":"2026-01-01T00:00:01Z"`), "response"},
		{extra(`"response":"accepted_unchanged","responded_at":"2026-01-01T00:00:01Z","shown_at":"2026-01-01T00:00:01.0000000001Z"`), "responded_at"},
		{extra(`"notes":"do not include"`), "notes"},
	} {
		_, err := ParseResponses([]byte(`{"schema_version":"v1","responses":[` + tc.rows + `]}`))
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("want error naming %s, got %v", tc.field, err)
		}
	}
}

func TestHostResponseLinksOnlyToItsRecordedRecommendation(t *testing.T) {
	host, err := ParseResponses([]byte(`{"schema_version":"v1","id_source":"run_id","responses":[
 {"scope":"demo","case_id":"plan","case_revision":"v1","recommendation_id":"run","state":"decided","response":"edited","responded_at":"2026-01-01T00:00:00Z"}
 ]}`))
	if err != nil {
		t.Fatal(err)
	}
	r := backtest.Result{RecordedAdvice: true, Source: "human", Scope: "demo", CaseID: "plan", CaseRevision: "v1", RunID: "run", Agreed: new(true), Advice: &format.Advice{Verdict: "recommend", ID: "other"}}
	got, err := host.Summarize([]backtest.Result{r})
	if err != nil || got.Linked != 1 || got.Matched != 1 || got.MatchedWithoutResponse != 0 || got.Edited != 1 || got.Shown != 0 || got.NoReceipt != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, change := range []func(*backtest.Result){
		func(x *backtest.Result) { x.Scope = "other" },
		func(x *backtest.Result) { x.CaseID = "other" },
		func(x *backtest.Result) { x.CaseRevision = "v2" },
		func(x *backtest.Result) { x.RunID = "other" },
		func(x *backtest.Result) { x.Source = "automatic" },
		func(x *backtest.Result) { x.Advice = nil },
	} {
		other := r
		change(&other)
		got, err := host.Summarize([]backtest.Result{other})
		if err != nil || got.Linked != 0 {
			t.Errorf("unrelated advice linked: %+v %v", got, err)
		}
	}
	if _, err := host.Summarize([]backtest.Result{r, r}); err == nil {
		t.Error("accepted duplicate")
	}
	r.RecordedAdvice = false
	if _, err := host.Summarize([]backtest.Result{r}); err == nil {
		t.Error("accepted replay")
	}
}
