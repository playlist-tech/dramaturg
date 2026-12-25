package preflight

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

type Summary struct {
	UnmatchedKinds []string `json:"unmatched_evidence_kinds,omitempty"`
	SchemaVersion  string   `json:"schema_version"`
	Cases          int      `json:"cases"`
	InvalidCases   int      `json:"invalid_cases"`
	Groups         []Group  `json:"groups"`
}

type Group struct {
	EvidenceCheck       *EvidenceCheck `json:"evidence_check,omitempty"`
	Scope               string         `json:"scope"`
	DecisionKind        string         `json:"decision_kind"`
	Cases               int            `json:"cases"`
	HumanFixed          int            `json:"human_fixed"`
	HumanText           int            `json:"human_text"`
	Automatic           int            `json:"automatic"`
	Unmatched           int            `json:"unmatched"`
	InvalidDecisions    int            `json:"invalid_decisions"`
	WithEvidence        int            `json:"with_evidence"`
	WithBlockerKey      int            `json:"with_blocker_key"`
	DistinctBlockerKeys int            `json:"distinct_blocker_keys"`
	HumanWait           Wait           `json:"human_wait"`
	Majority            Majority       `json:"majority"`
}

type Wait struct {
	Measured      int      `json:"measured"`
	Unknown       int      `json:"unknown"`
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P90Seconds    *float64 `json:"p90_seconds,omitempty"`
}

type Majority struct {
	Predicted   int `json:"predicted"`
	Correct     int `json:"correct"`
	NoHistory   int `json:"no_history"`
	NoMajority  int `json:"no_majority"`
	MissingTime int `json:"missing_time"`
}

type cohort struct {
	Group
	keys      map[string]bool
	waits     []float64
	histories map[string][]choice
}

func Inspect(dir, decisionsPath string, rules Requirements) (Summary, error) {
	f, err := os.Open(decisionsPath)
	if err != nil {
		return Summary{}, err
	}
	defer f.Close()
	set, err := decisions.Read(f)
	if err != nil {
		return Summary{}, fmt.Errorf("decisions: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Summary{}, err
	}
	result := Summary{SchemaVersion: "v1", Groups: []Group{}}
	groups := map[[2]string]*cohort{}
	seen := map[[3]string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".case.json") {
			continue
		}
		result.Cases++
		c, err := format.ReadCaseFile(filepath.Join(dir, e.Name()))
		if err != nil {
			var pathErr *os.PathError
			if errors.As(err, &pathErr) {
				return Summary{}, err
			}
			result.InvalidCases++
			continue
		}
		identity := [3]string{c.Scope, c.ID, c.Revision}
		if seen[identity] {
			return Summary{}, errors.New("duplicate case identity in cases directory")
		}
		seen[identity] = true
		key := [2]string{c.Scope, c.DecisionKind}
		g := groups[key]
		if g == nil {
			g = &cohort{
				Group: Group{
					Scope:         record.Token(c.Scope),
					DecisionKind:  record.Token(c.DecisionKind),
					EvidenceCheck: newEvidenceCheck(rules[c.DecisionKind]),
				},
				keys:      map[string]bool{},
				histories: map[string][]choice{},
			}
			groups[key] = g
		}
		g.add(c, set)
	}
	if result.Cases == 0 {
		return Summary{}, errors.New("no *.case.json files in cases directory")
	}
	seenKinds := map[string]bool{}
	for key, g := range groups {
		seenKinds[key[1]] = true
		result.Groups = append(result.Groups, g.finish())
	}
	for kind := range rules {
		if !seenKinds[kind] {
			result.UnmatchedKinds = append(result.UnmatchedKinds, record.Token(kind))
		}
	}
	slices.Sort(result.UnmatchedKinds)
	slices.SortFunc(result.Groups, func(a, b Group) int {
		return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.DecisionKind, b.DecisionKind))
	})
	return result, nil
}

func (g *cohort) add(c format.Case, set decisions.Set) {
	g.Cases++
	if len(c.Evidence) > 0 {
		g.WithEvidence++
	}
	if c.BlockerKey != "" {
		g.WithBlockerKey++
		g.keys[c.BlockerKey] = true
	}
	d, err := set.Lookup(c)
	if errors.Is(err, decisions.ErrNotFound) {
		g.Unmatched++
		return
	}
	var asked time.Time
	if err == nil && c.AskedAt != "" {
		asked, err = format.ParseRFC3339DateTime(c.AskedAt)
	}
	if err != nil || (c.AskedAt != "" && d.DecidedAt.Before(asked)) {
		g.InvalidDecisions++
		return
	}
	if d.Source == "automatic" {
		g.Automatic++
		return
	}
	if g.EvidenceCheck != nil {
		g.EvidenceCheck.observe(c.Evidence)
	}
	if d.HumanWait != "" {
		duration, _ := time.ParseDuration(d.HumanWait)
		g.waits = append(g.waits, duration.Seconds())
	}
	if len(c.Options) == 0 {
		g.HumanText++
		return
	}
	g.HumanFixed++
	if c.AskedAt == "" {
		g.Majority.MissingTime++
		return
	}
	key := optionSet(c.Options)
	g.histories[key] = append(g.histories[key], choice{asked, d.DecidedAt, d.OptionID})
}

func optionSet(options []format.Option) string {
	ids := make([]string, len(options))
	for i, option := range options {
		ids[i] = option.ID
	}
	slices.Sort(ids)
	menu, _ := json.Marshal(ids)
	return string(menu)
}

func (g *cohort) finish() Group {
	g.DistinctBlockerKeys = len(g.keys)
	n := len(g.waits)
	g.HumanWait.Measured = n
	g.HumanWait.Unknown = g.HumanFixed + g.HumanText - n
	if n > 0 {
		slices.Sort(g.waits)
		median := (g.waits[(n-1)/2] + g.waits[n/2]) / 2
		p90 := g.waits[n-1-n/10]
		g.HumanWait.MedianSeconds = &median
		g.HumanWait.P90Seconds = &p90
	}
	for _, history := range g.histories {
		g.Majority.evaluate(history)
	}
	return g.Group
}

type choice struct {
	asked, decided time.Time
	option         string
}

func (m *Majority) evaluate(asks []choice) {
	answers := slices.Clone(asks)
	slices.SortFunc(asks, func(a, b choice) int { return a.asked.Compare(b.asked) })
	slices.SortFunc(answers, func(a, b choice) int { return a.decided.Compare(b.decided) })
	votes := map[string]int{}
	known := 0
	leader := ""
	for _, ask := range asks {
		for known < len(answers) && answers[known].decided.Before(ask.asked) {
			option := answers[known].option
			votes[option]++
			if votes[option] > votes[leader] {
				leader = option
			}
			known++
		}
		switch {
		case known == 0:
			m.NoHistory++
		case votes[leader] <= known/2:
			m.NoMajority++
		default:
			m.Predicted++
			if leader == ask.option {
				m.Correct++
			}
		}
	}
}
