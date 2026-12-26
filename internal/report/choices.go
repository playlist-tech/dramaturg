package report

import (
	"cmp"
	"regexp"
	"slices"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/record"
)

const noConfidence = "none"

var (
	confidenceOrder = []string{"high", "medium", "low"}
	factLabel       = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,63}): \S`)
)

type Cohorts struct {
	Considered         int `json:"considered"`
	Rapid              int `json:"rapid"`
	UnknownWait        int `json:"unknown_wait"`
	Automatic          int `json:"automatic"`
	NoDecision         int `json:"no_decision"`
	SingleOption       int `json:"single_option"`
	OptionsNotRecorded int `json:"options_not_recorded"`
}

type SingleOption struct {
	Cases     int `json:"cases"`
	Agreed    int `json:"agreed"`
	Disagreed int `json:"disagreed"`
	Abstained int `json:"abstained"`
	NoAdvice  int `json:"no_advice"`
}

type Choices struct {
	DecisionKind      string      `json:"decision_kind"`
	Considered        int         `json:"considered"`
	Rapid             int         `json:"rapid"`
	UnknownWait       int         `json:"unknown_wait"`
	Automatic         int         `json:"automatic"`
	SingleOption      int         `json:"single_option"`
	ChoiceNotRecorded int         `json:"choice_not_recorded"`
	EnoughData        bool        `json:"enough_data"`
	Agreed            Group       `json:"agreed"`
	Baseline          *Baseline   `json:"baseline,omitempty"`
	BaselineTied      bool        `json:"baseline_tied"`
	Options           []ChoiceRow `json:"options"`
}

type Baseline struct {
	Option string `json:"option"`
	Group
}

type ChoiceRow struct {
	Option      string         `json:"option"`
	Chosen      int            `json:"chosen"`
	Advice      map[string]int `json:"advice"`
	Abstained   int            `json:"abstained"`
	NoAdvice    int            `json:"no_advice"`
	Matched     Group          `json:"matched"`
	Recommended int            `json:"recommended"`
	Rejected    Group          `json:"rejected"`
}

type Confidence struct {
	Confidence string `json:"confidence"`
	Scored     int    `json:"scored"`
	Agreed     Group  `json:"agreed"`
}

type MissingFacts struct {
	Abstentions int         `json:"abstentions"`
	NamingFacts int         `json:"naming_facts"`
	Facts       int         `json:"facts"`
	Unlabelled  int         `json:"unlabelled"`
	Labels      []FactLabel `json:"labels"`
}

type FactLabel struct {
	Label string `json:"label"`
	Facts int    `json:"facts"`
	Cases int    `json:"cases"`
}

type cohort int

const (
	cohortConsidered cohort = iota
	cohortRapid
	cohortUnknownWait
	cohortAutomatic
	cohortNoDecision
	cohortSingleOption
)

func cohortOf(result backtest.Result, minimum *time.Duration) cohort {
	switch {
	case result.Source == sourceAutomatic:
		return cohortAutomatic
	case result.Source != sourceHuman:
		return cohortNoDecision
	case result.OptionCount != nil && *result.OptionCount == 1:
		return cohortSingleOption
	case minimum == nil:
		return cohortConsidered
	case result.HumanWait == "":
		return cohortUnknownWait
	}
	wait, err := time.ParseDuration(result.HumanWait)
	switch {
	case err != nil || wait < 0:
		return cohortUnknownWait
	case wait < *minimum:
		return cohortRapid
	}
	return cohortConsidered
}

func cohorts(results []backtest.Result, minimum *time.Duration) Cohorts {
	var out Cohorts
	for _, result := range results {
		switch cohortOf(result, minimum) {
		case cohortConsidered:
			out.Considered++
		case cohortRapid:
			out.Rapid++
		case cohortUnknownWait:
			out.UnknownWait++
		case cohortAutomatic:
			out.Automatic++
		case cohortSingleOption:
			out.SingleOption++
		default:
			out.NoDecision++
		}
		if result.Source == sourceHuman && result.OptionCount == nil {
			out.OptionsNotRecorded++
		}
	}
	return out
}

func singleOption(results []backtest.Result) *SingleOption {
	var out SingleOption
	for _, result := range results {
		if cohortOf(result, nil) != cohortSingleOption {
			continue
		}
		out.Cases++
		switch {
		case result.Agreed != nil && *result.Agreed:
			out.Agreed++
		case result.Agreed != nil:
			out.Disagreed++
		case result.Status == backtest.StatusAbstained:
			out.Abstained++
		default:
			out.NoAdvice++
		}
	}
	if out.Cases == 0 {
		return nil
	}
	return &out
}

func rate(count, of, minCases int) Group {
	group := Group{Count: count}
	if of > 0 && of >= minCases {
		share := float64(count) / float64(of)
		group.Rate = &share
	}
	return group
}

func kindName(result backtest.Result) string {
	if name := record.Token(result.DecisionKind); name != "" {
		return name
	}
	return unknownKind
}

func choices(results []backtest.Result, minCases int, minimum *time.Duration) []Choices {
	type table struct {
		Choices
		rows map[string]*ChoiceRow
	}
	byKind := map[string]*table{}
	for _, result := range results {
		if name := kindName(result); byKind[name] == nil && (result.ChosenOption != "" || result.Status == backtest.StatusExact) {
			byKind[name] = &table{Choices: Choices{DecisionKind: name}, rows: map[string]*ChoiceRow{}}
		}
	}
	for _, result := range results {
		kind := byKind[kindName(result)]
		if kind == nil {
			continue
		}
		group := cohortOf(result, minimum)
		freeText := result.Status == backtest.StatusJudged || result.JudgeRunID != ""
		switch {
		case group == cohortNoDecision:
			continue
		case group == cohortAutomatic:
			kind.Automatic++
			continue
		case group == cohortSingleOption:
			kind.SingleOption++
			continue
		case result.ChosenOption == "" && freeText:
			continue
		case result.ChosenOption == "":
			kind.ChoiceNotRecorded++
			continue
		case group == cohortRapid:
			kind.Rapid++
			continue
		case group == cohortUnknownWait:
			kind.UnknownWait++
			continue
		}
		row := func(option string) *ChoiceRow {
			option = record.Token(option)
			if kind.rows[option] == nil {
				kind.rows[option] = &ChoiceRow{Option: option, Advice: map[string]int{}}
			}
			return kind.rows[option]
		}
		kind.Considered++
		chosen := row(result.ChosenOption)
		chosen.Chosen++
		switch {
		case result.Status == backtest.StatusExact && result.Advice != nil:
			said := row(result.Advice.RecommendedOption)
			said.Recommended++
			chosen.Advice[said.Option]++
			if agreed(result) {
				kind.Agreed.Count++
				chosen.Matched.Count++
			} else {
				said.Rejected.Count++
			}
		case result.Status == backtest.StatusAbstained:
			chosen.Abstained++
		default:
			chosen.NoAdvice++
		}
	}

	out := make([]Choices, 0, len(byKind))
	for _, kind := range byKind {
		kind.EnoughData = kind.Considered > 0 && kind.Considered >= minCases
		kind.Agreed = rate(kind.Agreed.Count, kind.Considered, minCases)
		kind.Options = make([]ChoiceRow, 0, len(kind.rows))
		var leader *ChoiceRow
		for _, row := range kind.rows {
			row.Matched = rate(row.Matched.Count, row.Chosen, minCases)
			row.Rejected = rate(row.Rejected.Count, row.Recommended, minCases)
			kind.Options = append(kind.Options, *row)
			switch {
			case row.Chosen == 0:
			case leader == nil || row.Chosen > leader.Chosen:
				leader, kind.BaselineTied = row, false
			case row.Chosen == leader.Chosen:
				kind.BaselineTied = true
			}
		}
		if leader != nil && !kind.BaselineTied {
			kind.Baseline = &Baseline{Option: leader.Option, Group: rate(leader.Chosen, kind.Considered, minCases)}
		}
		slices.SortFunc(kind.Options, func(a, b ChoiceRow) int { return cmp.Compare(a.Option, b.Option) })
		out = append(out, kind.Choices)
	}
	slices.SortFunc(out, func(a, b Choices) int { return cmp.Compare(a.DecisionKind, b.DecisionKind) })
	return out
}

func confidence(results []backtest.Result, minCases int, minimum *time.Duration) []Confidence {
	scored := map[string]int{}
	matched := map[string]int{}
	for _, result := range results {
		if result.Agreed == nil || cohortOf(result, minimum) != cohortConsidered {
			continue
		}
		level := noConfidence
		if result.Advice != nil && result.Advice.Confidence != "" {
			level = record.Token(result.Advice.Confidence)
		}
		scored[level]++
		if agreed(result) {
			matched[level]++
		}
	}
	out := make([]Confidence, 0, len(scored))
	for level, count := range scored {
		out = append(out, Confidence{Confidence: level, Scored: count, Agreed: rate(matched[level], count, minCases)})
	}
	rank := func(level string) int {
		if at := slices.Index(confidenceOrder, level); at >= 0 {
			return at
		}
		return len(confidenceOrder)
	}
	slices.SortFunc(out, func(a, b Confidence) int {
		return cmp.Or(cmp.Compare(rank(a.Confidence), rank(b.Confidence)), cmp.Compare(a.Confidence, b.Confidence))
	})
	return out
}

func missingFacts(results []backtest.Result, minimum *time.Duration) MissingFacts {
	out := MissingFacts{Labels: []FactLabel{}}
	labels := map[string]*FactLabel{}
	for _, result := range results {
		if result.Status != backtest.StatusAbstained || cohortOf(result, minimum) != cohortConsidered {
			continue
		}
		out.Abstentions++
		if result.Advice == nil || len(result.Advice.MissingFacts) == 0 {
			continue
		}
		out.NamingFacts++
		inCase := map[string]bool{}
		for _, fact := range result.Advice.MissingFacts {
			out.Facts++
			found := factLabel.FindStringSubmatch(fact)
			if found == nil {
				out.Unlabelled++
				continue
			}
			label := labels[found[1]]
			if label == nil {
				label = &FactLabel{Label: found[1]}
				labels[found[1]] = label
			}
			label.Facts++
			if !inCase[found[1]] {
				inCase[found[1]] = true
				label.Cases++
			}
		}
	}
	for _, label := range labels {
		out.Labels = append(out.Labels, *label)
	}
	slices.SortFunc(out.Labels, func(a, b FactLabel) int {
		return cmp.Or(cmp.Compare(b.Cases, a.Cases), cmp.Compare(b.Facts, a.Facts), cmp.Compare(a.Label, b.Label))
	})
	return out
}
