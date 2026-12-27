package report

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func TestRecordedCoverageSeparatesSingleOptionsAndKeepsEveryHumanDecision(t *testing.T) {
	one := waited(withOptions(decided("approve", "approve"), 1), "1s")
	one.AdviceLead = "300ms"
	many := withOptions(decided("approve", "approve"), 2)
	many.AdviceLead = "1m"
	free := withOptions(result("answer", backtest.StatusJudged, yes()), 0)
	free.Advice = &format.Advice{Verdict: format.VerdictRecommend, RecommendedAnswer: "Review the draft"}
	free.AdviceLead = "4s"
	declined := withOptions(decided("approve", abstains), 3)
	declined.AdviceLead = "5m"
	missed := func(reason string) backtest.Result {
		return backtest.Result{DecisionKind: "plan_approval", Source: "human", Status: backtest.StatusFailed, Failure: reason}
	}
	results := []backtest.Result{
		one, many, free, declined,
		withOptions(missed(backtest.FailureRecipientChanged), 2),
		withOptions(missed(backtest.FailureAdviceAfterDecision), 2),
		missed(record.OutcomeNoAdvice),
		{Source: "automatic", Status: backtest.StatusNotScored},
		{Status: backtest.StatusFailed, Failure: "invalid_decision"},
	}
	for i := range results {
		results[i].RecordedAdvice = true
	}
	minimum := time.Hour
	opts := Options{MinCases: 4, MinHumanWait: &minimum}
	built := BuildWith(results, nil, opts)
	text := string(Markdown(built))
	for _, row := range []string{
		"| `answer` | Free text | 1 | 1 | 0 | 0 | 0 | 0 | 4s |",
		"| `plan_approval` | Multiple | 4 | 1 (25%) | 1 | 0 | 1 | 1 | 1m0s |",
		"| `plan_approval` | Single | 1 | 1 | 0 | 0 | 0 | 0 | 300ms |",
		"| `plan_approval` | Unknown | 1 | 0 | 0 | 1 | 0 | 0 | not reported |",
	} {
		if !strings.Contains(text, row) {
			t.Errorf("missing coverage row %q", row)
		}
	}
	data, err := json.Marshal(built.Coverage)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Rows []struct {
			Kind        string   `json:"decision_kind"`
			Options     string   `json:"options"`
			Human       int      `json:"human"`
			Recommended Group    `json:"recommended"`
			Lead        *float64 `json:"median_lead_seconds"`
		} `json:"by_kind"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatal(err)
	}
	rows := parsed.Rows
	if len(rows) != 4 || rows[0].Kind != "answer" || rows[0].Options != "free_text" || rows[1].Options != "multiple" ||
		rows[2].Options != "single" || rows[3].Options != "unknown" || rows[3].Lead != nil {
		t.Fatalf("unexpected groups %s", data)
	}
	if rows[1].Lead == nil || *rows[1].Lead != 60 || rows[1].Recommended.Rate == nil || *rows[1].Recommended.Rate != 0.25 ||
		rows[2].Recommended.Rate != nil || built.Coverage.MedianLeadSeconds == nil || *built.Coverage.MedianLeadSeconds != 4 {
		t.Fatalf("unexpected per-row rates or lead times %s", data)
	}
	human, recommended := 0, 0
	for _, row := range rows {
		human += row.Human
		recommended += row.Recommended.Count
	}
	if human != 7 || human != built.Coverage.Human || recommended != 3 || recommended != built.Coverage.Recommended.Count {
		t.Fatalf("rows do not sum to all human decisions %s", data)
	}
	slices.Reverse(results)
	reversed, err := json.Marshal(BuildWith(results, nil, opts).Coverage)
	if err != nil || string(data) != string(reversed) {
		t.Fatalf("row order changed on replay %s, %v", reversed, err)
	}
}

func TestCoverageProtectsKindLabelsAndOmitsEmptyTables(t *testing.T) {
	r := decided("approve", "approve")
	r.RecordedAdvice = true
	r.DecisionKind = "private | kind\n# heading"
	report := Build([]backtest.Result{r}, nil, 1)
	data, err := json.Marshal(report.Coverage)
	if err != nil {
		t.Fatal(err)
	}
	token := record.Token(r.DecisionKind)
	for _, output := range []string{string(data), string(Markdown(report))} {
		if strings.Contains(output, "private") || !strings.Contains(output, token) {
			t.Error("unsafe kind label in coverage")
		}
	}
	automatic := backtest.Result{RecordedAdvice: true, Source: "automatic", Status: backtest.StatusNotScored}
	empty := Build([]backtest.Result{automatic}, nil, 1)
	if empty.Coverage.ByKind == nil || len(empty.Coverage.ByKind) != 0 || strings.Contains(string(Markdown(empty)), "Coverage by decision kind") {
		t.Error("expected an empty JSON array and no breakdown table")
	}
}
