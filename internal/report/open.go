package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

type Snapshot struct {
	AsOf    string         `json:"as_of"`
	Pending []OpenQuestion `json:"pending"`
}

type OpenQuestion struct {
	Scope        string    `json:"scope"`
	CaseID       string    `json:"case_id"`
	CaseRevision string    `json:"case_revision"`
	DecisionKind string    `json:"decision_kind"`
	AskedAt      string    `json:"asked_at"`
	Hold         *OpenHold `json:"hold"`
}

type OpenHold struct {
	Since     string `json:"since"`
	RevisitAt string `json:"revisit_at"`
}

type Open struct {
	AsOf    string     `json:"as_of"`
	Total   int        `json:"total"`
	Held    OpenGroup  `json:"held"`
	NotHeld OpenGroup  `json:"no_documented_hold"`
	Decided int        `json:"decided_since_snapshot"`
	Kinds   []OpenKind `json:"kinds"`
}

type OpenGroup struct {
	Count            int      `json:"count"`
	AgeUnknown       int      `json:"age_unknown"`
	OldestAgeSeconds *float64 `json:"oldest_age_seconds,omitempty"`
	MedianAgeSeconds *float64 `json:"median_age_seconds,omitempty"`
}

type OpenKind struct {
	DecisionKind string `json:"decision_kind"`
	Held         int    `json:"held"`
	NotHeld      int    `json:"no_documented_hold"`
}

func ReadSnapshot(path string) (Snapshot, error) {
	var snapshot Snapshot
	f, err := os.Open(path)
	if err != nil {
		return snapshot, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, format.MaxDocumentBytes+1))
	if err != nil {
		return snapshot, err
	}
	if len(data) > format.MaxDocumentBytes {
		return snapshot, errors.New("open questions snapshot is larger than the document limit")
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return snapshot, fmt.Errorf("open questions snapshot: %w", err)
	}
	return snapshot, snapshot.check()
}

func (s Snapshot) check() error {
	if _, err := format.ParseRFC3339DateTime(s.AsOf); err != nil {
		return errors.New("open questions snapshot: as_of is not an RFC 3339 time")
	}
	if s.Pending == nil {
		return errors.New("open questions snapshot: pending must be a list, which may be empty")
	}
	seen := map[[3]string]bool{}
	for i, q := range s.Pending {
		if strings.TrimSpace(q.CaseID) == "" || strings.TrimSpace(q.CaseRevision) == "" || strings.TrimSpace(q.DecisionKind) == "" {
			return fmt.Errorf("open questions snapshot: pending[%d] needs case_id, case_revision and decision_kind", i)
		}
		key := [3]string{q.Scope, q.CaseID, q.CaseRevision}
		if seen[key] {
			return fmt.Errorf("open questions snapshot: pending[%d] repeats a question", i)
		}
		seen[key] = true
		if q.AskedAt != "" {
			if order, err := format.CompareRFC3339(q.AskedAt, s.AsOf); err != nil || order > 0 {
				return fmt.Errorf("open questions snapshot: pending[%d].asked_at is not an RFC 3339 time at or before as_of", i)
			}
		}
		if q.Hold != nil {
			if order, err := format.CompareRFC3339(q.Hold.Since, q.Hold.RevisitAt); err != nil || order >= 0 {
				return fmt.Errorf("open questions snapshot: pending[%d].hold needs since before revisit_at", i)
			}
		}
	}
	return nil
}

func (q OpenQuestion) held(asOf string) bool {
	if q.Hold == nil {
		return false
	}
	started, _ := format.CompareRFC3339(q.Hold.Since, asOf)
	lapsed, _ := format.CompareRFC3339(q.Hold.RevisitAt, asOf)
	return started <= 0 && lapsed > 0
}

func openQuestions(snapshot Snapshot, results []backtest.Result) *Open {
	decided := map[[3]string]bool{}
	for _, result := range results {
		if result.Source != "" {
			decided[[3]string{result.Scope, result.CaseID, result.CaseRevision}] = true
		}
	}
	open := &Open{AsOf: snapshot.AsOf, Kinds: []OpenKind{}}
	kinds := map[string]*OpenKind{}
	var heldAges, otherAges []float64
	for _, q := range snapshot.Pending {
		if decided[[3]string{q.Scope, q.CaseID, q.CaseRevision}] {
			open.Decided++
			continue
		}
		open.Total++
		name := record.Token(q.DecisionKind)
		kind := kinds[name]
		if kind == nil {
			kind = &OpenKind{DecisionKind: name}
			kinds[name] = kind
		}
		group, ages, count := &open.NotHeld, &otherAges, &kind.NotHeld
		if q.held(snapshot.AsOf) {
			group, ages, count = &open.Held, &heldAges, &kind.Held
		}
		group.Count++
		*count++
		age, err := format.RFC3339Elapsed(q.AskedAt, snapshot.AsOf)
		if q.AskedAt == "" || err != nil {
			group.AgeUnknown++
			continue
		}
		*ages = append(*ages, age.Seconds())
	}
	open.Held.ages(heldAges)
	open.NotHeld.ages(otherAges)
	for _, kind := range kinds {
		open.Kinds = append(open.Kinds, *kind)
	}
	sort.Slice(open.Kinds, func(i, j int) bool { return open.Kinds[i].DecisionKind < open.Kinds[j].DecisionKind })
	return open
}

func (g *OpenGroup) ages(ages []float64) {
	if len(ages) == 0 {
		return
	}
	slices.Sort(ages)
	oldest, median := ages[len(ages)-1], middle(ages)
	g.OldestAgeSeconds, g.MedianAgeSeconds = &oldest, &median
}

func openMarkdown(b *strings.Builder, open *Open) {
	if open == nil {
		return
	}
	b.WriteString("\n## Questions still open\n\n")
	fmt.Fprintf(b, "As of %s, %s still open.", open.AsOf, isAre(open.Total, "question"))
	if open.Decided > 0 {
		fmt.Fprintf(b, " %d more in the snapshot already have a decision in these results and are left out.", open.Decided)
	}
	b.WriteString("\n\n| Group | Questions | Oldest | Median age | Age not known |\n| --- | --- | --- | --- | --- |\n")
	for _, row := range []struct {
		name  string
		group OpenGroup
	}{{"Under a documented hold", open.Held}, {"No documented hold", open.NotHeld}} {
		oldest, median := "n/a", "n/a"
		if row.group.OldestAgeSeconds != nil {
			oldest, median = seconds(*row.group.OldestAgeSeconds), seconds(*row.group.MedianAgeSeconds)
		}
		fmt.Fprintf(b, "| %s | %d | %s | %s | %d |\n", row.name, row.group.Count, oldest, median, row.group.AgeUnknown)
	}
	if len(open.Kinds) > 0 {
		b.WriteString("\n| Decision kind | Under a documented hold | No documented hold |\n| --- | --- | --- |\n")
		for _, kind := range open.Kinds {
			fmt.Fprintf(b, "| `%s` | %d | %d |\n", kind.DecisionKind, kind.Held, kind.NotHeld)
		}
	}
	b.WriteString("\nOnly holds the host recorded are known. A question with no documented hold may still be held on purpose, so it is not counted as waiting on a person. An open question is neither agreement nor disagreement, and its age is not time saved.\n")
}
