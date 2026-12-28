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

type Options struct {
	Rules        Requirements
	MinHumanWait *time.Duration
}

type Summary struct {
	MinHumanWait   string   `json:"min_human_wait,omitempty"`
	UnmatchedKinds []string `json:"unmatched_evidence_kinds,omitempty"`
	SchemaVersion  string   `json:"schema_version"`
	Cases          int      `json:"cases"`
	InvalidCases   int      `json:"invalid_cases"`
	Groups         []Group  `json:"groups"`
}

type Group struct {
	Routed              bool           `json:"routed,omitempty"`
	Recorded            int            `json:"recorded"`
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
	Baseline            Baseline       `json:"baseline"`
}

type Wait struct {
	Considered    int      `json:"considered"`
	Rapid         int      `json:"rapid"`
	Measured      int      `json:"measured"`
	Unknown       int      `json:"unknown"`
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P90Seconds    *float64 `json:"p90_seconds,omitempty"`
}

type Baseline struct {
	Eligible     int `json:"eligible"`
	Predicted    int `json:"predicted"`
	Correct      int `json:"correct"`
	NoHistory    int `json:"no_history"`
	Tied         int `json:"tied"`
	MissingTime  int `json:"missing_time"`
	SingleOption int `json:"single_option"`
}

type cohort struct {
	Group
	keys      map[string]bool
	waits     []float64
	histories map[string][]choice
}

func Inspect(dir, decisionsPath string, opts Options) (Summary, error) {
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
	if opts.MinHumanWait != nil {
		result.MinHumanWait = opts.MinHumanWait.String()
	}
	type groupKey struct {
		scope, kind string
		routed      bool
	}
	groups := map[groupKey]*cohort{}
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
		d, _ := set.Find(c.Scope, c.ID, c.Revision)
		key := groupKey{c.Scope, c.DecisionKind, d.Routed()}
		g := groups[key]
		if g == nil {
			g = &cohort{
				Group: Group{
					Routed:        key.routed,
					Scope:         record.Token(c.Scope),
					DecisionKind:  record.Token(c.DecisionKind),
					EvidenceCheck: newEvidenceCheck(opts.Rules[c.DecisionKind]),
				},
				keys:      map[string]bool{},
				histories: map[string][]choice{},
			}
			groups[key] = g
		}
		g.add(c, set, opts.MinHumanWait)
	}
	if result.Cases == 0 {
		return Summary{}, errors.New("no *.case.json files in cases directory")
	}
	seenKinds := map[string]bool{}
	for key, g := range groups {
		seenKinds[key.kind] = true
		result.Groups = append(result.Groups, g.finish())
	}
	for kind := range opts.Rules {
		if !seenKinds[kind] {
			result.UnmatchedKinds = append(result.UnmatchedKinds, record.Token(kind))
		}
	}
	slices.Sort(result.UnmatchedKinds)
	slices.SortFunc(result.Groups, func(a, b Group) int {
		if a.Routed != b.Routed {
			if a.Routed {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.DecisionKind, b.DecisionKind))
	})
	return result, nil
}

func (g *cohort) add(c format.Case, set decisions.Set, minimum *time.Duration) {
	g.Cases++
	if len(c.Evidence) > 0 {
		g.WithEvidence++
	}
	if c.BlockerKey != "" {
		g.WithBlockerKey++
		g.keys[c.BlockerKey] = true
	}
	if g.EvidenceCheck != nil {
		g.EvidenceCheck.observe(c.Evidence)
	}
	d, err := set.Lookup(c)
	if errors.Is(err, decisions.ErrNotFound) {
		g.Unmatched++
		return
	}
	g.Recorded++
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
	eligible := minimum == nil
	if d.HumanWait == "" {
		g.HumanWait.Unknown++
	} else {
		g.HumanWait.Measured++
		duration, _ := time.ParseDuration(d.HumanWait)
		if minimum != nil && duration < *minimum {
			g.HumanWait.Rapid++
		} else {
			eligible = true
			g.waits = append(g.waits, duration.Seconds())
		}
	}
	if len(c.Options) == 0 {
		g.HumanText++
		return
	}
	g.HumanFixed++
	if len(c.Options) == 1 {
		g.Baseline.SingleOption++
		return
	}
	if !eligible {
		return
	}
	g.Baseline.Eligible++
	if c.AskedAt == "" {
		g.Baseline.MissingTime++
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
	g.HumanWait.Considered = n
	if n > 0 {
		slices.Sort(g.waits)
		median := (g.waits[(n-1)/2] + g.waits[n/2]) / 2
		p90 := g.waits[n-1-n/10]
		g.HumanWait.MedianSeconds = &median
		g.HumanWait.P90Seconds = &p90
	}
	for _, history := range g.histories {
		g.Baseline.evaluate(history)
	}
	return g.Group
}

type choice struct {
	asked, decided time.Time
	option         string
}

func (m *Baseline) evaluate(asks []choice) {
	answers := slices.Clone(asks)
	slices.SortFunc(asks, func(a, b choice) int { return a.asked.Compare(b.asked) })
	slices.SortFunc(answers, func(a, b choice) int { return a.decided.Compare(b.decided) })
	votes := map[string]int{}
	known := 0
	leader := ""
	tied := false
	for _, ask := range asks {
		for known < len(answers) && answers[known].decided.Before(ask.asked) {
			option := answers[known].option
			votes[option]++
			switch {
			case option == leader || votes[option] > votes[leader]:
				leader, tied = option, false
			case votes[option] == votes[leader]:
				tied = true
			}
			known++
		}
		switch {
		case known == 0:
			m.NoHistory++
		case tied:
			m.Tied++
		default:
			m.Predicted++
			if leader == ask.option {
				m.Correct++
			}
		}
	}
}
