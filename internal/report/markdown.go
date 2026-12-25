package report

import (
	"fmt"
	"math"
	"strings"
	"time"
)

const notReported = "not reported"

func Markdown(report Report) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Backtest report\n\n%s.\n\n", plural(report.Cases, "case"))

	b.WriteString("## Agreement by decision kind\n\n")
	fmt.Fprintf(&b, "Every rate is a share of all the cases of that kind. A kind with fewer than %d cases is shown as not enough data.\n\n", report.MinCases)
	b.WriteString("| Decision kind | Cases | Exact match | Judged match | Disagreed | Abstained | Failed | Comparison abstained | Not scored |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, kind := range report.Kinds {
		name := "`" + kind.DecisionKind + "`"
		if !kind.EnoughData {
			name += " (not enough data)"
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s | %s | %s | %s |\n", name, kind.Cases,
			group(kind.ExactMatch), group(kind.JudgedMatch), group(kind.Disagreed),
			group(kind.Abstained), group(kind.Failed), group(kind.ComparisonAbstained), group(kind.NotScored))
	}

	a := report.Agreements
	b.WriteString("\n## Agreements with a decision that later went wrong\n\n")
	fmt.Fprintf(&b, "Agreements: %d. With a decision that later went wrong: %d.\n\n", a.Total, a.WentWrong)
	b.WriteString("| What happened afterwards | Agreements |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| Clean | %d |\n| Reopened | %d |\n| Reverted | %d |\n| Rolled back | %d |\n| Unknown | %d |\n",
		a.Clean, a.Reopened, a.Reverted, a.RolledBack, a.Unknown)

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
	if report.RunnerTime.MedianMS == nil {
		b.WriteString("No case was timed.\n")
	} else {
		fmt.Fprintf(&b, "Median %s, 90th percentile %s, over %s.\n",
			milliseconds(*report.RunnerTime.MedianMS), milliseconds(*report.RunnerTime.P90MS), plural(report.RunnerTime.Cases, "case"))
	}
	fmt.Fprintf(&b, "\nCases where no runner was started, which have no time: %d.\n", report.RunnerTime.NotRun)

	w := report.HumanWait
	b.WriteString("\n## How long decisions waited on a person\n\n")
	if w.MedianSeconds == nil {
		b.WriteString("No wait was measured.\n")
	} else {
		fmt.Fprintf(&b, "Median %s, 90th percentile %s, over %s.\n",
			seconds(*w.MedianSeconds), seconds(*w.P90Seconds), plural(w.Measured, "measured decision"))
	}
	fmt.Fprintf(&b, "\nNot applicable (decided automatically): %d. Wait not known: %d.\n", w.NotApplicable, w.Unknown)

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
