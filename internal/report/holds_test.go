package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
)

func heldResult(wait string, holds ...backtest.Hold) backtest.Result {
	r := result("plan_approval", backtest.StatusAbstained, nil)
	r.HumanWait, r.Holds = wait, holds
	return r
}

func TestWaitOutsideDocumentedHoldsIsShownBesideTheFullWait(t *testing.T) {
	results := []backtest.Result{
		heldResult("10h",
			backtest.Hold{Since: "2026-04-10T10:00:00Z", Until: "2026-04-10T13:00:00Z"},
			backtest.Hold{Since: "2026-04-10T14:00:00Z", Until: "2026-04-10T19:00:00Z"}),
		heldResult("1h"),
		heldResult("4h"),
		heldResult(""),
	}

	report := Build(results, nil, 1)
	got := report.HumanWait

	if got.Measured != 3 || got.WithHold != 1 || got.Unknown != 1 {
		t.Fatalf("measured %d, with hold %d, unknown %d", got.Measured, got.WithHold, got.Unknown)
	}
	if *got.MedianSeconds != 14400 || *got.P90Seconds != 36000 {
		t.Errorf("full wait median %v s, p90 %v s", *got.MedianSeconds, *got.P90Seconds)
	}
	if *got.OutsideHoldsMedianSeconds != 7200 || *got.OutsideHoldsP90Seconds != 14400 {
		t.Errorf("outside holds median %v s, p90 %v s", *got.OutsideHoldsMedianSeconds, *got.OutsideHoldsP90Seconds)
	}
	markdown := string(Markdown(report))
	for _, want := range []string{
		"Median 4h0m0s, 90th percentile 10h0m0s, over 3 measured decisions.",
		"Outside documented holds: median 2h0m0s, 90th percentile 4h0m0s. 1 of 3 measured decisions had a documented hold.",
		"Only holds the host recorded are subtracted. A question held without a record counts in full.",
	} {
		if !strings.Contains(markdown, want) {
			t.Errorf("wait section lacks %q:\n%s", want, markdown)
		}
	}
}

func TestNoFigureOutsideHoldsWhenNoHoldWasDocumented(t *testing.T) {
	report := Build([]backtest.Result{heldResult("2h"), heldResult("4h")}, nil, 1)

	if report.HumanWait.WithHold != 0 || report.HumanWait.OutsideHoldsMedianSeconds != nil {
		t.Errorf("figures outside holds without a hold: %+v", report.HumanWait)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "outside_holds") {
		t.Errorf("JSON carries a figure outside holds: %s", data)
	}
	if strings.Contains(string(Markdown(report)), "documented hold") {
		t.Error("Markdown mentions holds when none was documented")
	}
}

func TestTheMinimumWaitUsesTheFullWaitNotTheWaitOutsideHolds(t *testing.T) {
	held := heldResult("3h", backtest.Hold{Since: "2026-04-10T10:00:00Z", Until: "2026-04-10T12:30:00Z"})
	held.Status, held.Agreed = backtest.StatusExact, yes()
	minimum := time.Hour

	report := BuildWith([]backtest.Result{held}, nil, Options{MinCases: 1, MinHumanWait: &minimum})

	if report.Cohorts.Considered != 1 || report.Cohorts.Rapid != 0 {
		t.Errorf("a decision held for most of its wait left the considered cohort: %+v", report.Cohorts)
	}
}

func TestHoldTimesAreReadTheWayTheDecisionsFileReadsThem(t *testing.T) {
	dir := t.TempDir()
	writeResult(t, dir, "lowercase.result.json", map[string]any{
		"status": "abstained", "source": "human", "human_wait": "4h",
		"holds": []map[string]string{{"since": "2026-04-10t10:00:00z", "until": "2026-04-10T11:30:00+01:00"}},
	})

	results, err := ReadResults(dir)
	if err != nil {
		t.Fatalf("a hold the decisions file accepts was refused: %v", err)
	}
	if got := Build(results, nil, 1).HumanWait; got.WithHold != 1 || *got.OutsideHoldsMedianSeconds != 12600 {
		t.Errorf("wait outside a 30 minute hold: %+v", got)
	}
}

func TestReadResultsRejectsHoldsItCannotSubtract(t *testing.T) {
	hold := func(since, until string) map[string]string { return map[string]string{"since": since, "until": until} }
	base := func(holds ...map[string]string) map[string]any {
		return map[string]any{"status": "abstained", "source": "human", "human_wait": "4h", "holds": holds}
	}
	automatic := base(hold("2026-04-10T10:00:00Z", "2026-04-10T11:00:00Z"))
	automatic["source"] = "automatic"
	unmeasured := base(hold("2026-04-10T10:00:00Z", "2026-04-10T11:00:00Z"))
	delete(unmeasured, "human_wait")
	cases := map[string]any{
		"not a time":           base(hold("this morning", "2026-04-10T11:00:00Z")),
		"ends before it began": base(hold("2026-04-10T11:00:00Z", "2026-04-10T10:00:00Z")),
		"empty interval":       base(hold("2026-04-10T10:00:00Z", "2026-04-10T10:00:00Z")),
		"out of order":         base(hold("2026-04-10T12:00:00Z", "2026-04-10T13:00:00Z"), hold("2026-04-10T10:00:00Z", "2026-04-10T11:00:00Z")),
		"overlapping":          base(hold("2026-04-10T10:00:00Z", "2026-04-10T12:00:00Z"), hold("2026-04-10T11:00:00Z", "2026-04-10T13:00:00Z")),
		"longer than the wait": base(hold("2026-04-10T10:00:00Z", "2026-04-10T15:00:00Z")),
		"automatic decision":   automatic,
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeResult(t, dir, "bad.result.json", value)
			if _, err := ReadResults(dir); err == nil || !strings.Contains(err.Error(), "bad.result.json") {
				t.Errorf("error %v, want one naming the file", err)
			}
		})
	}
	dir := t.TempDir()
	writeResult(t, dir, "good.result.json", base(hold("2026-04-10T10:00:00Z", "2026-04-10T12:00:00Z"), hold("2026-04-10T12:00:00Z", "2026-04-10T14:00:00Z")))
	writeResult(t, dir, "unmeasured.result.json", unmeasured)
	results, err := ReadResults(dir)
	if err != nil {
		t.Fatalf("adjacent holds that fill the wait, or holds on an unmeasured wait, were refused: %v", err)
	}
	if got := Build(results, nil, 1).HumanWait; got.Measured != 1 || got.Unknown != 1 || got.WithHold != 1 || *got.OutsideHoldsMedianSeconds != 0 {
		t.Errorf("an unmeasured wait was given a figure: %+v", got)
	}
}
