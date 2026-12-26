package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const (
	abstains = ""
	fails    = "!"
)

func decided(chose, said string) backtest.Result {
	r := backtest.Result{SchemaVersion: "v1", DecisionKind: "plan_approval", Source: "human", ChosenOption: chose, RunID: "run"}
	switch said {
	case abstains:
		r.Status = backtest.StatusAbstained
		r.Advice = &format.Advice{Verdict: format.VerdictAbstain, Confidence: "low"}
	case fails:
		r.Status, r.Failure = backtest.StatusFailed, "timeout"
	default:
		match := chose == said
		r.Status, r.Agreed = backtest.StatusExact, &match
		r.Advice = &format.Advice{Verdict: format.VerdictRecommend, RecommendedOption: said, Confidence: "medium"}
	}
	return r
}

func waited(r backtest.Result, wait string) backtest.Result {
	r.HumanWait = wait
	return r
}

func repeat(n int, r backtest.Result) []backtest.Result {
	out := make([]backtest.Result, n)
	for i := range out {
		out[i] = r
	}
	return out
}

func choicesNamed(t *testing.T, report Report, name string) Choices {
	t.Helper()
	for _, kind := range report.Choices {
		if kind.DecisionKind == name {
			return kind
		}
	}
	t.Fatalf("no choices for %q in %+v", name, report.Choices)
	return Choices{}
}

func optionNamed(t *testing.T, kind Choices, name string) ChoiceRow {
	t.Helper()
	for _, row := range kind.Options {
		if row.Option == name {
			return row
		}
	}
	t.Fatalf("no option %q in %+v", name, kind.Options)
	return ChoiceRow{}
}

func mixedPlanApprovals() []backtest.Result {
	var results []backtest.Result
	results = append(results, repeat(5, decided("approve", "approve"))...)
	results = append(results, repeat(2, decided("approve", "send_back"))...)
	results = append(results, decided("approve", abstains))
	results = append(results, decided("send_back", "send_back"))
	results = append(results, repeat(2, decided("send_back", "approve"))...)
	results = append(results, decided("send_back", fails))
	return results
}

func TestChoicesSetWhatThePersonChoseAgainstWhatTheAdviceSaid(t *testing.T) {
	kind := choicesNamed(t, Build(mixedPlanApprovals(), nil, 4), "plan_approval")

	approve, sendBack := optionNamed(t, kind, "approve"), optionNamed(t, kind, "send_back")
	if approve.Chosen != 8 || approve.Advice["approve"] != 5 || approve.Advice["send_back"] != 2 || approve.Abstained != 1 || approve.NoAdvice != 0 {
		t.Errorf("approve row: %+v", approve)
	}
	if sendBack.Chosen != 4 || sendBack.Advice["send_back"] != 1 || sendBack.Advice["approve"] != 2 || sendBack.Abstained != 0 || sendBack.NoAdvice != 1 {
		t.Errorf("send_back row: %+v", sendBack)
	}
	if kind.Considered != 12 || kind.Agreed.Count != 6 || *kind.Agreed.Rate != 0.5 {
		t.Errorf("agreement %+v over %d considered", kind.Agreed, kind.Considered)
	}
}

func TestEachOptionShowsHowManyChoicesWereMatchedAndHowManyRecommendationsWereRejected(t *testing.T) {
	kind := choicesNamed(t, Build(mixedPlanApprovals(), nil, 3), "plan_approval")

	approve, sendBack := optionNamed(t, kind, "approve"), optionNamed(t, kind, "send_back")
	if approve.Matched.Count != 5 || *approve.Matched.Rate != 0.625 {
		t.Errorf("approve matched %+v, want 5 of 8", approve.Matched)
	}
	if sendBack.Matched.Count != 1 || *sendBack.Matched.Rate != 0.25 {
		t.Errorf("send_back matched %+v, want 1 of 4", sendBack.Matched)
	}
	if approve.Recommended != 7 || approve.Rejected.Count != 2 || *approve.Rejected.Rate != 2.0/7 {
		t.Errorf("approve recommended %d, rejected %+v; want 2 of 7", approve.Recommended, approve.Rejected)
	}
	if sendBack.Recommended != 3 || sendBack.Rejected.Count != 2 || *sendBack.Rejected.Rate != 2.0/3 {
		t.Errorf("send_back recommended %d, rejected %+v; want 2 of 3", sendBack.Recommended, sendBack.Rejected)
	}
}

func TestTheBaselineIsAlwaysRecommendingTheMostChosenOption(t *testing.T) {
	kind := choicesNamed(t, Build(mixedPlanApprovals(), nil, 4), "plan_approval")

	if kind.Baseline == nil || kind.Baseline.Option != "approve" || kind.Baseline.Count != 8 || *kind.Baseline.Rate != 8.0/12 {
		t.Fatalf("baseline %+v, want approve on 8 of 12", kind.Baseline)
	}
	if kind.BaselineTied {
		t.Error("baseline marked as tied")
	}
}

func TestThereIsNoBaselineWhenTwoOptionsWereChosenEquallyOften(t *testing.T) {
	results := append(repeat(3, decided("approve", "approve")), repeat(3, decided("send_back", "approve"))...)
	results = append(results, decided("hold", "approve"))

	kind := choicesNamed(t, Build(results, nil, 1), "plan_approval")

	if kind.Baseline != nil || !kind.BaselineTied {
		t.Errorf("baseline %+v, tied %v; want none and tied", kind.Baseline, kind.BaselineTied)
	}
}

func TestAnOptionOnlyTheAdviceNamedStillHasARow(t *testing.T) {
	kind := choicesNamed(t, Build(repeat(2, decided("approve", "hold")), nil, 1), "plan_approval")

	hold := optionNamed(t, kind, "hold")
	if hold.Chosen != 0 || hold.Recommended != 2 || hold.Rejected.Count != 2 || hold.Matched.Rate != nil {
		t.Errorf("hold row: %+v", hold)
	}
	if kind.Baseline == nil || kind.Baseline.Option != "approve" {
		t.Errorf("baseline %+v, want approve", kind.Baseline)
	}
}

func TestChoiceRatesNeedTheMinimumBehindThem(t *testing.T) {
	kind := choicesNamed(t, Build(mixedPlanApprovals(), nil, 8), "plan_approval")

	approve, sendBack := optionNamed(t, kind, "approve"), optionNamed(t, kind, "send_back")
	if !kind.EnoughData || kind.Agreed.Rate == nil || kind.Baseline.Rate == nil || approve.Matched.Rate == nil {
		t.Errorf("rates with 12 considered and 8 chosen are missing: %+v", kind)
	}
	if sendBack.Matched.Rate != nil || sendBack.Rejected.Rate != nil || approve.Rejected.Rate != nil {
		t.Errorf("rates over fewer than 8: send_back %+v, approve rejected %+v", sendBack, approve.Rejected)
	}

	small := choicesNamed(t, Build(mixedPlanApprovals(), nil, 13), "plan_approval")
	if small.EnoughData || small.Agreed.Rate != nil || small.Baseline == nil || small.Baseline.Rate != nil || small.Agreed.Count != 6 {
		t.Errorf("12 considered below a minimum of 13: %+v", small)
	}
}

func TestDecisionsFasterThanTheMinimumWaitAreCountedApart(t *testing.T) {
	results := []backtest.Result{
		waited(decided("approve", "approve"), "999ms"),
		waited(decided("approve", "approve"), "1s"),
		waited(decided("approve", "send_back"), "2h"),
		decided("approve", "approve"),
	}
	automatic := decided("approve", "approve")
	automatic.Source, automatic.Status, automatic.Agreed, automatic.Advice = "automatic", backtest.StatusNotScored, nil, nil
	results = append(results, automatic)
	minimum := time.Second

	report := BuildWith(results, nil, Options{MinCases: 1, MinHumanWait: &minimum})

	kind := choicesNamed(t, report, "plan_approval")
	if kind.Considered != 2 || kind.Rapid != 1 || kind.UnknownWait != 1 || kind.Automatic != 1 || kind.Agreed.Count != 1 {
		t.Errorf("choices: %+v", kind)
	}
	if report.Cohorts != (Cohorts{Considered: 2, Rapid: 1, UnknownWait: 1, Automatic: 1, OptionsNotRecorded: 4}) || report.MinHumanWait != "1s" {
		t.Errorf("cohorts %+v, minimum %q", report.Cohorts, report.MinHumanWait)
	}
	if len(report.Confidence) != 1 || report.Confidence[0].Scored != 2 {
		t.Errorf("confidence covers %+v, want the 2 considered decisions", report.Confidence)
	}
}

func TestWithoutAMinimumWaitEveryDecisionByAPersonIsConsidered(t *testing.T) {
	results := []backtest.Result{
		waited(decided("approve", "approve"), "0s"),
		decided("approve", "approve"),
		{Status: backtest.StatusNotScored, DecisionKind: "plan_approval"},
	}

	report := Build(results, nil, 1)

	kind := choicesNamed(t, report, "plan_approval")
	if kind.Considered != 2 || kind.Rapid != 0 || kind.UnknownWait != 0 {
		t.Errorf("choices: %+v", kind)
	}
	if report.Cohorts != (Cohorts{Considered: 2, NoDecision: 1, OptionsNotRecorded: 2}) || report.MinHumanWait != "" {
		t.Errorf("cohorts %+v, minimum %q", report.Cohorts, report.MinHumanWait)
	}
}

func TestAResultThatDoesNotRecordTheChoiceIsCountedApart(t *testing.T) {
	old := decided("approve", "approve")
	old.ChosenOption = ""

	kind := choicesNamed(t, Build([]backtest.Result{old, decided("approve", "approve")}, nil, 1), "plan_approval")

	if kind.ChoiceNotRecorded != 1 || kind.Considered != 1 {
		t.Errorf("choices: %+v", kind)
	}
}

func TestOlderResultsOfAFixedOptionKindAreCountedAsNotRecordingTheChoice(t *testing.T) {
	old := func(r backtest.Result) backtest.Result {
		r.ChosenOption = ""
		return r
	}
	automatic := old(decided("approve", "approve"))
	automatic.Source, automatic.Status, automatic.Agreed, automatic.Advice = "automatic", backtest.StatusNotScored, nil, nil
	judged := result("plan_approval", backtest.StatusJudged, yes())
	judged.JudgeRunID = "judge"
	comparisonAbstained := result("plan_approval", backtest.StatusNotScored, nil)
	comparisonAbstained.JudgeRunID = "judge"
	results := []backtest.Result{
		decided("approve", "approve"),
		old(decided("approve", "approve")),
		old(decided("approve", abstains)),
		old(decided("approve", fails)),
		automatic,
		judged,
		comparisonAbstained,
		{Status: backtest.StatusNotScored, DecisionKind: "plan_approval"},
	}

	kind := choicesNamed(t, Build(results, nil, 1), "plan_approval")

	if kind.ChoiceNotRecorded != 3 || kind.Considered != 1 || kind.Automatic != 1 {
		t.Errorf("choices: %+v", kind)
	}
}

func TestAKindWithNoRecordedChoiceOrExactComparisonHasNoChoiceTable(t *testing.T) {
	old := decided("approve", abstains)
	old.ChosenOption = ""

	if report := Build([]backtest.Result{old}, nil, 1); len(report.Choices) != 0 {
		t.Errorf("choices: %+v", report.Choices)
	}
}

func TestAWaitThatCannotBeReadIsNotCountedAsConsidered(t *testing.T) {
	minimum := time.Duration(0)
	results := []backtest.Result{
		waited(decided("approve", "approve"), "soon"),
		waited(decided("approve", "approve"), "-3s"),
		waited(decided("approve", "approve"), "0s"),
	}

	report := BuildWith(results, nil, Options{MinCases: 1, MinHumanWait: &minimum})

	if kind := choicesNamed(t, report, "plan_approval"); kind.Considered != 1 || kind.UnknownWait != 2 {
		t.Errorf("choices: %+v", kind)
	}
	if report.HumanWait.Measured != 1 || report.HumanWait.Unknown != 2 {
		t.Errorf("waits: %+v", report.HumanWait)
	}
}

func TestTheCoverageLineCountsEveryCaseNotOnlyFixedOptionOnes(t *testing.T) {
	results := append(mixedPlanApprovals(), result("question", backtest.StatusJudged, yes()), result("question", backtest.StatusJudged, no()))

	report := Build(results, nil, 4)
	markdown := string(Markdown(report))

	for _, want := range []string{
		"Every decision a person made is considered: 14 of 14 cases.",
		"Each kind counts its own considered decisions.",
		"12 decisions considered. Advice agreed on 6 (50%).",
	} {
		if !strings.Contains(markdown, want) {
			t.Errorf("markdown is missing %q:\n%s", want, markdown)
		}
	}
}

func TestFreeTextDecisionsHaveNoChoiceTable(t *testing.T) {
	judged := result("question", backtest.StatusJudged, yes())

	if report := Build([]backtest.Result{judged}, nil, 1); len(report.Choices) != 0 {
		t.Errorf("choices for a free-text kind: %+v", report.Choices)
	}
}

func TestAgreementIsSplitByStatedConfidence(t *testing.T) {
	withConfidence := func(r backtest.Result, level string) backtest.Result {
		advice := *r.Advice
		advice.Confidence = level
		r.Advice = &advice
		return r
	}
	judged := result("question", backtest.StatusJudged, no())
	judged.Advice = &format.Advice{Confidence: "high"}
	unstated := result("question", backtest.StatusJudged, yes())
	results := []backtest.Result{
		withConfidence(decided("approve", "approve"), "low"),
		withConfidence(decided("approve", "approve"), "high"),
		withConfidence(decided("approve", "send_back"), "medium"),
		withConfidence(decided("approve", "approve"), "medium"),
		withConfidence(decided("approve", "approve"), "certain"),
		decided("approve", abstains),
		judged,
		unstated,
	}

	levels := Build(results, nil, 2).Confidence

	var order []string
	for _, level := range levels {
		order = append(order, level.Confidence)
	}
	if got := strings.Join(order, ","); got != "high,medium,low,certain,none" {
		t.Fatalf("levels in order %s", got)
	}
	high, medium, low := levels[0], levels[1], levels[2]
	if high.Scored != 2 || high.Agreed.Count != 1 || *high.Agreed.Rate != 0.5 {
		t.Errorf("high: %+v", high)
	}
	if medium.Scored != 2 || medium.Agreed.Count != 1 || *medium.Agreed.Rate != 0.5 {
		t.Errorf("medium: %+v", medium)
	}
	if low.Scored != 1 || low.Agreed.Count != 1 || low.Agreed.Rate != nil {
		t.Errorf("low, below the minimum: %+v", low)
	}
}

func TestMissingFactsAreTalliedByLabel(t *testing.T) {
	abstained := func(facts ...string) backtest.Result {
		r := decided("approve", abstains)
		r.Advice = &format.Advice{Verdict: format.VerdictAbstain, MissingFacts: facts}
		return r
	}
	recommended := decided("approve", "approve")
	recommended.Advice.MissingFacts = []string{"deploy: counted only for abstentions"}
	results := []backtest.Result{
		abstained("deploy: which build is live", "deploy: whether the rollout finished", "review: the latest verdict"),
		abstained("deploy: which build is live", "Whether the owner agrees"),
		abstained(),
		recommended,
	}

	facts := Build(results, nil, 1).MissingFacts

	if facts.Abstentions != 3 || facts.NamingFacts != 2 || facts.Facts != 5 || facts.Unlabelled != 1 {
		t.Errorf("totals: %+v", facts)
	}
	want := []FactLabel{{Label: "deploy", Facts: 3, Cases: 2}, {Label: "review", Facts: 1, Cases: 1}}
	if len(facts.Labels) != len(want) || facts.Labels[0] != want[0] || facts.Labels[1] != want[1] {
		t.Errorf("labels %+v, want %+v", facts.Labels, want)
	}
}

func TestALabelIsOneWordInTheFormThePromptAsksFor(t *testing.T) {
	prompt, err := os.ReadFile(filepath.Join("..", "assess", "prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(prompt), "A label is one word of\n  letters, digits, dots, hyphens and underscores.") {
		t.Fatalf("the prompt no longer states the label form the report counts:\n%s", prompt)
	}
	r := decided("approve", abstains)
	r.Advice = &format.Advice{Verdict: format.VerdictAbstain, MissingFacts: []string{
		"PROJ-123: an evidence id with capitals",
		"deploy.status: an evidence id with a dot",
		"tier_policy: an evidence id with an underscore",
		"https://tracker.example/item/7: a link is not a label",
		"urn:item:7: neither is an id with a colon",
		"Two words: are not a label",
		"review:no space after the colon",
		"review: ",
		strings.Repeat("x", 65) + ": too long to be a label",
		": nothing before the colon",
	}}

	facts := Build([]backtest.Result{r}, nil, 1).MissingFacts

	var labels []string
	for _, label := range facts.Labels {
		labels = append(labels, label.Label)
	}
	if got := strings.Join(labels, ","); got != "PROJ-123,deploy.status,tier_policy" || facts.Unlabelled != 7 {
		t.Errorf("labels %s with %d unlabelled, want the three evidence ids and 7 unlabelled", got, facts.Unlabelled)
	}
}

func TestMissingFactsFromDecisionsOutsideTheConsideredGroupAreLeftOut(t *testing.T) {
	rapid := waited(decided("approve", abstains), "10ms")
	rapid.Advice = &format.Advice{Verdict: format.VerdictAbstain, MissingFacts: []string{"deploy: which build is live"}}
	minimum := time.Second

	facts := BuildWith([]backtest.Result{rapid}, nil, Options{MinCases: 1, MinHumanWait: &minimum}).MissingFacts

	if facts.Abstentions != 0 || len(facts.Labels) != 0 {
		t.Errorf("facts: %+v", facts)
	}
}

func TestTheNewSectionsCarryNoTextFromTheAdviceOrTheCase(t *testing.T) {
	odd := decided("approve | now", "send back\n| x |")
	odd.Advice.Confidence = "very | sure"
	abstained := decided("approve | now", abstains)
	abstained.Advice.MissingFacts = []string{"deploy: the secret build name", "An unlabelled private fact"}
	report := Build([]backtest.Result{odd, abstained}, nil, 1)

	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	markdown := string(Markdown(report))
	for _, text := range []string{string(data), markdown} {
		for _, private := range []string{"approve | now", "send back", "very | sure", "secret build name", "unlabelled private fact"} {
			if strings.Contains(text, private) {
				t.Errorf("report carries %q:\n%s", private, text)
			}
		}
	}
	lines := strings.Split(markdown, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "| Person chose |") {
			continue
		}
		for _, row := range lines[i+1:] {
			if row == "" {
				break
			}
			if strings.Count(row, "|") != strings.Count(line, "|") {
				t.Errorf("row %q does not fit the header %q", row, line)
			}
		}
	}
	if !strings.Contains(markdown, "| `deploy` | 1 | 1 |") {
		t.Errorf("label row missing:\n%s", markdown)
	}
}

func TestMarkdownShowsTheChoiceTableAndTheBaseline(t *testing.T) {
	minimum := time.Second
	results := mixedPlanApprovals()
	for i := range results {
		results[i].HumanWait = "5m"
	}
	results = append(results, waited(decided("approve", "approve"), "1ms"))

	markdown := string(Markdown(BuildWith(results, nil, Options{MinCases: 4, MinHumanWait: &minimum})))

	for _, want := range []string{
		"## Fixed-option decisions against the most common choice",
		"A decision is considered when a person made it after a measured wait of at least 1s: 12 of 13 cases. Decided faster: 1. No measured wait: 0. Automatic: 0. No recorded decision: 0.",
		"Left out: 1 decided faster than the minimum wait, 0 with no measured wait, 0 automatic, 0 by a person with no recorded choice.",
		"12 decisions considered. Advice agreed on 6 (50%). Always recommending `approve`, the option chosen most often in these same decisions, would have agreed on 8 (67%).",
		"| Person chose | Decisions | Advice said `approve` | Advice said `send_back` | Abstained | No advice | Matched |",
		"| `approve` | 8 | 5 | 2 | 1 | 0 | 5 (63%) |",
		"| `send_back` | 4 | 2 | 1 | 0 | 1 | 1 (25%) |",
		"| `approve` | 7 | 2 (29%) |",
		"| `send_back` | 3 | 2 |",
		"| `medium` | 10 | 6 (60%) |",
		"1 abstention among the considered decisions of every kind. 0 named at least one missing fact, 0 in all, of which 0 carry no label.",
	} {
		if !strings.Contains(markdown, want) {
			t.Errorf("markdown is missing %q:\n%s", want, markdown)
		}
	}
}

func TestMarkdownWithoutAMinimumWaitSaysEveryDecisionIsCovered(t *testing.T) {
	markdown := string(Markdown(Build(mixedPlanApprovals(), nil, 4)))

	if want := "Every decision a person made is considered: 12 of 12 cases. Automatic: 0. No recorded decision: 0."; !strings.Contains(markdown, want) {
		t.Errorf("markdown is missing %q:\n%s", want, markdown)
	}
}

func TestMarkdownListsOnlyTheMostCommonLabels(t *testing.T) {
	r := decided("approve", abstains)
	r.Advice = &format.Advice{Verdict: format.VerdictAbstain}
	for _, label := range strings.Fields("a b c d e f g h i j k l m n o p q r s t u v") {
		r.Advice.MissingFacts = append(r.Advice.MissingFacts, label+": a fact")
	}

	markdown := string(Markdown(Build([]backtest.Result{r}, nil, 1)))

	if !strings.Contains(markdown, "| `t` | 1 | 1 |") || strings.Contains(markdown, "| `u` | 1 | 1 |") || !strings.Contains(markdown, "2 more labels not shown.") {
		t.Errorf("label list:\n%s", markdown)
	}
}
