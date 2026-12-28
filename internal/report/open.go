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
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

const maxBlockerCasesMarkdown = 5

type Snapshot struct {
	AsOf    string         `json:"as_of"`
	Pending []OpenQuestion `json:"pending"`
}

type OpenQuestion struct {
	Scope        string         `json:"scope"`
	CaseID       string         `json:"case_id"`
	CaseRevision string         `json:"case_revision"`
	DecisionKind string         `json:"decision_kind"`
	AskedAt      string         `json:"asked_at"`
	BlockerKey   string         `json:"blocker_key,omitempty"`
	BlockedItems *int           `json:"blocked_items,omitempty"`
	Hold         *OpenHold      `json:"hold"`
	Holds        []OpenHoldSpan `json:"holds,omitempty"`
}

type OpenHold struct {
	Since     string `json:"since"`
	RevisitAt string `json:"revisit_at"`
}

type OpenHoldSpan struct {
	Since string `json:"since"`
	Until string `json:"until"`
}

type Open struct {
	AsOf                     string        `json:"as_of"`
	Total                    int           `json:"total"`
	Held                     OpenGroup     `json:"held"`
	NotHeld                  OpenGroup     `json:"no_documented_hold"`
	Decided                  int           `json:"decided_since_snapshot"`
	WithoutBlockerKey        int           `json:"without_blocker_key"`
	WithoutBlockedItems      int           `json:"without_blocked_items"`
	InconsistentBlockedItems int           `json:"inconsistent_blocked_items,omitempty"`
	Kinds                    []OpenKind    `json:"kinds"`
	Blockers                 []OpenBlocker `json:"blockers"`
	HeldBlockers             []OpenBlocker `json:"held_blockers"`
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

type OpenBlocker struct {
	Scope                   string            `json:"scope,omitempty"`
	BlockerKey              string            `json:"blocker_key,omitempty"`
	BlockedItems            *int              `json:"blocked_items,omitempty"`
	MinBlockedItems         *int              `json:"min_blocked_items,omitempty"`
	Questions               int               `json:"questions"`
	WaitOutsideHoldsSeconds *float64          `json:"wait_outside_holds_seconds,omitempty"`
	OldestAgeSeconds        *float64          `json:"oldest_age_seconds,omitempty"`
	Cases                   []OpenBlockerCase `json:"cases"`
}

type OpenBlockerCase struct {
	CaseID       string `json:"case_id"`
	CaseRevision string `json:"case_revision"`
	DecisionKind string `json:"decision_kind"`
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
		if q.BlockerKey != "" && strings.TrimSpace(q.BlockerKey) == "" {
			return fmt.Errorf("open questions snapshot: pending[%d].blocker_key cannot be blank", i)
		}
		if q.BlockedItems != nil && *q.BlockedItems < 0 {
			return fmt.Errorf("open questions snapshot: pending[%d].blocked_items cannot be negative", i)
		}
		if q.Hold != nil {
			if order, err := format.CompareRFC3339(q.Hold.Since, q.Hold.RevisitAt); err != nil || order >= 0 {
				return fmt.Errorf("open questions snapshot: pending[%d].hold needs since before revisit_at", i)
			}
		}
		for j, span := range q.Holds {
			if length, err := format.RFC3339Elapsed(span.Since, span.Until); err != nil || length <= 0 {
				return fmt.Errorf("open questions snapshot: pending[%d].holds[%d] needs since before until", i, j)
			}
			if j > 0 {
				if order, err := format.CompareRFC3339(q.Holds[j-1].Until, span.Since); err != nil || order > 0 {
					return fmt.Errorf("open questions snapshot: pending[%d].holds[%d] starts before the previous hold ends", i, j)
				}
			}
			if order, err := format.CompareRFC3339(span.Until, s.AsOf); err != nil || order > 0 {
				return fmt.Errorf("open questions snapshot: pending[%d].holds[%d] ends after as_of", i, j)
			}
			if q.AskedAt != "" {
				if order, err := format.CompareRFC3339(q.AskedAt, span.Since); err != nil || order > 0 {
					return fmt.Errorf("open questions snapshot: pending[%d].holds[%d] starts before asked_at", i, j)
				}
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
	open := &Open{
		AsOf:         snapshot.AsOf,
		Kinds:        []OpenKind{},
		Blockers:     []OpenBlocker{},
		HeldBlockers: []OpenBlocker{},
	}
	kinds := map[string]*OpenKind{}
	var heldAges, otherAges []float64
	var heldQuestions, unheldQuestions []OpenQuestion
	for _, q := range snapshot.Pending {
		if decided[[3]string{q.Scope, q.CaseID, q.CaseRevision}] {
			open.Decided++
			continue
		}
		open.Total++
		if q.BlockerKey == "" {
			open.WithoutBlockerKey++
		}
		if q.BlockedItems == nil {
			open.WithoutBlockedItems++
		}
		name := record.Token(q.DecisionKind)
		kind := kinds[name]
		if kind == nil {
			kind = &OpenKind{DecisionKind: name}
			kinds[name] = kind
		}
		group, ages, count := &open.NotHeld, &otherAges, &kind.NotHeld
		if q.held(snapshot.AsOf) {
			group, ages, count = &open.Held, &heldAges, &kind.Held
			heldQuestions = append(heldQuestions, q)
		} else {
			unheldQuestions = append(unheldQuestions, q)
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
	var inconsistentUnheld, inconsistentHeld int
	open.Blockers, inconsistentUnheld = rankOpenBlockers(unheldQuestions, snapshot.AsOf)
	open.HeldBlockers, inconsistentHeld = rankOpenBlockers(heldQuestions, snapshot.AsOf)
	open.InconsistentBlockedItems = inconsistentUnheld + inconsistentHeld
	for _, kind := range kinds {
		open.Kinds = append(open.Kinds, *kind)
	}
	sort.Slice(open.Kinds, func(i, j int) bool { return open.Kinds[i].DecisionKind < open.Kinds[j].DecisionKind })
	return open
}

const (
	blockedTierPositive = 0
	blockedTierUnknown  = 1
	blockedTierZero     = 2
)

type rankedBlocker struct {
	blocker       OpenBlocker
	blockedTier   int
	blockedBound  int
	exactBlocked  bool
	hasWait       bool
	maxOutside    time.Duration
	maxAge        time.Duration
	firstRawScope string
	firstRawKey   string
	firstRawCase  string
	firstRawRev   string
}

func rankOpenBlockers(questions []OpenQuestion, asOf string) ([]OpenBlocker, int) {
	if len(questions) == 0 {
		return []OpenBlocker{}, 0
	}
	byKey := map[[2]string][]OpenQuestion{}
	var buckets [][]OpenQuestion
	var keyedOrder [][2]string
	for _, q := range questions {
		if q.BlockerKey == "" || q.BlockedItems == nil {
			buckets = append(buckets, []OpenQuestion{q})
			continue
		}
		k := [2]string{q.Scope, q.BlockerKey}
		if _, exists := byKey[k]; !exists {
			keyedOrder = append(keyedOrder, k)
		}
		byKey[k] = append(byKey[k], q)
	}
	for _, k := range keyedOrder {
		buckets = append(buckets, byKey[k])
	}

	inconsistent := 0
	ranked := make([]rankedBlocker, 0, len(buckets))
	for _, members := range buckets {
		sorted := slices.Clone(members)
		slices.SortFunc(sorted, compareOpenMemberQuestions)

		var groupBlocked, groupMinBlocked *int
		tier := blockedTierUnknown
		bound := 0
		exact := false
		if sorted[0].BlockedItems != nil {
			consistent := true
			firstVal := *sorted[0].BlockedItems
			maxVal := firstVal
			for _, m := range sorted[1:] {
				v := *m.BlockedItems
				if v != firstVal {
					consistent = false
				}
				if v > maxVal {
					maxVal = v
				}
			}
			bound = maxVal
			if bound > 0 {
				tier = blockedTierPositive
			} else {
				tier = blockedTierZero
			}
			if consistent {
				v := firstVal
				groupBlocked = &v
				exact = true
			} else {
				v := maxVal
				groupMinBlocked = &v
				inconsistent++
			}
		}

		hasWait := false
		var maxOutside, maxAge time.Duration
		cases := make([]OpenBlockerCase, 0, len(sorted))
		for _, m := range sorted {
			if age, outside, ok := openWaitOutsideHolds(m, asOf); ok {
				if !hasWait || outside > maxOutside {
					maxOutside = outside
				}
				if !hasWait || age > maxAge {
					maxAge = age
				}
				hasWait = true
			}
			cases = append(cases, OpenBlockerCase{
				CaseID:       record.Token(m.CaseID),
				CaseRevision: record.Token(m.CaseRevision),
				DecisionKind: record.Token(m.DecisionKind),
			})
		}

		entry := OpenBlocker{
			Scope:           record.Token(sorted[0].Scope),
			BlockerKey:      record.Token(sorted[0].BlockerKey),
			BlockedItems:    groupBlocked,
			MinBlockedItems: groupMinBlocked,
			Questions:       len(sorted),
			Cases:           cases,
		}
		if hasWait {
			outsideSec := maxOutside.Seconds()
			ageSec := maxAge.Seconds()
			entry.WaitOutsideHoldsSeconds = &outsideSec
			entry.OldestAgeSeconds = &ageSec
		}

		ranked = append(ranked, rankedBlocker{
			blocker:       entry,
			blockedTier:   tier,
			blockedBound:  bound,
			exactBlocked:  exact,
			hasWait:       hasWait,
			maxOutside:    maxOutside,
			maxAge:        maxAge,
			firstRawScope: sorted[0].Scope,
			firstRawKey:   sorted[0].BlockerKey,
			firstRawCase:  sorted[0].CaseID,
			firstRawRev:   sorted[0].CaseRevision,
		})
	}

	slices.SortFunc(ranked, compareRankedBlockers)
	out := make([]OpenBlocker, len(ranked))
	for i, r := range ranked {
		out[i] = r.blocker
	}
	return out, inconsistent
}

func compareOpenMemberQuestions(a, b OpenQuestion) int {
	aHas := a.AskedAt != ""
	bHas := b.AskedAt != ""
	if aHas != bHas {
		if aHas {
			return -1
		}
		return 1
	}
	if aHas {
		if cmp, err := format.CompareRFC3339(a.AskedAt, b.AskedAt); err == nil && cmp != 0 {
			return cmp
		}
	}
	if a.CaseID != b.CaseID {
		return strings.Compare(a.CaseID, b.CaseID)
	}
	return strings.Compare(a.CaseRevision, b.CaseRevision)
}

func compareRankedBlockers(a, b rankedBlocker) int {
	if a.blockedTier != b.blockedTier {
		if a.blockedTier < b.blockedTier {
			return -1
		}
		return 1
	}
	if a.blockedTier == blockedTierPositive {
		if a.blockedBound != b.blockedBound {
			if a.blockedBound > b.blockedBound {
				return -1
			}
			return 1
		}
		if a.exactBlocked != b.exactBlocked {
			if a.exactBlocked {
				return -1
			}
			return 1
		}
	}
	if a.hasWait != b.hasWait {
		if a.hasWait {
			return -1
		}
		return 1
	}
	if a.hasWait && a.maxOutside != b.maxOutside {
		if a.maxOutside > b.maxOutside {
			return -1
		}
		return 1
	}
	if a.blocker.Questions != b.blocker.Questions {
		if a.blocker.Questions > b.blocker.Questions {
			return -1
		}
		return 1
	}
	if a.hasWait && a.maxAge != b.maxAge {
		if a.maxAge > b.maxAge {
			return -1
		}
		return 1
	}
	if a.blocker.Scope != b.blocker.Scope {
		return strings.Compare(a.blocker.Scope, b.blocker.Scope)
	}
	aKeyed := a.blocker.BlockerKey != ""
	bKeyed := b.blocker.BlockerKey != ""
	if aKeyed != bKeyed {
		if aKeyed {
			return -1
		}
		return 1
	}
	if a.blocker.BlockerKey != b.blocker.BlockerKey {
		return strings.Compare(a.blocker.BlockerKey, b.blocker.BlockerKey)
	}
	if a.blocker.Cases[0].CaseID != b.blocker.Cases[0].CaseID {
		return strings.Compare(a.blocker.Cases[0].CaseID, b.blocker.Cases[0].CaseID)
	}
	if a.blocker.Cases[0].CaseRevision != b.blocker.Cases[0].CaseRevision {
		return strings.Compare(a.blocker.Cases[0].CaseRevision, b.blocker.Cases[0].CaseRevision)
	}
	if a.firstRawScope != b.firstRawScope {
		return strings.Compare(a.firstRawScope, b.firstRawScope)
	}
	if a.firstRawKey != b.firstRawKey {
		return strings.Compare(a.firstRawKey, b.firstRawKey)
	}
	if a.firstRawCase != b.firstRawCase {
		return strings.Compare(a.firstRawCase, b.firstRawCase)
	}
	return strings.Compare(a.firstRawRev, b.firstRawRev)
}

type clippedHoldSpan struct {
	since string
	until string
}

func openWaitOutsideHolds(q OpenQuestion, asOf string) (time.Duration, time.Duration, bool) {
	if q.AskedAt == "" || asOf == "" {
		return 0, 0, false
	}
	age, err := format.RFC3339Elapsed(q.AskedAt, asOf)
	if err != nil || age < 0 {
		return 0, 0, false
	}

	var spans []clippedHoldSpan
	addSpan := func(rawSince, rawUntil string) {
		since, until := rawSince, rawUntil
		cmpStart, errS := format.CompareRFC3339(since, q.AskedAt)
		if errS != nil {
			return
		}
		if cmpStart < 0 {
			since = q.AskedAt
		}
		cmpEnd, errU := format.CompareRFC3339(until, asOf)
		if errU != nil {
			return
		}
		if cmpEnd > 0 {
			until = asOf
		}
		if cmp, errC := format.CompareRFC3339(since, until); errC == nil && cmp < 0 {
			spans = append(spans, clippedHoldSpan{since: since, until: until})
		}
	}
	if q.Hold != nil {
		addSpan(q.Hold.Since, q.Hold.RevisitAt)
	}
	for _, h := range q.Holds {
		addSpan(h.Since, h.Until)
	}
	if len(spans) == 0 {
		return age, age, true
	}
	slices.SortFunc(spans, func(a, b clippedHoldSpan) int {
		if c, err := format.CompareRFC3339(a.since, b.since); err == nil && c != 0 {
			return c
		}
		c, _ := format.CompareRFC3339(a.until, b.until)
		return c
	})
	merged := spans[:1]
	for _, cur := range spans[1:] {
		last := &merged[len(merged)-1]
		if cmp, err := format.CompareRFC3339(cur.since, last.until); err == nil && cmp <= 0 {
			if cmpU, errU := format.CompareRFC3339(cur.until, last.until); errU == nil && cmpU > 0 {
				last.until = cur.until
			}
			continue
		}
		merged = append(merged, cur)
	}
	var heldDuration time.Duration
	for _, m := range merged {
		if d, err := format.RFC3339Elapsed(m.since, m.until); err == nil && d > 0 {
			heldDuration += d
		}
	}
	outside := age - heldDuration
	if outside < 0 {
		outside = 0
	}
	return age, outside, true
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
	if open.Total > 0 {
		fmt.Fprintf(b, "\nShared decisions open: %d with no documented hold, %d under a documented hold. Without a blocker key: %d. Without a blocked-item count: %d.",
			len(open.Blockers), len(open.HeldBlockers), open.WithoutBlockerKey, open.WithoutBlockedItems)
		if open.InconsistentBlockedItems > 0 {
			fmt.Fprintf(b, " Groups with differing blocked-item counts (ranked by lower bound): %d.", open.InconsistentBlockedItems)
		}
		b.WriteString("\n")
		if len(open.Blockers) > 0 {
			b.WriteString("\n### Ranked by work held up (no documented hold)\n\n")
			b.WriteString("| Rank | Scope | Blocker | Blocked items | Wait outside holds | Age | Questions | Cases |\n")
			b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- |\n")
			for i, g := range open.Blockers {
				fmt.Fprintf(b, "| %d | %s | %s | %s | %s | %s | %d | %s |\n",
					i+1,
					openTokenCell(g.Scope),
					openTokenCell(g.BlockerKey),
					openBlockedItemsCell(g.BlockedItems, g.MinBlockedItems),
					openSecondsCell(g.WaitOutsideHoldsSeconds),
					openSecondsCell(g.OldestAgeSeconds),
					g.Questions,
					openCasesCell(g.Cases))
			}
		}
		if len(open.HeldBlockers) > 0 {
			b.WriteString("\n### Under a documented hold (listed apart)\n\n")
			b.WriteString("| Scope | Blocker | Blocked items | Wait outside holds | Age | Questions | Cases |\n")
			b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
			for _, g := range open.HeldBlockers {
				fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %d | %s |\n",
					openTokenCell(g.Scope),
					openTokenCell(g.BlockerKey),
					openBlockedItemsCell(g.BlockedItems, g.MinBlockedItems),
					openSecondsCell(g.WaitOutsideHoldsSeconds),
					openSecondsCell(g.OldestAgeSeconds),
					g.Questions,
					openCasesCell(g.Cases))
			}
		}
	}
	b.WriteString("\nOnly holds the host recorded are known. Wait outside holds subtracts only hold intervals present in the snapshot. A question with no documented hold may still be held on purpose, so it is not counted as waiting on a person. An open question is neither agreement nor disagreement, and its age is not time saved.\n")
}

func openTokenCell(token string) string {
	if token == "" {
		return "none"
	}
	return "`" + token + "`"
}

func openBlockedItemsCell(count, minCount *int) string {
	if count != nil {
		return fmt.Sprint(*count)
	}
	if minCount != nil {
		return fmt.Sprintf("at least %d", *minCount)
	}
	return "not known"
}

func openSecondsCell(val *float64) string {
	if val == nil {
		return "n/a"
	}
	return seconds(*val)
}

func openCasesCell(cases []OpenBlockerCase) string {
	limit := min(len(cases), maxBlockerCasesMarkdown)
	parts := make([]string, 0, limit+1)
	for i := range limit {
		parts = append(parts, fmt.Sprintf("`%s@%s`", cases[i].CaseID, cases[i].CaseRevision))
	}
	if extra := len(cases) - limit; extra > 0 {
		parts = append(parts, fmt.Sprintf("+%d more", extra))
	}
	return strings.Join(parts, ", ")
}
