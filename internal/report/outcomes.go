package report

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/schemas"
)

type observation struct {
	decisionKey
	DecidedAt string `json:"decided_at"`
	Signals   []struct {
		Kind       string `json:"kind"`
		ObservedAt string `json:"observed_at"`
	} `json:"signals"`
}

type outcomeState int

const (
	outcomeUnknown outcomeState = iota
	outcomePending
	outcomeClean
	outcomeAdverse
)

type Outcomes struct {
	cutoff       string
	horizon      time.Duration
	observations map[decisionKey]outcomeState
}

func ReadOutcomes(path string) (Outcomes, error) {
	data, err := format.ReadBoundedFile(path)
	if err != nil {
		return Outcomes{}, err
	}
	return parseOutcomes(data)
}

func ParseOutcomes(data []byte) (Outcomes, error) {
	return parseOutcomes(data)
}

func parseOutcomes(data []byte) (Outcomes, error) {
	var doc struct {
		Cutoff    string        `json:"observed_through"`
		Horizon   string        `json:"horizon"`
		Decisions []observation `json:"decisions"`
	}
	if err := format.DecodeDocument(data, schemas.OutcomesSchemaJSON, &doc); err != nil {
		return Outcomes{}, fmt.Errorf("outcomes: %w", err)
	}
	horizon, err := time.ParseDuration(doc.Horizon)
	if err != nil || horizon <= 0 {
		return Outcomes{}, errors.New("horizon must be a positive duration")
	}
	observed := Outcomes{cutoff: doc.Cutoff, horizon: horizon, observations: map[decisionKey]outcomeState{}}
	for i, row := range doc.Decisions {
		if _, exists := observed.observations[row.decisionKey]; exists {
			return Outcomes{}, fmt.Errorf("decisions[%d] repeats a case revision in this scope", i)
		}
		state, err := row.classify(doc.Cutoff, horizon)
		if err != nil {
			return Outcomes{}, fmt.Errorf("decisions[%d].%w", i, err)
		}
		observed.observations[row.decisionKey] = state
	}
	return observed, nil
}

func (row observation) classify(cutoff string, horizon time.Duration) (outcomeState, error) {
	if order, err := format.CompareRFC3339(row.DecidedAt, cutoff); err != nil || order > 0 {
		return outcomeUnknown, errors.New("decided_at must be at or before observed_through")
	}
	state := outcomePending
	end, err := format.CompareRFC3339After(row.DecidedAt, horizon, cutoff)
	if err != nil {
		return outcomeUnknown, err
	}
	if end <= 0 {
		state = outcomeClean
	}
	for j, signal := range row.Signals {
		start, err := format.CompareRFC3339(row.DecidedAt, signal.ObservedAt)
		if err != nil || start > 0 {
			return outcomeUnknown, fmt.Errorf("signals[%d].observed_at precedes decided_at", j)
		}
		if order, err := format.CompareRFC3339(signal.ObservedAt, cutoff); err != nil || order > 0 {
			return outcomeUnknown, fmt.Errorf("signals[%d].observed_at exceeds observed_through", j)
		}
		order, err := format.CompareRFC3339After(row.DecidedAt, horizon, signal.ObservedAt)
		if err != nil {
			return outcomeUnknown, err
		}
		if order >= 0 {
			state = outcomeAdverse
		}
	}
	return state, nil
}

type OutcomeCounts struct {
	Decisions int `json:"decisions"`
	Adverse   int `json:"adverse"`
	Clean     int `json:"clean"`
	Pending   int `json:"pending"`
	Unknown   int `json:"unknown"`
}

type OutcomeGroups struct {
	All       OutcomeCounts `json:"all"`
	Agreed    OutcomeCounts `json:"agreed"`
	Disagreed OutcomeCounts `json:"disagreed"`
	Unscored  OutcomeCounts `json:"unscored_advice"`
}

type KindOutcomes struct {
	Routed       bool   `json:"routed,omitempty"`
	DecisionKind string `json:"decision_kind"`
	OutcomeGroups
}

type FollowUp struct {
	Routed          *OutcomeGroups `json:"routed,omitempty"`
	ObservedThrough string         `json:"observed_through"`
	Horizon         string         `json:"horizon"`
	OutcomeGroups
	ByKind        []KindOutcomes `json:"by_kind"`
	OutsideCohort int            `json:"outside_cohort"`
}

func (c *OutcomeCounts) add(state outcomeState) {
	c.Decisions++
	switch state {
	case outcomeAdverse:
		c.Adverse++
	case outcomeClean:
		c.Clean++
	case outcomePending:
		c.Pending++
	default:
		c.Unknown++
	}
}

func (g *OutcomeGroups) add(state outcomeState, r backtest.Result) {
	g.All.add(state)
	if r.Advice == nil || r.Advice.Verdict != format.VerdictRecommend {
		return
	}
	switch {
	case r.Agreed == nil:
		g.Unscored.add(state)
	case *r.Agreed:
		g.Agreed.add(state)
	default:
		g.Disagreed.add(state)
	}
}

func (obs Outcomes) Summarize(results []backtest.Result) (*FollowUp, error) {
	summary := &FollowUp{ObservedThrough: obs.cutoff, Horizon: obs.horizon.String(), ByKind: []KindOutcomes{}, OutsideCohort: len(obs.observations)}
	seen := map[decisionKey]bool{}
	type group struct {
		kind   string
		routed bool
	}
	kinds := map[group]*KindOutcomes{}
	for _, r := range results {
		if r.Source != sourceHuman && r.Source != sourceAutomatic {
			continue
		}
		key := decisionKey{r.Scope, r.CaseID, r.CaseRevision}
		if seen[key] {
			return nil, errors.New("results repeat a decision for this scope, case and revision")
		}
		seen[key] = true
		state, ok := obs.observations[key]
		if ok {
			summary.OutsideCohort--
		}
		kind := group{kindName(r), r.Routed()}
		if kinds[kind] == nil {
			kinds[kind] = &KindOutcomes{DecisionKind: kind.kind, Routed: kind.routed}
		}
		kinds[kind].add(state, r)
		if r.Routed() {
			if summary.Routed == nil {
				summary.Routed = &OutcomeGroups{}
			}
			summary.Routed.add(state, r)
		} else {
			summary.add(state, r)
		}
	}
	for _, group := range kinds {
		summary.ByKind = append(summary.ByKind, *group)
	}
	slices.SortFunc(summary.ByKind, func(a, b KindOutcomes) int {
		if a.Routed != b.Routed {
			if a.Routed {
				return 1
			}
			return -1
		}
		return strings.Compare(a.DecisionKind, b.DecisionKind)
	})
	return summary, nil
}

func followUpMarkdown(b *strings.Builder, f *FollowUp) {
	b.WriteString("\n## Decision follow-up\n\n")
	fmt.Fprintf(b, "Observed through %s with a %s window per decision. %d linked records fell outside this cohort.\n\n", f.ObservedThrough, f.Horizon, f.OutsideCohort)
	b.WriteString("| Decision kind | Advice | Decisions | Adverse | Mature and clean | Pending | Unknown |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	show := func(kind string, g OutcomeGroups) {
		row := func(name string, c OutcomeCounts) {
			fmt.Fprintf(b, "| %s | %s | %d | %d | %d | %d | %d |\n", kind, name, c.Decisions, c.Adverse, c.Clean, c.Pending, c.Unknown)
		}
		row("All", g.All)
		row("Agreed", g.Agreed)
		row("Disagreed", g.Disagreed)
		if g.Unscored.Decisions > 0 {
			row("Unscored", g.Unscored)
		}
	}
	if f.Routed != nil {
		show("Local decisions", f.OutcomeGroups)
		show("Routed decisions", *f.Routed)
	} else {
		show("All decisions", f.OutcomeGroups)
	}
	for _, kind := range f.ByKind {
		label := "`" + kind.DecisionKind + "`"
		if kind.Routed {
			label += " (routed)"
		}
		show(label, kind.OutcomeGroups)
	}
	b.WriteString("\nThe advice rows cover recommendations only. A linked signal indicates an observed outcome. It cannot establish causation.\n")
}
