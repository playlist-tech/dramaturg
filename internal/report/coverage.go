package report

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

type Coverage struct {
	CoverageCounts
	Automatic     int            `json:"automatic"`
	UnknownSource int            `json:"unknown_source"`
	ByKind        []KindCoverage `json:"by_kind"`
}

type KindCoverage struct {
	DecisionKind string `json:"decision_kind"`
	Options      string `json:"options"`
	CoverageCounts
}

type CoverageCounts struct {
	Human             int      `json:"human"`
	Recommended       Group    `json:"recommended"`
	Abstained         int      `json:"abstained"`
	Missing           int      `json:"missing"`
	Late              int      `json:"late"`
	Unusable          int      `json:"unusable"`
	MedianLeadSeconds *float64 `json:"median_lead_seconds,omitempty"`
}

func coverageOptions(count *int) string {
	switch {
	case count == nil:
		return "unknown"
	case *count == 0:
		return "free_text"
	case *count == 1:
		return "single"
	default:
		return "multiple"
	}
}

type coverageTally struct {
	CoverageCounts
	leads []float64
}

func coverage(results []backtest.Result, minCases int) *Coverage {
	type key struct{ kind, options string }
	var all coverageTally
	rows := make(map[key]*coverageTally)
	c := &Coverage{ByKind: []KindCoverage{}}
	for _, r := range results {
		switch r.Source {
		case sourceAutomatic:
			c.Automatic++
		case sourceHuman:
			k := key{kindName(r), coverageOptions(r.OptionCount)}
			if rows[k] == nil {
				rows[k] = &coverageTally{}
			}
			all.add(r)
			rows[k].add(r)
		default:
			c.UnknownSource++
		}
	}
	c.CoverageCounts = all.summary(minCases)
	for k, row := range rows {
		c.ByKind = append(c.ByKind, KindCoverage{DecisionKind: k.kind, Options: k.options, CoverageCounts: row.summary(minCases)})
	}
	slices.SortFunc(c.ByKind, func(a, b KindCoverage) int {
		if a.DecisionKind != b.DecisionKind {
			return strings.Compare(a.DecisionKind, b.DecisionKind)
		}
		return strings.Compare(a.Options, b.Options)
	})
	return c
}

func (c *coverageTally) add(r backtest.Result) {
	c.Human++
	lead, err := time.ParseDuration(r.AdviceLead)
	switch {
	case r.Failure == backtest.FailureAdviceAfterDecision:
		c.Late++
	case r.Failure == backtest.FailureRecipientChanged || r.Failure == backtest.FailureRecipientUnverified:
		c.Unusable++
	case r.Advice == nil && r.Failure == record.OutcomeNoAdvice:
		c.Missing++
	case err != nil || lead <= 0 || r.Advice == nil:
		c.Unusable++
	case r.Advice.Verdict == format.VerdictAbstain:
		c.Abstained++
	case r.Advice.Verdict == format.VerdictRecommend:
		c.leads = append(c.leads, lead.Seconds())
	default:
		c.Unusable++
	}
}

func (c *coverageTally) summary(minCases int) CoverageCounts {
	c.Recommended = rate(len(c.leads), c.Human, minCases)
	if len(c.leads) > 0 {
		slices.Sort(c.leads)
		median := middle(c.leads)
		c.MedianLeadSeconds = &median
	}
	return c.CoverageCounts
}

func medianLead(c CoverageCounts) string {
	if c.MedianLeadSeconds == nil {
		return notReported
	}
	lead := *c.MedianLeadSeconds
	switch {
	case lead < 0.001:
		return "under 1ms"
	case lead < 1:
		return time.Duration(math.Round(lead * float64(time.Second))).Round(time.Millisecond).String()
	default:
		return seconds(lead)
	}
}

func coverageMarkdown(b *strings.Builder, c *Coverage) {
	b.WriteString("## Recommendation coverage\n\n")
	b.WriteString("Coverage counts recommendations recorded before a person decided, including quick decisions and those with only one option. It does not measure whether anyone saw them.\n\n")
	b.WriteString("| Human decisions | Recommended | Abstained | No attachment | Late | Unusable |\n| --- | --- | --- | --- | --- | --- |\n")
	fmt.Fprintf(b, "| %d | %s | %d | %d | %d | %d |\n\n", c.Human, group(c.Recommended), c.Abstained, c.Missing, c.Late, c.Unusable)
	if c.MedianLeadSeconds != nil {
		fmt.Fprintf(b, "Median lead time for recommendations was %s. ", medianLead(c.CoverageCounts))
	}
	fmt.Fprintf(b, "Excluded %s and %s with an unknown source.\n\n", plural(c.Automatic, "automatic decision"), plural(c.UnknownSource, "case"))
	if len(c.ByKind) == 0 {
		return
	}
	b.WriteString("### Coverage by decision kind\n\n")
	b.WriteString("| Decision kind | Options | Human decisions | Recommended | Abstained | No attachment | Late | Unusable | Median lead |\n| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	labels := map[string]string{"free_text": "Free text", "single": "Single", "multiple": "Multiple", "unknown": "Unknown"}
	for _, row := range c.ByKind {
		fmt.Fprintf(b, "| `%s` | %s | %d | %s | %d | %d | %d | %d | %s |\n", row.DecisionKind, labels[row.Options],
			row.Human, group(row.Recommended), row.Abstained, row.Missing, row.Late, row.Unusable, medianLead(row.CoverageCounts))
	}
	b.WriteString("\n")
}
