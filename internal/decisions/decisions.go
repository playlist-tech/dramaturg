package decisions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/schemas"
)

var ErrNotFound = errors.New("no recorded decision for this case revision")

type File struct {
	SchemaVersion string     `json:"schema_version"`
	Decisions     []Decision `json:"decisions"`
}

type Hold struct {
	Since    time.Time `json:"since"`
	Until    time.Time `json:"until"`
	rawSince string
	rawUntil string
}

func (h Hold) SinceRFC3339() string {
	if h.rawSince != "" {
		return h.rawSince
	}
	return h.Since.UTC().Format(time.RFC3339Nano)
}

func (h Hold) UntilRFC3339() string {
	if h.rawUntil != "" {
		return h.rawUntil
	}
	return h.Until.UTC().Format(time.RFC3339Nano)
}

func (h Hold) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Since string `json:"since"`
		Until string `json:"until"`
	}{
		Since: h.SinceRFC3339(),
		Until: h.UntilRFC3339(),
	})
}

func (h *Hold) UnmarshalJSON(data []byte) error {
	var raw struct {
		Since string `json:"since"`
		Until string `json:"until"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	since, err := format.ParseRFC3339DateTime(raw.Since)
	if err != nil {
		return fmt.Errorf("since: %w", err)
	}
	until, err := format.ParseRFC3339DateTime(raw.Until)
	if err != nil {
		return fmt.Errorf("until: %w", err)
	}
	*h = Hold{
		Since:    since,
		Until:    until,
		rawSince: raw.Since,
		rawUntil: raw.Until,
	}
	return nil
}

type Settlement struct {
	ResolvedVia string `json:"resolved_via,omitempty"`
	ResolvedBy  string `json:"resolved_by,omitempty"`
}

func (s Settlement) Routed() bool {
	return s.ResolvedVia == "routed"
}

func (s Settlement) ValidFor(source string) bool {
	if s == (Settlement{}) {
		return true
	}
	if s.ResolvedVia == "" {
		return s.ResolvedBy == "policy" && source == "automatic"
	}
	if s.ResolvedVia != "local" && !s.Routed() {
		return false
	}
	return s.ResolvedBy == "person" && source == "human" || s.ResolvedBy == "policy" && source == "automatic"
}

type Decision struct {
	Settlement
	AnsweredPersonID string    `json:"answered_person_id,omitempty"`
	Scope            string    `json:"scope,omitempty"`
	CaseID           string    `json:"case_id"`
	CaseRevision     string    `json:"case_revision"`
	Source           string    `json:"source"`
	DecidedAt        time.Time `json:"decided_at"`
	OptionID         string    `json:"option_id,omitempty"`
	Answer           string    `json:"answer,omitempty"`
	AskedPersonID    string    `json:"asked_person_id,omitempty"`
	HumanWait        string    `json:"human_wait,omitempty"`
	Holds            []Hold    `json:"holds,omitempty"`
	Outcome          string    `json:"outcome,omitempty"`
	rawDecidedAt     string
}

func (d *Decision) UnmarshalJSON(data []byte) error {
	var raw struct {
		Settlement
		AnsweredPersonID string `json:"answered_person_id,omitempty"`
		Scope            string `json:"scope,omitempty"`
		CaseID           string `json:"case_id"`
		CaseRevision     string `json:"case_revision"`
		Source           string `json:"source"`
		DecidedAt        string `json:"decided_at"`
		OptionID         string `json:"option_id,omitempty"`
		Answer           string `json:"answer,omitempty"`
		AskedPersonID    string `json:"asked_person_id,omitempty"`
		HumanWait        string `json:"human_wait,omitempty"`
		Holds            []Hold `json:"holds,omitempty"`
		Outcome          string `json:"outcome,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	decidedAt, err := format.ParseRFC3339DateTime(raw.DecidedAt)
	if err != nil {
		return fmt.Errorf("decided_at: %w", err)
	}
	*d = Decision{
		Settlement: raw.Settlement, AnsweredPersonID: raw.AnsweredPersonID,
		Scope:         raw.Scope,
		CaseID:        raw.CaseID,
		CaseRevision:  raw.CaseRevision,
		Source:        raw.Source,
		DecidedAt:     decidedAt,
		OptionID:      raw.OptionID,
		Answer:        raw.Answer,
		AskedPersonID: raw.AskedPersonID,
		HumanWait:     raw.HumanWait,
		Holds:         raw.Holds,
		Outcome:       raw.Outcome,
		rawDecidedAt:  raw.DecidedAt,
	}
	return nil
}

type key struct {
	scope, id, revision string
}

type Set struct {
	byCase map[key]Decision
}

func Read(r io.Reader) (Set, error) {
	data, err := io.ReadAll(io.LimitReader(r, format.MaxDocumentBytes+1))
	if err != nil {
		return Set{}, err
	}
	return Parse(data)
}

func Parse(data []byte) (Set, error) {
	var file File
	if err := format.DecodeDocument(data, schemas.DecisionsSchemaJSON, &file); err != nil {
		return Set{}, err
	}
	set := Set{byCase: make(map[key]Decision, len(file.Decisions))}
	for i, d := range file.Decisions {
		if !d.ValidFor(d.Source) || (d.AnsweredPersonID != "" && (!d.Routed() || d.Source != "human")) {
			return Set{}, fmt.Errorf("decisions[%d]: inconsistent resolution markers for source", i)
		}
		k := key{d.Scope, d.CaseID, d.CaseRevision}
		if _, exists := set.byCase[k]; exists {
			return Set{}, fmt.Errorf("decisions[%d]: duplicate decision for the same scope, case and revision", i)
		}
		if d.HumanWait != "" {
			wait, err := time.ParseDuration(d.HumanWait)
			if err != nil || wait < 0 {
				return Set{}, fmt.Errorf("decisions[%d].human_wait: expected a nonnegative duration", i)
			}
		}
		var held time.Duration
		for j, h := range d.Holds {
			order, err := format.CompareRFC3339(h.SinceRFC3339(), h.UntilRFC3339())
			if err != nil || order >= 0 {
				return Set{}, fmt.Errorf("decisions[%d].holds[%d]: expected since before until", i, j)
			}
			length, err := format.RFC3339Elapsed(h.SinceRFC3339(), h.UntilRFC3339())
			if err != nil {
				return Set{}, fmt.Errorf("decisions[%d].holds[%d]: %w", i, j, err)
			}
			held += length
			if j > 0 {
				prevOrder, err := format.CompareRFC3339(d.Holds[j-1].UntilRFC3339(), h.SinceRFC3339())
				if err != nil || prevOrder > 0 {
					return Set{}, fmt.Errorf("decisions[%d].holds[%d]: holds must be sorted and non-overlapping", i, j)
				}
			}
			afterDecided, err := format.CompareRFC3339(h.UntilRFC3339(), d.rawDecidedAt)
			if err != nil || afterDecided > 0 {
				return Set{}, fmt.Errorf("decisions[%d].holds[%d]: until exceeds decided_at", i, j)
			}
		}
		if wait, err := time.ParseDuration(d.HumanWait); err == nil && held > wait {
			return Set{}, fmt.Errorf("decisions[%d].holds: total exceeds human_wait", i)
		}
		if d.Outcome == "" {
			d.Outcome = "unknown"
		}
		set.byCase[k] = d
	}
	return set, nil
}

func (s Set) Find(scope, caseID, caseRevision string) (Decision, bool) {
	d, ok := s.byCase[key{scope, caseID, caseRevision}]
	return d, ok
}

func (s Set) Lookup(c format.Case) (Decision, error) {
	d, ok := s.byCase[key{c.Scope, c.ID, c.Revision}]
	if !ok {
		return Decision{}, ErrNotFound
	}
	if c.AskedAt != "" {
		order, err := format.CompareRFC3339(c.AskedAt, d.rawDecidedAt)
		if err != nil || order > 0 {
			return Decision{}, errors.New("decided_at must be at or after a valid asked_at")
		}
		if d.HumanWait != "" {
			elapsed, err := format.RFC3339Elapsed(c.AskedAt, d.rawDecidedAt)
			if err != nil {
				return Decision{}, err
			}
			wait, err := time.ParseDuration(d.HumanWait)
			if err != nil || wait > elapsed {
				return Decision{}, errors.New("human_wait exceeds time from asked_at to decided_at")
			}
		}
		for _, h := range d.Holds {
			beforeAsked, err := format.CompareRFC3339(c.AskedAt, h.SinceRFC3339())
			if err != nil || beforeAsked > 0 {
				return Decision{}, errors.New("holds must fall at or after asked_at")
			}
			afterDecided, err := format.CompareRFC3339(h.UntilRFC3339(), d.rawDecidedAt)
			if err != nil || afterDecided > 0 {
				return Decision{}, errors.New("holds must fall at or before decided_at")
			}
		}
	}
	if len(c.Options) == 0 {
		if d.Answer == "" {
			return Decision{}, errors.New("expected answer for a free-text case")
		}
	} else if !slices.ContainsFunc(c.Options, func(o format.Option) bool { return o.ID == d.OptionID }) {
		return Decision{}, errors.New("expected an option_id defined on this case revision")
	}
	return d, nil
}
