package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func TestCoverageCountsRecommendationsBeforeComparisonAcrossAllHumanDecisions(t *testing.T) {
	quick := waited(withOptions(decided("approve", "approve"), 1), "250ms")
	quick.AdviceLead = "100ms"
	different := decided("send_back", "approve")
	different.AdviceLead = "4s"
	abstained := decided("approve", abstains)
	abstained.AdviceLead = "2h"
	judged := result("question", backtest.StatusNotScored, nil)
	judged.Advice = &format.Advice{Verdict: format.VerdictRecommend, RecommendedAnswer: "private recommendation"}
	judged.AdviceLead, judged.JudgeRunID = "2s", "judge"
	judgeFailed := judged
	judgeFailed.Status, judgeFailed.Failure, judgeFailed.AdviceLead = backtest.StatusFailed, record.OutcomeNoAdvice, "8s"
	results := []backtest.Result{
		quick, different, abstained, judged, judgeFailed,
		{Source: "human", Status: backtest.StatusFailed, Failure: record.OutcomeNoAdvice},
		{Source: "human", Status: backtest.StatusFailed, Failure: backtest.FailureAdviceAfterDecision},
		{Source: "human", Status: backtest.StatusFailed, Failure: backtest.FailureRecipientUnverified},
		{Source: "automatic", Status: backtest.StatusNotScored},
		{Status: backtest.StatusFailed, Failure: "invalid_decision"},
	}
	for i := range results {
		results[i].RecordedAdvice = true
	}
	minimum := time.Minute
	built := BuildWith(results, nil, Options{MinCases: 8, MinHumanWait: &minimum})
	text := string(Markdown(built))
	for _, want := range []string{"## Recommendation coverage", "| 8 | 4 (50%) | 1 | 1 | 1 | 1 |", "Median lead time for recommendations was 3s", "| `no_advice` | 2 |"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in report", want)
		}
	}
	data, err := json.Marshal(built)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	var got Coverage
	if err := json.Unmarshal(fields["coverage"], &got); err != nil {
		t.Fatal(err)
	}
	if got.Human != 8 || got.Recommended.Count != 4 || got.Recommended.Rate == nil || *got.Recommended.Rate != 0.5 ||
		got.Abstained != 1 || got.Missing != 1 || got.Late != 1 || got.Unusable != 1 || got.Automatic != 1 ||
		got.UnknownSource != 1 || got.MedianLeadSeconds == nil || *got.MedianLeadSeconds != 3 {
		t.Errorf("unexpected coverage %+v", got)
	}
	if strings.Contains(text, "private recommendation") || strings.Contains(string(data), "private recommendation") {
		t.Fatal("report contains recommendation text")
	}
}

func TestCoverageRequiresPositiveLeadAndDoesNotReportASmallSampleRate(t *testing.T) {
	r := decided("approve", "approve")
	r.RecordedAdvice = true
	withoutLead := r
	r.AdviceLead = "250ms"
	unverified := r
	unverified.Status, unverified.Failure, unverified.Agreed = backtest.StatusFailed, backtest.FailureRecipientUnverified, nil
	report := Build([]backtest.Result{r, withoutLead, unverified}, nil, 4)
	c := report.Coverage
	if c == nil || c.Recommended.Count != 1 || c.Recommended.Rate != nil || c.Unusable != 2 {
		t.Fatalf("small sample coverage %+v", c)
	}
	if !strings.Contains(string(Markdown(report)), "Median lead time for recommendations was 250ms") {
		t.Error("lost subsecond lead time")
	}
}

func TestCoverageRoundsSubsecondMediansOnlyForDisplay(t *testing.T) {
	for _, tc := range []struct {
		first, second, label string
	}{
		{"1ms", "9ms", "5ms"},
		{"4ms", "5ms", "5ms"},
		{"50us", "80us", "under 1ms"},
	} {
		first := decided("approve", "approve")
		first.RecordedAdvice = true
		second := first
		first.AdviceLead, second.AdviceLead = tc.first, tc.second
		report := Build([]backtest.Result{first, second}, nil, 1)
		if !strings.Contains(string(Markdown(report)), "Median lead time for recommendations was "+tc.label+".") {
			t.Errorf("leads %s and %s should display %s", tc.first, tc.second, tc.label)
		}
		a, _ := time.ParseDuration(tc.first)
		b, _ := time.ParseDuration(tc.second)
		if *report.Coverage.MedianLeadSeconds != (a.Seconds()+b.Seconds())/2 {
			t.Error("rounded the measurement itself")
		}
	}
}

func TestCoverageOmitsUnknownLeadTimeAndDoesNotApplyToReplays(t *testing.T) {
	automatic := backtest.Result{RecordedAdvice: true, Source: "automatic", Status: backtest.StatusNotScored}
	report := Build([]backtest.Result{automatic}, nil, 1)
	if c := report.Coverage; c == nil || c.Human != 0 || c.Recommended.Rate != nil || c.MedianLeadSeconds != nil {
		t.Fatalf("coverage with no human decisions %+v", c)
	}
	if strings.Contains(string(Markdown(report)), "Median lead") {
		t.Error("reported a lead time without a recommendation")
	}
	for _, simulation := range []bool{true, false} {
		r := decided("approve", "approve")
		r.Counterfactual = simulation
		replay := Build([]backtest.Result{r}, nil, 1)
		data, err := json.Marshal(replay)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"coverage"`) || strings.Contains(string(Markdown(replay)), "Recommendation coverage") {
			t.Error("recorded coverage appeared on a replay")
		}
	}
}
