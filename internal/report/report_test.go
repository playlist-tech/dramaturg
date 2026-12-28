package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func yes() *bool { v := true; return &v }
func no() *bool  { v := false; return &v }

func result(kind, status string, agreed *bool) backtest.Result {
	return backtest.Result{SchemaVersion: "v1", DecisionKind: kind, Status: status, Agreed: agreed, Source: "human", RunID: "run-" + status}
}

func kindNamed(t *testing.T, report Report, name string) Kind {
	t.Helper()
	for _, kind := range report.Kinds {
		if kind.DecisionKind == name {
			return kind
		}
	}
	t.Fatalf("no kind %q in %+v", name, report.Kinds)
	return Kind{}
}

func TestEachGroupIsCountedSeparatelyAndRatesUseAllCasesOfTheKind(t *testing.T) {
	results := []backtest.Result{
		result("plan_approval", backtest.StatusExact, yes()),
		result("plan_approval", backtest.StatusExact, yes()),
		result("plan_approval", backtest.StatusExact, no()),
		result("plan_approval", backtest.StatusJudged, yes()),
		result("plan_approval", backtest.StatusJudged, no()),
		result("plan_approval", backtest.StatusAbstained, nil),
		result("plan_approval", backtest.StatusFailed, nil),
		result("plan_approval", backtest.StatusNotScored, nil),
	}

	kind := kindNamed(t, Build(results, nil, 8), "plan_approval")

	counts := []int{kind.ExactMatch.Count, kind.JudgedMatch.Count, kind.Disagreed.Count, kind.Abstained.Count, kind.Failed.Count, kind.ComparisonAbstained.Count, kind.NotScored.Count}
	want := []int{2, 1, 2, 1, 1, 0, 1}
	sum := 0
	for i, count := range counts {
		sum += count
		if count != want[i] {
			t.Errorf("group %d has %d cases, want %d", i, count, want[i])
		}
	}
	if sum != kind.Cases || kind.Cases != 8 {
		t.Errorf("groups hold %d cases of %d", sum, kind.Cases)
	}
	if !kind.EnoughData || kind.ExactMatch.Rate == nil || *kind.ExactMatch.Rate != 0.25 {
		t.Errorf("exact match rate %v, want 2 of 8", kind.ExactMatch.Rate)
	}
	if *kind.Abstained.Rate != 0.125 || *kind.NotScored.Rate != 0.125 {
		t.Errorf("abstained %v, not scored %v; want 1 of 8 each", *kind.Abstained.Rate, *kind.NotScored.Rate)
	}
}

func TestAKindBelowTheMinimumHasCountsButNoRates(t *testing.T) {
	results := []backtest.Result{
		result("merge", backtest.StatusExact, yes()),
		result("merge", backtest.StatusExact, yes()),
		result("plan_approval", backtest.StatusExact, yes()),
		result("plan_approval", backtest.StatusExact, no()),
		result("plan_approval", backtest.StatusAbstained, nil),
	}

	report := Build(results, nil, 3)

	small := kindNamed(t, report, "merge")
	if small.EnoughData || small.ExactMatch.Rate != nil || small.ExactMatch.Count != 2 {
		t.Errorf("small kind: %+v", small)
	}
	if large := kindNamed(t, report, "plan_approval"); !large.EnoughData || large.ExactMatch.Rate == nil {
		t.Errorf("large kind: %+v", large)
	}
	markdown := string(Markdown(report))
	if !strings.Contains(markdown, "`merge` (not enough data) | 2 | 2 |") {
		t.Errorf("small kind is not marked in Markdown:\n%s", markdown)
	}
}

func TestMinimumFallsBackToTheDefaultWhenNotPositive(t *testing.T) {
	if got := Build(nil, nil, 0).MinCases; got != DefaultMinCases {
		t.Errorf("minimum %d, want %d", got, DefaultMinCases)
	}
}

func TestAgreementsAreSplitByWhatHappenedAfterwards(t *testing.T) {
	withOutcome := func(status string, agreed *bool, outcome string) backtest.Result {
		r := result("plan_approval", status, agreed)
		r.Outcome = outcome
		return r
	}
	results := []backtest.Result{
		withOutcome(backtest.StatusExact, yes(), "clean"),
		withOutcome(backtest.StatusExact, yes(), "reopened"),
		withOutcome(backtest.StatusJudged, yes(), "reverted"),
		withOutcome(backtest.StatusJudged, yes(), "rolled_back"),
		withOutcome(backtest.StatusExact, yes(), "unknown"),
		withOutcome(backtest.StatusExact, yes(), ""),
		withOutcome(backtest.StatusExact, no(), "reverted"),
		withOutcome(backtest.StatusAbstained, nil, "reverted"),
	}

	got := Build(results, nil, 1).Agreements

	want := Agreements{Total: 6, WentWrong: 3, Clean: 1, Reopened: 1, Reverted: 1, RolledBack: 1, Unknown: 2}
	if got != want {
		t.Errorf("agreements %+v, want %+v", got, want)
	}
}

func TestBlockerKeysAreCountedOnceHoweverManyCasesShareThem(t *testing.T) {
	keyed := func(key string) backtest.Result {
		r := result("plan_approval", backtest.StatusAbstained, nil)
		r.BlockerKey = key
		return r
	}
	got := Build([]backtest.Result{keyed("sandbox-down"), keyed("sandbox-down"), keyed("sandbox-down"), keyed("missing-owner"), keyed("")}, nil, 1).BlockerKeys

	if want := (BlockerKeys{Distinct: 2, CasesWithKey: 4, SharedKeys: 1}); got != want {
		t.Errorf("blocker keys %+v, want %+v", got, want)
	}
}

func TestFailuresAreCountedByReasonMostCommonFirst(t *testing.T) {
	failed := func(reason string) backtest.Result {
		r := result("plan_approval", backtest.StatusFailed, nil)
		r.Failure = reason
		return r
	}
	got := Build([]backtest.Result{failed("timeout"), failed("invalid_advice"), failed("timeout"), failed(""), result("plan_approval", backtest.StatusExact, yes())}, nil, 1).Failures

	want := []FailureKind{{"timeout", 2}, {"error", 1}, {"invalid_advice", 1}}
	if other := Build([]backtest.Result{failed("the runner said: approve it | now"), failed("invalid_decision")}, nil, 1).Failures; len(other) != 2 ||
		other[0] != (FailureKind{"invalid_decision", 1}) || other[1] != (FailureKind{"other", 1}) {
		t.Errorf("a failure that is not a known category was reported as %+v", other)
	}
	if len(got) != len(want) {
		t.Fatalf("failures %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("failure %d is %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestRunnerTimeIsTheMedianAndNinetiethPercentile(t *testing.T) {
	var results []backtest.Result
	for _, ms := range []int64{1000, 100, 900, 200, 800, 300, 700, 400, 600, 500} {
		r := result("plan_approval", backtest.StatusAbstained, nil)
		r.DurationMS = ms
		results = append(results, r)
	}

	got := Build(results, nil, 1).RunnerTime

	if got.Cases != 10 || *got.MedianMS != 550 || *got.P90MS != 900 {
		t.Errorf("runner time: cases %d, median %d, p90 %d", got.Cases, *got.MedianMS, *got.P90MS)
	}
}

func TestAutomaticDecisionsHaveNoWaitAndAreNeverCountedAsZero(t *testing.T) {
	waited := func(source, wait string) backtest.Result {
		r := result("plan_approval", backtest.StatusAbstained, nil)
		r.Source, r.HumanWait = source, wait
		return r
	}
	results := []backtest.Result{
		waited("human", "0s"),
		waited("human", "2h"),
		waited("human", "4h"),
		waited("human", ""),
		waited("automatic", ""),
		waited("automatic", ""),
		waited("", ""),
	}

	report := Build(results, nil, 1)
	got := report.HumanWait

	if got.Measured != 3 || got.NotApplicable != 2 || got.Unknown != 2 {
		t.Errorf("measured %d, not applicable %d, unknown %d", got.Measured, got.NotApplicable, got.Unknown)
	}
	if *got.MedianSeconds != 7200 || *got.P90Seconds != 14400 {
		t.Errorf("median %v s, p90 %v s", *got.MedianSeconds, *got.P90Seconds)
	}
	markdown := string(Markdown(report))
	if !strings.Contains(markdown, "Median 2h0m0s, 90th percentile 4h0m0s, over 3 measured decisions.") ||
		!strings.Contains(markdown, "Not applicable (decided automatically): 2. Wait not known: 2.") {
		t.Errorf("wait section:\n%s", markdown)
	}
}

func TestWaitsAreAbsentNotZeroWhenNothingWasMeasured(t *testing.T) {
	automatic := result("plan_approval", backtest.StatusNotScored, nil)
	automatic.Source = "automatic"

	report := Build([]backtest.Result{automatic}, nil, 1)

	if report.HumanWait.MedianSeconds != nil || report.HumanWait.P90Seconds != nil {
		t.Errorf("wait figures for no measured decision: %+v", report.HumanWait)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "median_seconds") {
		t.Errorf("JSON carries a wait figure: %s", data)
	}
	if !strings.Contains(string(Markdown(report)), "No wait was measured.") {
		t.Error("Markdown does not say that no wait was measured")
	}
}

func TestUsageIsSummedOverTheRunsTheResultsName(t *testing.T) {
	tokens := func(v int64) *int64 { return &v }
	cost := func(v float64) *float64 { return &v }
	first := result("plan_approval", backtest.StatusJudged, yes())
	first.RunID, first.JudgeRunID = "run-a", "run-judge-a"
	second := result("plan_approval", backtest.StatusFailed, nil)
	second.RunID = "run-b"
	third := result("plan_approval", backtest.StatusExact, yes())
	third.RunID = "run-missing"
	records := []record.Run{
		{RunID: "run-a", InputTokens: tokens(1000), OutputTokens: tokens(200), CostUSD: cost(0.02)},
		{RunID: "run-judge-a", InputTokens: tokens(300)},
		{RunID: "run-b"},
		{RunID: "run-unrelated", InputTokens: tokens(99999), CostUSD: cost(9)},
	}

	got := Build([]backtest.Result{first, second, third}, records, 1).Usage

	if got == nil || got.Runs != 4 || got.RunsFound != 3 || got.RunsWithInputTokens != 2 || got.RunsWithOutputTokens != 1 || got.RunsWithCost != 1 {
		t.Fatalf("usage counts %+v", got)
	}
	if *got.InputTokens != 1300 || *got.OutputTokens != 200 || *got.CostUSD != 0.02 {
		t.Errorf("usage totals: input %d, output %d, cost %v", *got.InputTokens, *got.OutputTokens, *got.CostUSD)
	}
	if Build([]backtest.Result{first}, nil, 1).Usage != nil {
		t.Error("usage reported without run records")
	}
}

func TestResultsWithoutADecisionKindAreGroupedAsUnknown(t *testing.T) {
	failed := backtest.Result{Status: backtest.StatusFailed, Failure: "invalid_case"}
	if kind := kindNamed(t, Build([]backtest.Result{failed}, nil, 1), "unknown"); kind.Failed.Count != 1 {
		t.Errorf("unknown kind: %+v", kind)
	}
}

func TestReportTextCarriesNoAdviceText(t *testing.T) {
	r := result("plan_approval", backtest.StatusExact, yes())
	advice, err := os.ReadFile(filepath.Join("..", "..", "examples", "fixed-option-plan.advice.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(advice, &r.Advice); err != nil {
		t.Fatal(err)
	}
	report := Build([]backtest.Result{r}, nil, 1)
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{string(data), string(Markdown(report))} {
		if strings.Contains(text, r.Advice.Reason) || strings.Contains(text, r.Advice.ID) {
			t.Errorf("report carries advice text:\n%s", text)
		}
	}
}

func writeResult(t *testing.T, dir, name string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadResultsReturnsEveryResultFileSortedByCase(t *testing.T) {
	dir := t.TempDir()
	second := result("plan_approval", backtest.StatusExact, yes())
	second.CaseID = "case-acme-export-102"
	first := result("plan_approval", backtest.StatusAbstained, nil)
	first.CaseID = "case-acme-export-101"
	writeResult(t, dir, "a.result.json", second)
	writeResult(t, dir, "b.result.json", first)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not a result"), 0o600); err != nil {
		t.Fatal(err)
	}

	results, err := ReadResults(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].CaseID != "case-acme-export-101" || results[1].CaseID != "case-acme-export-102" {
		t.Errorf("results %+v", results)
	}
}

func recommending(option string) map[string]any {
	return map[string]any{
		"schema_version": "v1", "case_id": "case", "case_revision": "r1", "verdict": "recommend",
		"recommended_option": option, "reason": "The criteria are met.", "confidence": "medium",
	}
}

func TestReadResultsRejectsAFixedOptionResultThatContradictsItself(t *testing.T) {
	withoutOption := recommending("")
	delete(withoutOption, "recommended_option")
	for name, value := range map[string]any{
		"no advice":                 map[string]any{"status": "exact", "agreed": true, "chosen_option": "approve"},
		"no recommended option":     map[string]any{"status": "exact", "agreed": false, "chosen_option": "approve", "advice": withoutOption},
		"agreed but options differ": map[string]any{"status": "exact", "agreed": true, "chosen_option": "approve", "advice": recommending("hold")},
		"disagreed but same option": map[string]any{"status": "exact", "agreed": false, "chosen_option": "approve", "advice": recommending("approve")},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeResult(t, dir, "bad.result.json", value)
			_, err := ReadResults(dir)
			if err == nil || !strings.Contains(err.Error(), "bad.result.json") {
				t.Fatalf("error %v, want one naming the file", err)
			}
			if strings.Contains(err.Error(), "approve") || strings.Contains(err.Error(), "hold") {
				t.Errorf("error %q carries an option id", err)
			}
		})
	}
}

func TestReadResultsAcceptsConsistentResultsOfEveryStatus(t *testing.T) {
	dir := t.TempDir()
	for name, value := range map[string]any{
		"matched":            map[string]any{"status": "exact", "agreed": true, "chosen_option": "approve", "advice": recommending("approve")},
		"differed":           map[string]any{"status": "exact", "agreed": false, "chosen_option": "approve", "advice": recommending("hold")},
		"before-the-choice":  map[string]any{"status": "exact", "agreed": true},
		"judged":             map[string]any{"status": "judged", "agreed": false, "judge_run_id": "run-judge"},
		"abstained":          map[string]any{"status": "abstained", "chosen_option": "approve"},
		"failed":             map[string]any{"status": "failed", "failure": "timeout", "chosen_option": "approve"},
		"automatic":          map[string]any{"status": "not_scored", "source": "automatic", "chosen_option": "approve"},
		"without-a-decision": map[string]any{"status": "not_scored"},
	} {
		writeResult(t, dir, name+".result.json", value)
	}

	results, err := ReadResults(dir)

	if err != nil || len(results) != 8 {
		t.Fatalf("read %d results, error %v", len(results), err)
	}
}

func TestReadResultsRejectsResultsItCannotScore(t *testing.T) {
	cases := map[string]any{
		"unknown status":         map[string]any{"status": "probably"},
		"scored without agreed":  map[string]any{"status": "exact"},
		"agreed on an abstain":   map[string]any{"status": "abstained", "agreed": true},
		"wait is not a duration": map[string]any{"status": "abstained", "human_wait": "a while"},
		"negative wait":          map[string]any{"status": "abstained", "human_wait": "-1h"},
		"negative duration":      map[string]any{"status": "abstained", "duration_ms": -1},
		"unknown field":          map[string]any{"status": "abstained", "note": "free text"},
	}
	trailing := map[string]string{
		"two objects":   `{"status":"abstained"}{"status":"failed"}`,
		"trailing text": `{"status":"abstained"} and more`,
	}
	for name, content := range trailing {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "bad.result.json"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadResults(dir); err == nil || !strings.Contains(err.Error(), "bad.result.json") {
				t.Errorf("error %v, want one naming the file", err)
			}
		})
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
}

func TestReadResultsWithNoResultFilesIsAnError(t *testing.T) {
	if _, err := ReadResults(t.TempDir()); err == nil {
		t.Error("an empty directory was accepted")
	}
}

func TestUsageNoRunReportedIsShownAsNotReported(t *testing.T) {
	r := result("plan_approval", backtest.StatusExact, yes())
	r.RunID = "run-a"
	markdown := string(Markdown(Build([]backtest.Result{r}, []record.Run{{RunID: "run-a"}}, 1)))
	for _, want := range []string{"| Input tokens | not reported | 0 |", "| Cost in US dollars | not reported | 0 |"} {
		if !strings.Contains(markdown, want) {
			t.Errorf("report lacks %q:\n%s", want, markdown)
		}
	}
}

func TestAFigureOnlySomeRunsReportedIsNotMixedWithOneNobodyReported(t *testing.T) {
	r := result("plan_approval", backtest.StatusExact, yes())
	r.RunID = "run-a"
	input := int64(1500)
	report := Build([]backtest.Result{r}, []record.Run{{RunID: "run-a", InputTokens: &input}}, 1)

	if report.Usage.OutputTokens != nil || report.Usage.CostUSD != nil || report.Usage.RunsWithOutputTokens != 0 {
		t.Errorf("unreported figures have values: %+v", report.Usage)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"output_tokens"`) || strings.Contains(string(data), `"cost_usd"`) {
		t.Errorf("JSON carries an unreported figure: %s", data)
	}
	markdown := string(Markdown(report))
	for _, want := range []string{"| Input tokens | 1500 | 1 |", "| Output tokens | not reported | 0 |", "| Cost in US dollars | not reported | 0 |"} {
		if !strings.Contains(markdown, want) {
			t.Errorf("report lacks %q:\n%s", want, markdown)
		}
	}
}

func TestCasesWhereNoRunnerStartedHaveNoRunnerTime(t *testing.T) {
	timed := func(ms int64) backtest.Result {
		r := result("plan_approval", backtest.StatusExact, yes())
		r.DurationMS = ms
		return r
	}
	automatic := backtest.Result{DecisionKind: "plan_approval", Status: backtest.StatusNotScored, Source: "automatic"}
	unusable := backtest.Result{Status: backtest.StatusFailed, Failure: "invalid_case"}

	report := Build([]backtest.Result{timed(400), timed(600), automatic, unusable}, nil, 1)

	got := report.RunnerTime
	if got.Cases != 2 || got.NotRun != 2 || *got.MedianMS != 500 || *got.P90MS != 600 {
		t.Errorf("runner time %+v, median %d, p90 %d", got, *got.MedianMS, *got.P90MS)
	}
	if !strings.Contains(string(Markdown(report)), "Cases where no runner was started, which have no time: 2.") {
		t.Errorf("Markdown does not count the cases that were not run:\n%s", Markdown(report))
	}

	none := Build([]backtest.Result{automatic}, nil, 1).RunnerTime
	if none.MedianMS != nil || none.Cases != 0 || none.NotRun != 1 {
		t.Errorf("runner time for a case that was not run: %+v", none)
	}
}

func TestADecisionKindThatIsNotAPlainNameCannotBreakTheTable(t *testing.T) {
	r := result("plan|approval `now`\nsecond line", backtest.StatusExact, yes())
	report := Build([]backtest.Result{r}, nil, 1)

	name := report.Kinds[0].DecisionKind
	if !strings.HasPrefix(name, "sha256:") || strings.ContainsAny(name, "|`\n ") {
		t.Errorf("decision kind reported as %q", name)
	}
	for _, line := range strings.Split(string(Markdown(report)), "\n") {
		if strings.HasPrefix(line, "| `sha256:") && strings.Count(line, "|") != 10 {
			t.Errorf("table row has the wrong number of cells: %s", line)
		}
	}
	if strings.Contains(string(Markdown(report)), "second line") {
		t.Error("free text from a decision kind reached the report")
	}
}

func TestResultsDirectoryNameIsNotReadAsAPattern(t *testing.T) {
	parent := t.TempDir()
	for _, name := range []string{"run1", "run2", "run[12]"} {
		if err := os.Mkdir(filepath.Join(parent, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sibling := result("plan_approval", backtest.StatusAbstained, nil)
	sibling.CaseID = "case-in-sibling"
	writeResult(t, filepath.Join(parent, "run1"), "a.result.json", sibling)
	wanted := result("plan_approval", backtest.StatusAbstained, nil)
	wanted.CaseID = "case-in-named-directory"
	writeResult(t, filepath.Join(parent, "run[12]"), "a.result.json", wanted)

	results, err := ReadResults(filepath.Join(parent, "run[12]"))
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].CaseID != "case-in-named-directory" {
		t.Errorf("results %+v", results)
	}
}

func TestAResultFileAsLargeAsBacktestAcceptsIsRead(t *testing.T) {
	dir := t.TempDir()
	large := result("plan_approval", backtest.StatusExact, yes())
	large.Advice = &format.Advice{Reason: strings.Repeat("a", format.MaxDocumentBytes+1024)}
	writeResult(t, dir, "large.result.json", large)

	results, err := ReadResults(dir)
	if err != nil || len(results) != 1 {
		t.Fatalf("results %d, error %v", len(results), err)
	}

	large.Advice.Reason = strings.Repeat("a", backtest.MaxResultBytes+1)
	writeResult(t, dir, "large.result.json", large)
	if _, err := ReadResults(dir); err == nil || !strings.Contains(err.Error(), "large.result.json") {
		t.Errorf("error %v, want one naming the oversized file", err)
	}
}

func TestAComparisonThatAbstainedIsNotCountedAsHavingNoDecision(t *testing.T) {
	judgeAbstained := backtest.Result{DecisionKind: "question", Status: backtest.StatusNotScored, Source: "human", RunID: "run-a", JudgeRunID: "run-a-judge"}
	noDecision := backtest.Result{DecisionKind: "question", Status: backtest.StatusNotScored}

	report := Build([]backtest.Result{judgeAbstained, noDecision}, nil, 2)
	kind := kindNamed(t, report, "question")

	if kind.ComparisonAbstained.Count != 1 || kind.NotScored.Count != 1 || *kind.ComparisonAbstained.Rate != 0.5 {
		t.Errorf("comparison abstained %+v, not scored %+v", kind.ComparisonAbstained, kind.NotScored)
	}
	if !strings.Contains(string(Markdown(report)), "| `question` | 2 | 0 (0%) | 0 (0%) | 0 (0%) | 0 (0%) | 0 (0%) | 1 (50%) | 1 (50%) |") {
		t.Errorf("Markdown does not separate the two groups:\n%s", Markdown(report))
	}
}

func TestRecordedAdviceIsReportedApartFromReplays(t *testing.T) {
	dir := t.TempDir()
	recorded := map[string]any{"status": "abstained", "outcome": "clean", "recorded_advice": true, "advice_lead": "2m0s", "run_id": "run-1", "duration_ms": 0}
	writeResult(t, dir, "a.result.json", recorded)
	writeResult(t, dir, "late.result.json", map[string]any{"status": "failed", "failure": "advice_after_decision", "recorded_advice": true})
	writeResult(t, dir, "moved.result.json", map[string]any{"status": "failed", "failure": "recipient_changed", "recorded_advice": true})
	results, err := ReadResults(dir)
	if err != nil {
		t.Fatal(err)
	}
	built := Build(results, nil, 1)
	text := string(Markdown(built))
	if !built.RecordedAdvice || !strings.HasPrefix(text, "# Recorded advice report\n\n3 cases. Only advice recorded before the decision can be scored.") {
		t.Fatalf("recorded advice cutoff missing: %s", text)
	}
	if !strings.Contains(text, "| `advice_after_decision` | 1 |") || !strings.Contains(text, "| `recipient_changed` | 1 |") {
		t.Errorf("a recorded-advice failure lost its reason: %s", text)
	}
	if built.RunnerTime.Cases != 0 || built.RunnerTime.MedianMS != nil || built.RunnerTime.NotRun != 3 ||
		!strings.Contains(text, "Not measured. Scoring recorded advice does not assess a case again.") || strings.Contains(text, "Median") {
		t.Errorf("recorded advice was given a runner time: %+v", built.RunnerTime)
	}

	writeResult(t, dir, "b.result.json", map[string]any{"status": "abstained", "outcome": "clean"})
	if _, err := ReadResults(dir); err == nil || !strings.Contains(err.Error(), "separate directories") {
		t.Fatalf("mixed directory: %v", err)
	}

	for name, value := range map[string]any{
		"lead on a replay":       map[string]any{"status": "abstained", "advice_lead": "2m0s"},
		"lead that is not ahead": map[string]any{"status": "abstained", "recorded_advice": true, "advice_lead": "0s"},
		"simulated and recorded": map[string]any{"status": "abstained", "recorded_advice": true, "counterfactual": true},
	} {
		t.Run(name, func(t *testing.T) {
			bad := t.TempDir()
			writeResult(t, bad, "bad.result.json", value)
			if _, err := ReadResults(bad); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestRoutedAgreementStaysApartEvenForTheSameKind(t *testing.T) {
	local := result("ask_answer", backtest.StatusJudged, no())
	local.CaseID, local.RecordedAdvice = "local", true
	local.Advice = &format.Advice{Verdict: "recommend", ID: "one", Confidence: "high"}
	routed := local
	routed.CaseID, routed.Agreed = "remote", yes()
	raw := []byte(`{"resolved_via":"routed","resolved_by":"person"}`)
	if err := json.Unmarshal(raw, &routed); err != nil {
		t.Fatal(err)
	}
	results := []backtest.Result{local, routed}
	got := Build(results, nil, 1)
	if got.Cases != 2 || got.Agreements.Total != 0 || got.Kinds[0].Cases != 1 || got.Cohorts.Considered != 1 || got.Coverage.Human != 2 {
		t.Errorf("mixed routed into local: %+v", got)
	}
	var doc struct {
		Routed struct {
			Kinds      []Kind
			Agreements Agreements
			Cohorts    Cohorts
		}
	}
	b, err := json.Marshal(got)
	if err != nil || json.Unmarshal(b, &doc) != nil || doc.Routed.Agreements.Total != 1 || doc.Routed.Cohorts.Considered != 1 || len(doc.Routed.Kinds) != 1 || doc.Routed.Kinds[0].JudgedMatch.Count != 1 {
		t.Error("no separate routed counts")
	}
	if text := string(Markdown(got)); !strings.Contains(text, "Routed decisions") || !strings.Contains(text, "Local decisions") {
		t.Error("missing separate agreement sections")
	}
	host := HostResponses{Entries: []hostResponse{{recommendationKey: recommendationKey{decisionKey: decisionKey{CaseID: "remote"}, RecommendationID: "one"}, State: "decided"}}}
	responses, err := host.Summarize(results)
	if err != nil || responses.Matched != 0 {
		t.Errorf("credited someone else with a match: %+v %v", responses, err)
	}
	outcomes, err := (Outcomes{}).Summarize(results)
	if err != nil || outcomes.Agreed.Decisions != 0 || outcomes.Disagreed.Decisions != 1 || outcomes.Routed == nil || outcomes.Routed.Agreed.Decisions != 1 || len(outcomes.ByKind) != 2 {
		t.Errorf("mixed follow-up: %+v %v", outcomes, err)
	}
}
