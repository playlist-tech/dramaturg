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

type Decision struct {
	Scope         string    `json:"scope,omitempty"`
	CaseID        string    `json:"case_id"`
	CaseRevision  string    `json:"case_revision"`
	Source        string    `json:"source"`
	DecidedAt     time.Time `json:"decided_at"`
	OptionID      string    `json:"option_id,omitempty"`
	Answer        string    `json:"answer,omitempty"`
	AskedPersonID string    `json:"asked_person_id,omitempty"`
	HumanWait     string    `json:"human_wait,omitempty"`
	Outcome       string    `json:"outcome,omitempty"`
	rawDecidedAt  string
}

func (d *Decision) UnmarshalJSON(data []byte) error {
	var raw struct {
		Scope         string `json:"scope,omitempty"`
		CaseID        string `json:"case_id"`
		CaseRevision  string `json:"case_revision"`
		Source        string `json:"source"`
		DecidedAt     string `json:"decided_at"`
		OptionID      string `json:"option_id,omitempty"`
		Answer        string `json:"answer,omitempty"`
		AskedPersonID string `json:"asked_person_id,omitempty"`
		HumanWait     string `json:"human_wait,omitempty"`
		Outcome       string `json:"outcome,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	decidedAt, err := format.ParseRFC3339DateTime(raw.DecidedAt)
	if err != nil {
		return fmt.Errorf("decided_at: %w", err)
	}
	*d = Decision{
		Scope:         raw.Scope,
		CaseID:        raw.CaseID,
		CaseRevision:  raw.CaseRevision,
		Source:        raw.Source,
		DecidedAt:     decidedAt,
		OptionID:      raw.OptionID,
		Answer:        raw.Answer,
		AskedPersonID: raw.AskedPersonID,
		HumanWait:     raw.HumanWait,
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
		if d.Outcome == "" {
			d.Outcome = "unknown"
		}
		set.byCase[k] = d
	}
	return set, nil
}

func (s Set) Lookup(c format.Case) (Decision, error) {
	d, ok := s.byCase[key{c.Scope, c.ID, c.Revision}]
	if !ok {
		return Decision{}, ErrNotFound
	}
	if c.AskedAt != "" {
		var elapsed time.Duration
		if d.rawDecidedAt != "" {
			var err error
			elapsed, err = format.RFC3339Elapsed(c.AskedAt, d.rawDecidedAt)
			if err != nil || elapsed < 0 {
				return Decision{}, errors.New("decided_at must be at or after a valid asked_at")
			}
		} else {
			asked, err := format.ParseRFC3339DateTime(c.AskedAt)
			if err != nil || d.DecidedAt.Before(asked) {
				return Decision{}, errors.New("decided_at must be at or after a valid asked_at")
			}
			elapsed = d.DecidedAt.Sub(asked)
		}
		if d.HumanWait != "" {
			wait, err := time.ParseDuration(d.HumanWait)
			if err != nil || wait > elapsed {
				return Decision{}, errors.New("human_wait exceeds time from asked_at to decided_at")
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
