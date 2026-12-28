package report

import (
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	notReported   = "not reported"
	maxFactLabels = 20
)

func Markdown(report Report) []byte {
	var b strings.Builder
	if report.Cases == 0 && report.Responses != nil {
		b.WriteString("# Host response report\n\nNo decision results were given.\n\n")
		responseMarkdown(&b, report.Responses)
		openMarkdown(&b, report.Open)
		return []byte(b.String())
	}
	if report.Cases == 0 && report.Open != nil {
		b.WriteString("# Open questions report\n\nNo decision results were given, so this report has no agreement, wait or outcome figures.\n")
		openMarkdown(&b, report.Open)
		return []byte(b.String())
	}
	if report.Counterfactual {
		fmt.Fprintf(&b, "# Counterfactual policy simulation\n\n%s. These comparisons simulate a new policy on past decisions. They cannot measure historical agreement.\n\n", plural(report.Cases, "case"))
	} else if report.RecordedAdvice {
		fmt.Fprintf(&b, "# Recorded advice report\n\n%s. Only advice recorded before the decision can be scored. A match means the person chose what the advice recommended.\n\n", plural(report.Cases, "case"))
	} else {
		fmt.Fprintf(&b, "# Backtest report\n\n%s.\n\n", plural(report.Cases, "case"))
	}

	if report.Coverage != nil {
		coverageMarkdown(&b, report.Coverage)
	}
	responseMarkdown(&b, report.Responses)
	if report.Routed == nil {
		comparisonMarkdown(&b, report)
	} else {
		if report.FollowUp != nil {
			followUpMarkdown(&b, report.FollowUp)
		}
		b.WriteString("\n# Local decisions\n\nThis section includes cases without a routing marker. Each section computes its rates independently.\n\n")
		comparisonMarkdown(&b, report)
		b.WriteString("\n# Routed decisions\n\nAgreement here measures the routed answer. A match does not establish the original recipient’s preference.\n\n")
		routed := report
		routed.Comparisons = *report.Routed
		comparisonMarkdown(&b, routed)
		b.WriteString("\n# All cases\n")
	}

	k := report.BlockerKeys
	b.WriteString("\n## Blocker keys\n\n")
	fmt.Fprintf(&b, "%s across %s that have one. %s shared by more than one case.\n",
		plural(k.Distinct, "distinct blocker key"), plural(k.CasesWithKey, "case"), isAre(k.SharedKeys, "key"))

	b.WriteString("\n## Failures\n\n")
	if len(report.Failures) == 0 {
		b.WriteString("No case failed.\n")
	} else {
		b.WriteString("| Reason | Cases |\n| --- | --- |\n")
		for _, failure := range report.Failures {
			fmt.Fprintf(&b, "| `%s` | %d |\n", failure.Reason, failure.Count)
		}
	}

	b.WriteString("\n## Runner time per case\n\n")
	if report.RecordedAdvice {
		b.WriteString("Not measured. Scoring recorded advice does not assess a case again.\n")
	} else {
		if report.RunnerTime.MedianMS == nil {
			b.WriteString("No case was timed.\n")
		} else {
			fmt.Fprintf(&b, "Median %s, 90th percentile %s, over %s.\n",
				milliseconds(*report.RunnerTime.MedianMS), milliseconds(*report.RunnerTime.P90MS), plural(report.RunnerTime.Cases, "case"))
		}
		fmt.Fprintf(&b, "\nCases where no runner was started, which have no time: %d.\n", report.RunnerTime.NotRun)
	}

	w := report.HumanWait
	b.WriteString("\n## How long decisions waited on a person\n\n")
	if w.MedianSeconds == nil {
		b.WriteString("No wait was measured.\n")
	} else {
		fmt.Fprintf(&b, "Median %s, 90th percentile %s, over %s.\n",
			seconds(*w.MedianSeconds), seconds(*w.P90Seconds), plural(w.Measured, "measured decision"))
	}
	if w.OutsideHoldsMedianSeconds != nil {
		fmt.Fprintf(&b, "\nOutside documented holds: median %s, 90th percentile %s. %d of %s had a documented hold.\n",
			seconds(*w.OutsideHoldsMedianSeconds), seconds(*w.OutsideHoldsP90Seconds), w.WithHold, plural(w.Measured, "measured decision"))
		b.WriteString("Only holds the host recorded are subtracted. A question held without a record counts in full.\n")
	}
	fmt.Fprintf(&b, "\nNot applicable (decided automatically): %d. Wait not known: %d.\n", w.NotApplicable, w.Unknown)
	openMarkdown(&b, report.Open)

	if u := report.Usage; u != nil {
		b.WriteString("\n## Usage from run records\n\n")
		fmt.Fprintf(&b, "%d of %s were found in the run records.\n\n", u.RunsFound, plural(u.Runs, "run"))
		b.WriteString("| Figure | Total | Runs that reported it |\n| --- | --- | --- |\n")
		tokens := func(total *int64) string {
			if total == nil {
				return notReported
			}
			return fmt.Sprint(*total)
		}
		cost := notReported
		if u.CostUSD != nil {
			cost = fmt.Sprintf("%.4f", *u.CostUSD)
		}
		fmt.Fprintf(&b, "| Input tokens | %s | %d |\n| Output tokens | %s | %d |\n| Cost in US dollars | %s | %d |\n",
			tokens(u.InputTokens), u.RunsWithInputTokens, tokens(u.OutputTokens), u.RunsWithOutputTokens, cost, u.RunsWithCost)
	}
	return []byte(b.String())
}

func comparisonMarkdown(b *strings.Builder, report Report) {
	report.Cases = 0
	for _, kind := range report.Kinds {
		report.Cases += kind.Cases
	}
	b.WriteString("## Agreement by decision kind\n\n")
	fmt.Fprintf(b, "Every rate is a share of all the cases of that kind. A kind with fewer than %d cases is shown as not enough data.\n\n", report.MinCases)
	b.WriteString("| Decision kind | Cases | Exact match | Judged match | Disagreed | Abstained | Failed | Comparison abstained | Not scored |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, kind := range report.Kinds {
		name := "`" + kind.DecisionKind + "`"
		if !kind.EnoughData {
			name += " (not enough data)"
		}
		fmt.Fprintf(b, "| %s | %d | %s | %s | %s | %s | %s | %s | %s |\n", name, kind.Cases,
			group(kind.ExactMatch), group(kind.JudgedMatch), group(kind.Disagreed),
			group(kind.Abstained), group(kind.Failed), group(kind.ComparisonAbstained), group(kind.NotScored))
	}

	consideredMarkdown(b, report)
	choicesMarkdown(b, report)
	confidenceMarkdown(b, report)
	missingFactsMarkdown(b, report)

	a := report.Agreements
	if report.FollowUp != nil {
		if report.Routed == nil {
			followUpMarkdown(b, report.FollowUp)
		}
		b.WriteString("\n## Outcomes supplied in the original results\n\nThese counts use the original outcome labels independently of the follow-up window.\n\n")
	} else {
		b.WriteString("\n## Agreements with a decision that later went wrong\n\n")
	}
	fmt.Fprintf(b, "Agreements: %d. With a decision that later went wrong: %d.\n\n", a.Total, a.WentWrong)
	b.WriteString("| What happened afterwards | Agreements |\n| --- | --- |\n")
	fmt.Fprintf(b, "| Clean | %d |\n| Reopened | %d |\n| Reverted | %d |\n| Rolled back | %d |\n| Unknown | %d |\n",
		a.Clean, a.Reopened, a.Reverted, a.RolledBack, a.Unknown)

}
func group(g Group) string {
	if g.Rate == nil {
		return fmt.Sprint(g.Count)
	}
	return fmt.Sprintf("%d (%.0f%%)", g.Count, math.Round(*g.Rate*100))
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func isAre(n int, noun string) string {
	if n == 1 {
		return "1 " + noun + " is"
	}
	return fmt.Sprintf("%d %ss are", n, noun)
}

func milliseconds(ms int64) string {
	return (time.Duration(ms) * time.Millisecond).String()
}

func seconds(s float64) string {
	return time.Duration(s * float64(time.Second)).Round(time.Second).String()
}

func consideredMarkdown(b *strings.Builder, report Report) {
	c := report.Cohorts
	b.WriteString("\n## Considered decisions\n\n")
	switch {
	case report.MinHumanWait == "" && c.SingleOption == 0:
		fmt.Fprintf(b, "Every decision a person made is considered: %d of %s. Automatic: %d. No recorded decision: %d.\n",
			c.Considered, plural(report.Cases, "case"), c.Automatic, c.NoDecision)
	case report.MinHumanWait == "":
		fmt.Fprintf(b, "A decision is considered when a person made it and more than one answer was allowed: %d of %s. Only one allowed option: %d. Automatic: %d. No recorded decision: %d.\n",
			c.Considered, plural(report.Cases, "case"), c.SingleOption, c.Automatic, c.NoDecision)
	case c.SingleOption == 0:
		fmt.Fprintf(b, "A decision is considered when a person made it after a measured wait of at least %s: %d of %s. Decided faster: %d. No measured wait: %d. Automatic: %d. No recorded decision: %d.\n",
			report.MinHumanWait, c.Considered, plural(report.Cases, "case"), c.Rapid, c.UnknownWait, c.Automatic, c.NoDecision)
	default:
		fmt.Fprintf(b, "A decision is considered when a person made it after a measured wait of at least %s and more than one answer was allowed: %d of %s. Only one allowed option: %d. Decided faster: %d. No measured wait: %d. Automatic: %d. No recorded decision: %d.\n",
			report.MinHumanWait, c.Considered, plural(report.Cases, "case"), c.SingleOption, c.Rapid, c.UnknownWait, c.Automatic, c.NoDecision)
	}
	if one := report.SingleOption; one != nil {
		fmt.Fprintf(b, "\nOf the %s with only one allowed option, advice agreed on %d, disagreed on %d, abstained on %d, and %d had no usable advice. Agreement where no other answer was allowed is not evidence that the advice can stand in for the person.\n",
			plural(one.Cases, "decision"), one.Agreed, one.Disagreed, one.Abstained, one.NoAdvice)
	}
	if c.OptionsNotRecorded > 0 {
		fmt.Fprintf(b, "\nDecisions by a person whose result does not record how many options were allowed: %d. They are treated as having a real choice.\n", c.OptionsNotRecorded)
	}
}

func choicesMarkdown(b *strings.Builder, report Report) {
	if len(report.Choices) == 0 {
		return
	}
	b.WriteString("\n## Fixed-option decisions against the most common choice\n\n")
	fmt.Fprintf(b, "Each kind counts its own considered decisions. A rate needs at least %d decisions behind it.\n", report.MinCases)
	for _, kind := range report.Choices {
		fmt.Fprintf(b, "\n### `%s`\n\n", kind.DecisionKind)
		fmt.Fprintf(b, "%s considered. Advice agreed on %s.", plural(kind.Considered, "decision"), group(kind.Agreed))
		switch {
		case kind.Baseline != nil:
			fmt.Fprintf(b, " Always recommending `%s`, the option chosen most often in these same decisions, would have agreed on %s.",
				kind.Baseline.Option, group(kind.Baseline.Group))
		case kind.BaselineTied:
			b.WriteString(" No single option was chosen most often.")
		}
		fmt.Fprintf(b, "\n\nLeft out: %d decided faster than the minimum wait, %d with no measured wait, %d automatic, %d by a person with no recorded choice.\n",
			kind.Rapid, kind.UnknownWait, kind.Automatic, kind.ChoiceNotRecorded)
		if kind.SingleOption > 0 {
			fmt.Fprintf(b, "Also left out: %d with only one allowed option.\n", kind.SingleOption)
		}
		if len(kind.Options) == 0 {
			continue
		}
		b.WriteString("\n| Person chose | Decisions |")
		for _, option := range kind.Options {
			fmt.Fprintf(b, " Advice said `%s` |", option.Option)
		}
		b.WriteString(" Abstained | No advice | Matched |\n| --- | --- |")
		b.WriteString(strings.Repeat(" --- |", len(kind.Options)+3))
		b.WriteString("\n")
		for _, row := range kind.Options {
			if row.Chosen == 0 {
				continue
			}
			fmt.Fprintf(b, "| `%s` | %d |", row.Option, row.Chosen)
			for _, option := range kind.Options {
				fmt.Fprintf(b, " %d |", row.Advice[option.Option])
			}
			fmt.Fprintf(b, " %d | %d | %s |\n", row.Abstained, row.NoAdvice, group(row.Matched))
		}
		b.WriteString("\n| Advice recommended | Times | Person chose another |\n| --- | --- | --- |\n")
		for _, row := range kind.Options {
			if row.Recommended > 0 {
				fmt.Fprintf(b, "| `%s` | %d | %s |\n", row.Option, row.Recommended, group(row.Rejected))
			}
		}
	}
}

func confidenceMarkdown(b *strings.Builder, report Report) {
	b.WriteString("\n## Agreement by stated confidence\n\n")
	if len(report.Confidence) == 0 {
		b.WriteString("No considered decision was scored.\n")
		return
	}
	b.WriteString("Scored considered decisions of every kind, fixed-option and free-text together.\n\n")
	b.WriteString("| Confidence | Scored | Agreed |\n| --- | --- | --- |\n")
	for _, level := range report.Confidence {
		fmt.Fprintf(b, "| `%s` | %d | %s |\n", level.Confidence, level.Scored, group(level.Agreed))
	}
}

func missingFactsMarkdown(b *strings.Builder, report Report) {
	m := report.MissingFacts
	b.WriteString("\n## Missing facts named by abstaining advice\n\n")
	fmt.Fprintf(b, "%s among the considered decisions of every kind. %d named at least one missing fact, %d in all, of which %d carry no label.\n",
		plural(m.Abstentions, "abstention"), m.NamingFacts, m.Facts, m.Unlabelled)
	if len(m.Labels) == 0 {
		return
	}
	b.WriteString("\n| Label | Cases | Facts |\n| --- | --- | --- |\n")
	for _, label := range m.Labels[:min(len(m.Labels), maxFactLabels)] {
		fmt.Fprintf(b, "| `%s` | %d | %d |\n", label.Label, label.Cases, label.Facts)
	}
	if more := len(m.Labels) - maxFactLabels; more > 0 {
		fmt.Fprintf(b, "\n%s not shown. The JSON report lists every label.\n", plural(more, "more label"))
	}
}
