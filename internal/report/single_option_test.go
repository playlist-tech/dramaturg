package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
)

func withOptions(r backtest.Result, count int) backtest.Result {
	r.OptionCount = &count
	return r
}

func TestDecisionsWithOneAllowedOptionAreCountedApartFromConsideredOnes(t *testing.T) {
	results := []backtest.Result{
		withOptions(decided("approve", "approve"), 2),
		withOptions(decided("send_back", "approve"), 2),
		withOptions(decided("approve", "approve"), 1),
		withOptions(decided("approve", "approve"), 1),
		withOptions(decided("approve", abstains), 1),
		withOptions(decided("approve", fails), 1),
		decided("approve", "approve"),
	}
	for i := range results {
		results[i].HumanWait = "2h"
	}

	report := Build(results, nil, 1)

	want := Cohorts{Considered: 3, SingleOption: 4, OptionsNotRecorded: 1}
	if report.Cohorts != want {
		t.Errorf("cohorts %+v, want %+v", report.Cohorts, want)
	}
	if got := *report.SingleOption; got != (SingleOption{Cases: 4, Agreed: 2, Abstained: 1, NoAdvice: 1}) {
		t.Errorf("single option %+v", got)
	}
	kind := choicesNamed(t, report, "plan_approval")
	if kind.Considered != 3 || kind.SingleOption != 4 || kind.Agreed.Count != 2 {
		t.Errorf("choices count one-option decisions as considered: %+v", kind)
	}
	if all := kindNamed(t, report, "plan_approval"); all.Cases != 7 || all.ExactMatch.Count != 4 {
		t.Errorf("coverage lost the one-option decisions: %+v", all)
	}
	if report.HumanWait.Measured != 7 {
		t.Errorf("wait measured over %d decisions, want all 7", report.HumanWait.Measured)
	}
	markdown := string(Markdown(report))
	for _, text := range []string{
		"A decision is considered when a person made it and more than one answer was allowed: 3 of 7 cases. Only one allowed option: 4. Automatic: 0. No recorded decision: 0.",
		"Of the 4 decisions with only one allowed option, advice agreed on 2, disagreed on 0, abstained on 1, and 1 had no usable advice.",
		"is not evidence that the advice can stand in for the person",
		"does not record how many options were allowed: 1.",
		"Also left out: 4 with only one allowed option.",
	} {
		if !strings.Contains(markdown, text) {
			t.Errorf("report lacks %q:\n%s", text, markdown)
		}
	}
}

func TestOneOptionDecisionsStayApartWhateverTheirWait(t *testing.T) {
	quick := withOptions(decided("approve", "approve"), 1)
	quick.HumanWait = "0s"
	unmeasured := withOptions(decided("approve", "approve"), 1)
	automatic := withOptions(decided("approve", "approve"), 1)
	automatic.Source, automatic.Status, automatic.Agreed, automatic.Advice = "automatic", backtest.StatusNotScored, nil, nil

	minimum := time.Second
	report := BuildWith([]backtest.Result{quick, unmeasured, automatic}, nil, Options{MinCases: 1, MinHumanWait: &minimum})

	if want := (Cohorts{SingleOption: 2, Automatic: 1}); report.Cohorts != want {
		t.Errorf("cohorts %+v, want %+v", report.Cohorts, want)
	}
	want := "A decision is considered when a person made it after a measured wait of at least 1s and more than one answer was allowed: 0 of 3 cases. Only one allowed option: 2. Decided faster: 0. No measured wait: 0. Automatic: 1. No recorded decision: 0."
	if markdown := string(Markdown(report)); !strings.Contains(markdown, want) || strings.Contains(markdown, "Every decision a person made is considered") {
		t.Errorf("considered sentence does not account for every case:\n%s", markdown)
	}
}

func TestFreeTextAndUnrecordedOptionCountsAreStillConsidered(t *testing.T) {
	freeText := withOptions(result("question", backtest.StatusJudged, yes()), 0)
	legacy := decided("approve", "approve")

	report := Build([]backtest.Result{freeText, legacy}, nil, 1)

	if want := (Cohorts{Considered: 2, OptionsNotRecorded: 1}); report.Cohorts != want {
		t.Errorf("cohorts %+v, want %+v", report.Cohorts, want)
	}
	if report.SingleOption != nil {
		t.Errorf("single option section without a one-option decision: %+v", report.SingleOption)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"single_option":{`) || strings.Contains(strings.ToLower(string(Markdown(report))), "only one allowed option") {
		t.Error("report mentions one-option decisions when there are none")
	}
}

func TestReadResultsRejectsANegativeOptionCount(t *testing.T) {
	dir := t.TempDir()
	writeResult(t, dir, "negative.result.json", map[string]any{"status": "not_scored", "option_count": -1})

	if _, err := ReadResults(dir); err == nil || !strings.Contains(err.Error(), "option_count is negative") {
		t.Errorf("error %v", err)
	}
}
