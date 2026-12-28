package lessons

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/schemas"
)

const (
	SchemaVersion  = "v1"
	StatusProposed = "proposed"

	sourceHuman = "human"
)

type CaseRef struct {
	CaseID       string `json:"case_id"`
	CaseRevision string `json:"case_revision"`
	DecidedAt    string `json:"decided_at"`
}

type Proposal struct {
	ID              string    `json:"id"`
	Status          string    `json:"status"`
	Scope           string    `json:"scope"`
	DecisionKind    string    `json:"decision_kind"`
	PersonID        string    `json:"person_id"`
	ChosenOption    string    `json:"chosen_option,omitempty"`
	Supporting      []CaseRef `json:"supporting"`
	Counterexamples []CaseRef `json:"counterexamples"`
	Examined        int       `json:"examined"`
	AlreadyAgreed   int       `json:"already_agreed"`
	Earliest        string    `json:"earliest"`
	Latest          string    `json:"latest"`
	ProposedText    string    `json:"proposed_text,omitempty"`
	Draft           *Draft    `json:"draft,omitempty"`
}

type Skipped struct {
	Routed             int `json:"routed,omitempty"`
	Counterfactual     int `json:"counterfactual"`
	NotHuman           int `json:"not_human"`
	NoComparison       int `json:"no_comparison"`
	NoScope            int `json:"no_scope"`
	SingleOption       int `json:"single_option"`
	OptionsNotRecorded int `json:"options_not_recorded"`
	NoDecision         int `json:"no_decision"`
	NoPerson           int `json:"no_person"`
}

type File struct {
	SchemaVersion string     `json:"schema_version"`
	MinCases      int        `json:"min_cases"`
	Proposals     []Proposal `json:"proposals"`
	BelowMinimum  int        `json:"below_minimum"`
	Skipped       Skipped    `json:"skipped"`
}

type groupKey struct {
	scope, kind, person string
}

type observed struct {
	ref     CaseRef
	at      time.Time
	chosen  string
	agreed  bool
	fixed   bool
	ordinal int
}

func Build(results []backtest.Result, set decisions.Set, minCases int) (File, error) {
	if minCases < 1 {
		return File{}, errors.New("min cases must be at least 1")
	}
	file := File{SchemaVersion: SchemaVersion, MinCases: minCases, Proposals: []Proposal{}}
	groups := make(map[groupKey][]observed)
	seen := make(map[decisionKey]bool)
	for i, r := range results {
		if identity := (decisionKey{r.Scope, r.CaseID, r.CaseRevision}); r.CaseID != "" && r.CaseRevision != "" {
			if seen[identity] {
				return File{}, fmt.Errorf("case %q revision %q has more than one result; each decision can be counted once", r.CaseID, r.CaseRevision)
			}
			seen[identity] = true
		}
		switch {
		case r.Counterfactual:
			file.Skipped.Counterfactual++
			continue
		case r.Source != sourceHuman:
			file.Skipped.NotHuman++
			continue
		case r.Routed():
			file.Skipped.Routed++
			continue
		case r.Agreed == nil || (r.Status != backtest.StatusExact && r.Status != backtest.StatusJudged):
			file.Skipped.NoComparison++
			continue
		case r.Scope == "":
			file.Skipped.NoScope++
			continue
		case r.OptionCount != nil && (*r.OptionCount == 1 || r.ChosenOption != "" && *r.OptionCount < 2):
			file.Skipped.SingleOption++
			continue
		case r.ChosenOption != "" && r.OptionCount == nil:
			file.Skipped.OptionsNotRecorded++
			continue
		}
		d, found := set.Find(r.Scope, r.CaseID, r.CaseRevision)
		if !found {
			file.Skipped.NoDecision++
			continue
		}
		if d.Settlement != r.Settlement || d.Source != r.Source || d.OptionID != r.ChosenOption || (r.DecisionDigest != "" && r.DecisionDigest != backtest.DecisionDigest(d)) {
			return File{}, fmt.Errorf("case %q revision %q: the decisions file does not match the result; use the decisions the results were scored against", r.CaseID, r.CaseRevision)
		}
		if d.AskedPersonID == "" {
			file.Skipped.NoPerson++
			continue
		}
		at := d.DecidedAt.UTC()
		key := groupKey{r.Scope, r.DecisionKind, d.AskedPersonID}
		groups[key] = append(groups[key], observed{
			ref:     CaseRef{CaseID: r.CaseID, CaseRevision: r.CaseRevision, DecidedAt: at.Format(time.RFC3339Nano)},
			at:      at,
			chosen:  r.ChosenOption,
			agreed:  *r.Agreed,
			fixed:   r.ChosenOption != "",
			ordinal: i,
		})
	}
	for key, cases := range groups {
		for _, option := range corrected(cases) {
			p := propose(key, option, cases)
			if len(p.Supporting) < minCases {
				file.BelowMinimum++
				continue
			}
			file.Proposals = append(file.Proposals, p)
		}
	}
	slices.SortFunc(file.Proposals, func(a, b Proposal) int {
		return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.DecisionKind, b.DecisionKind),
			cmp.Compare(a.PersonID, b.PersonID), cmp.Compare(a.ChosenOption, b.ChosenOption))
	})
	return file, nil
}

func corrected(cases []observed) []string {
	var options []string
	for _, c := range cases {
		if !c.agreed && !slices.Contains(options, c.chosen) {
			options = append(options, c.chosen)
		}
	}
	slices.Sort(options)
	return options
}

func propose(key groupKey, option string, cases []observed) Proposal {
	p := Proposal{
		ID:              identity(key, option),
		Status:          StatusProposed,
		Scope:           key.scope,
		DecisionKind:    key.kind,
		PersonID:        key.person,
		ChosenOption:    option,
		Supporting:      []CaseRef{},
		Counterexamples: []CaseRef{},
		Examined:        len(cases),
	}
	ordered := slices.Clone(cases)
	slices.SortFunc(ordered, func(a, b observed) int {
		return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.ref.CaseID, b.ref.CaseID), cmp.Compare(a.ordinal, b.ordinal))
	})
	for _, c := range ordered {
		switch {
		case c.chosen == option && !c.agreed:
			p.Supporting = append(p.Supporting, c.ref)
		case c.chosen == option:
			p.AlreadyAgreed++
		case c.fixed && option != "":
			p.Counterexamples = append(p.Counterexamples, c.ref)
		}
	}
	if len(p.Supporting) > 0 {
		p.Earliest = p.Supporting[0].DecidedAt
		p.Latest = p.Supporting[len(p.Supporting)-1].DecidedAt
	}
	return p
}

func identity(key groupKey, option string) string {
	h := sha256.New()
	for _, part := range []string{key.scope, key.kind, key.person, option} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return "lesson-" + hex.EncodeToString(h.Sum(nil))[:16]
}

func Marshal(file File) ([]byte, error) {
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func Parse(data []byte) (File, error) {
	var file File
	if err := format.DecodeDocument(data, schemas.LessonsSchemaJSON, &file); err != nil {
		return File{}, fmt.Errorf("lessons: %w", err)
	}
	skipped := file.Skipped
	for _, count := range []int{
		file.BelowMinimum, skipped.Counterfactual, skipped.NotHuman, skipped.Routed, skipped.NoComparison, skipped.NoScope,
		skipped.SingleOption, skipped.OptionsNotRecorded, skipped.NoDecision, skipped.NoPerson,
	} {
		if count < 0 {
			return File{}, errors.New("lessons: counts must not be negative")
		}
	}
	if file.MinCases < 1 {
		return File{}, errors.New("lessons min_cases: must be at least 1")
	}
	seen := make(map[string]bool)
	for i, p := range file.Proposals {
		if p.AlreadyAgreed < 0 {
			return File{}, fmt.Errorf("lessons proposals[%d].already_agreed: must not be negative", i)
		}
		if seen[p.ID] {
			return File{}, fmt.Errorf("lessons proposals[%d].id: duplicate id", i)
		}
		seen[p.ID] = true
		if len(p.Supporting)+len(p.Counterexamples)+p.AlreadyAgreed > p.Examined {
			return File{}, fmt.Errorf("lessons proposals[%d].examined: fewer cases examined than listed", i)
		}
		if order, err := format.CompareRFC3339(p.Earliest, p.Latest); err != nil || order > 0 {
			return File{}, fmt.Errorf("lessons proposals[%d]: expected earliest at or before latest", i)
		}
		drafted := p.Draft != nil && p.Draft.Status == DraftDrafted
		if drafted != (p.ProposedText != "") {
			return File{}, fmt.Errorf("lessons proposals[%d].proposed_text: expected text exactly when a draft was produced", i)
		}
		if p.Draft != nil && ((p.Draft.Status == DraftFailed) != (p.Draft.Failure != "") || p.Draft.StatedReasons < 0 || p.Draft.StatedReasons > len(p.Supporting)+len(p.Counterexamples)) {
			return File{}, fmt.Errorf("lessons proposals[%d].draft: expected a failure exactly on a failed draft and no more stated reasons than cases", i)
		}
	}
	return file, nil
}
