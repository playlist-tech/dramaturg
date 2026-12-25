package preflight

import (
	"errors"
	"slices"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

type Requirements map[string][]string

func (r Requirements) Add(rule string) error {
	kind, id, ok := strings.Cut(rule, "=")
	kind, id = strings.TrimSpace(kind), strings.TrimSpace(id)
	if !ok || kind == "" || id == "" {
		return errors.New("expected decision_kind=evidence_id")
	}
	r[kind] = append(r[kind], id)
	return nil
}

type EvidenceCheck struct {
	Checked      int           `json:"checked"`
	Covered      int           `json:"covered"`
	Requirements []Requirement `json:"requirements"`
}

type Requirement struct {
	ID            string `json:"id"`
	Missing       int    `json:"missing"`
	ReferenceOnly int    `json:"reference_only"`
	Redacted      int    `json:"redacted"`
	key           string
}

func newEvidenceCheck(ids []string) *EvidenceCheck {
	if len(ids) == 0 {
		return nil
	}
	ordered := slices.Clone(ids)
	slices.Sort(ordered)
	check := &EvidenceCheck{}
	for _, id := range slices.Compact(ordered) {
		check.Requirements = append(check.Requirements, Requirement{ID: record.Token(id), key: id})
	}
	return check
}

func (check *EvidenceCheck) observe(entries []format.Evidence) {
	check.Checked++
	summaries := make(map[string]string, len(entries))
	for _, entry := range entries {
		summaries[entry.ID] = strings.TrimSpace(entry.Summary)
	}
	covered := true
	for i := range check.Requirements {
		r := &check.Requirements[i]
		summary, present := summaries[r.key]
		switch {
		case !present:
			r.Missing++
		case summary == "":
			r.ReferenceOnly++
		case strings.HasSuffix(summary, "]") && (strings.HasPrefix(summary, "[redacted ") || summary == "[redacted]"):
			r.Redacted++
		default:
			continue
		}
		covered = false
	}
	if covered {
		check.Covered++
	}
}
