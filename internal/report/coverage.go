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
	Human             int      `json:"human"`
	Recommended       Group    `json:"recommended"`
	Abstained         int      `json:"abstained"`
	Missing           int      `json:"missing"`
	Late              int      `json:"late"`
	Unusable          int      `json:"unusable"`
	Automatic         int      `json:"automatic"`
	UnknownSource     int      `json:"unknown_source"`
	MedianLeadSeconds *float64 `json:"median_lead_seconds,omitempty"`
}

func coverage(results []backtest.Result, minCases int) *Coverage {
	var c Coverage
	var leads []float64
	for _, r := range results {
		switch r.Source {
		case sourceAutomatic:
			c.Automatic++
			continue
		case sourceHuman:
			c.Human++
		default:
			c.UnknownSource++
			continue
		}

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
			leads = append(leads, lead.Seconds())
		default:
			c.Unusable++
		}
	}
	c.Recommended = rate(len(leads), c.Human, minCases)
	if len(leads) > 0 {
		slices.Sort(leads)
		median := middle(leads)
		c.MedianLeadSeconds = &median
	}
	return &c
}

func coverageMarkdown(b *strings.Builder, c *Coverage) {
	b.WriteString("## Recommendation coverage\n\n")
	b.WriteString("Coverage counts recommendations recorded before a person decided, including quick decisions and those with only one option. It does not measure whether anyone saw them.\n\n")
	b.WriteString("| Human decisions | Recommended | Abstained | No attachment | Late | Unusable |\n| --- | --- | --- | --- | --- | --- |\n")
	fmt.Fprintf(b, "| %d | %s | %d | %d | %d | %d |\n\n", c.Human, group(c.Recommended), c.Abstained, c.Missing, c.Late, c.Unusable)
	if c.MedianLeadSeconds != nil {
		lead := *c.MedianLeadSeconds
		label := seconds(lead)
		switch {
		case lead < 0.001:
			label = "under 1ms"
		case lead < 1:
			label = time.Duration(math.Round(lead * float64(time.Second))).Round(time.Millisecond).String()
		}
		fmt.Fprintf(b, "Median lead time for recommendations was %s. ", label)
	}
	fmt.Fprintf(b, "Excluded %s and %s with an unknown source.\n\n", plural(c.Automatic, "automatic decision"), plural(c.UnknownSource, "case"))
}
