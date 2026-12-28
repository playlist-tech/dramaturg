package preflight

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
)

type sample struct {
	id, asked, decided, choice string
	scope, kind, source, wait  string
	options                    []string
}

func dataset(t *testing.T, rows []sample) (string, string) {
	t.Helper()
	dir := t.TempDir()
	ds := []map[string]string{}
	for i, r := range rows {
		if r.kind == "" {
			r.kind = "approval"
		}
		if r.source == "" {
			r.source = "human"
		}
		c := format.Case{ID: r.id, Revision: "r1", SchemaVersion: "v1", Scope: r.scope, DecisionKind: r.kind, AskedAt: r.asked, Question: "Private question", Evidence: []format.Evidence{}, BlockerKey: "private-blocker"}
		if r.options == nil {
			r.options = []string{"a", "b"}
		}
		for _, id := range r.options {
			c.Options = append(c.Options, format.Option{ID: id, Label: "private-label"})
		}
		writeJSON(t, filepath.Join(dir, fmt.Sprintf("%02d.case.json", i)), c)
		if r.decided == "" {
			continue
		}
		d := map[string]string{"case_id": r.id, "case_revision": "r1", "decided_at": r.decided, "source": r.source}
		if r.scope != "" {
			d["scope"] = r.scope
		}
		if r.wait != "" {
			d["human_wait"] = r.wait
		}
		if len(c.Options) == 0 {
			d["answer"] = r.choice
		} else {
			d["option_id"] = r.choice
		}
		ds = append(ds, d)
	}
	path := filepath.Join(dir, "decisions.json")
	writeJSON(t, path, map[string]any{"schema_version": "v1", "decisions": ds})
	return dir, path
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyDecisionsStrictlyBeforeEachAskCanVote(t *testing.T) {
	rows := []sample{
		{id: "slow", asked: "2026-01-01T00:00:00Z", decided: "2026-01-01T00:10:00Z", choice: "b"},
		{id: "equal", asked: "2026-01-01T00:00:00Z", decided: "2026-01-01T01:03:00+01:00", choice: "b"},
		{id: "first", asked: "2026-01-01T00:00:00Z", decided: "2026-01-01T00:02:59.999999999Z", choice: "a"},
		{id: "target", asked: "2026-01-01T00:03:00Z", decided: "2026-01-01T00:05:00Z", choice: "a", options: []string{"b", "a"}},
		{id: "tied", asked: "2026-01-01T00:04:00Z", decided: "2026-01-01T00:06:00Z", choice: "a"},
		{id: "later", asked: "2026-01-01T00:07:00Z", decided: "2026-01-01T00:07:00Z", choice: "b"},
	}
	var first []byte
	for range 2 {
		dir, file := dataset(t, rows)
		got, err := Inspect(dir, file, Options{})
		if err != nil {
			t.Fatal(err)
		}
		want := Baseline{Eligible: 6, NoHistory: 3, Tied: 1, Predicted: 2, Correct: 1}
		if len(got.Groups) != 1 || got.Groups[0].Baseline != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if first != nil && !bytes.Equal(first, encoded) {
			t.Fatalf("order dependent: %s / %s", first, encoded)
		}
		first = encoded
		slices.Reverse(rows)
	}
}

func TestPreflightSeparatesCohortsAndAccountsForEveryInput(t *testing.T) {
	const start = "2026-01-01T00:00:00Z"
	const end = "2026-01-01T00:00:10Z"
	rows := []sample{
		{id: "auto", asked: start, decided: start, choice: "a", source: "automatic"},
		{id: "other-scope", asked: start, decided: start, choice: "a", scope: "private@example.com"},
		{id: "other-kind", asked: start, decided: start, choice: "a", kind: "other"},
		{id: "unknown", asked: start},
		{id: "missing-date", decided: start, choice: "a", wait: "0s"},
		{id: "invalid", asked: start, decided: start, choice: "invalid-option"},
		{id: "target", asked: end, decided: end, choice: "a"},
		{id: "other-options", asked: start, decided: start, choice: "a", options: []string{"a", "c"}},
		{id: "text", asked: start, decided: end, choice: "private-answer", options: []string{}, wait: "10s"},
	}
	dir, file := dataset(t, rows)
	writeJSON(t, filepath.Join(dir, "bad.case.json"), "malformed case")
	got, err := Inspect(dir, file, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Cases != 10 || got.InvalidCases != 1 || len(got.Groups) != 3 {
		t.Fatalf("unexpected totals %+v", got)
	}
	g := got.Groups[0]
	if g.Scope != "" || g.DecisionKind != "approval" || g.Cases != 7 || g.HumanFixed != 3 || g.HumanText != 1 || g.Automatic != 1 || g.Unmatched != 1 || g.InvalidDecisions != 1 ||
		g.WithBlockerKey != 7 || g.WithEvidence != 0 || g.Baseline != (Baseline{Eligible: 3, NoHistory: 2, MissingTime: 1}) {
		t.Fatalf("unexpected group %+v", g)
	}
	w := g.HumanWait
	if w.Measured != 2 || w.Unknown != 2 || w.MedianSeconds == nil || *w.MedianSeconds != 5 || w.P90Seconds == nil || *w.P90Seconds != 10 {
		t.Fatalf("wait %+v", w)
	}
	encoded, err := json.Marshal(got)
	if err != nil || strings.Contains(string(encoded), "private") || strings.Contains(string(encoded), "other-scope") {
		t.Fatalf("private data in report %s: %v", encoded, err)
	}
}

func TestPreflightRejectsDuplicatesAndBrokenBatches(t *testing.T) {
	for _, rows := range [][]sample{nil, {{id: "duplicate"}, {id: "duplicate"}}} {
		dir, file := dataset(t, rows)
		if _, err := Inspect(dir, file, Options{}); err == nil {
			t.Fatalf("accepted %+v", rows)
		}
	}
	dir, file := dataset(t, []sample{{id: "single"}})
	writeJSON(t, file, "not a decisions file")
	if _, err := Inspect(dir, file, Options{}); err == nil {
		t.Fatal("accepted bad decisions")
	}
}

func TestAReversedClockCannotTeachTheBaselineItsOwnAnswer(t *testing.T) {
	dir, file := dataset(t, []sample{
		{id: "reversed", asked: "2400-01-01T00:00:00Z", decided: "1990-12-31T23:59:60Z", choice: "a"},
		{id: "target", asked: "2026-01-01T00:00:00Z", decided: "2026-01-01T00:00:01Z", choice: "a"},
	})
	got, err := Inspect(dir, file, Options{})
	if err != nil {
		t.Fatal(err)
	}
	g := got.Groups[0]
	if g.InvalidDecisions != 1 || g.Baseline != (Baseline{Eligible: 1, NoHistory: 1}) {
		t.Fatalf("reversed interval changed the baseline: %+v", g)
	}
}

func TestUniqueMostCommonChoiceCanWinWithoutHalfOfEarlierVotes(t *testing.T) {
	var history []choice
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, option := range []string{"a", "a", "b", "c", "a"} {
		when := t0.Add(time.Duration(i) * time.Second)
		history = append(history, choice{when, when, option})
	}
	var m Baseline
	m.evaluate(history)
	if m != (Baseline{Predicted: 4, Correct: 2, NoHistory: 1}) {
		t.Fatalf("baseline %+v", m)
	}
}

func TestChoicesWithOneAllowedOptionNeitherVoteNorCountAsPredictions(t *testing.T) {
	forced := []string{"a"}
	rows := []sample{
		{id: "forced-1", asked: "2026-01-01T00:00:00Z", decided: "2026-01-01T00:01:00Z", choice: "a", options: forced, wait: "1m"},
		{id: "forced-2", asked: "2026-01-01T00:02:00Z", decided: "2026-01-01T00:03:00Z", choice: "a", options: forced, wait: "1m"},
		{id: "forced-3", asked: "2026-01-01T00:04:00Z", decided: "2026-01-01T00:05:00Z", choice: "a", options: forced, wait: "1m"},
		{id: "open-1", asked: "2026-01-01T00:06:00Z", decided: "2026-01-01T00:07:00Z", choice: "b", wait: "1m"},
		{id: "open-2", asked: "2026-01-01T00:08:00Z", decided: "2026-01-01T00:09:00Z", choice: "b", wait: "1m"},
	}
	dir, file := dataset(t, rows)

	got, err := Inspect(dir, file, Options{})
	if err != nil {
		t.Fatal(err)
	}

	g := got.Groups[0]
	if want := (Baseline{Eligible: 2, NoHistory: 1, Predicted: 1, Correct: 1, SingleOption: 3}); g.Baseline != want {
		t.Errorf("baseline %+v, want %+v", g.Baseline, want)
	}
	if g.Cases != 5 || g.HumanFixed != 5 || g.HumanWait.Measured != 5 || g.HumanWait.Considered != 5 {
		t.Errorf("one-option choices left coverage or the wait figures: %+v", g)
	}
}

func TestRoutedChoicesDoNotTeachTheLocalBaseline(t *testing.T) {
	dir, file := dataset(t, []sample{{id: "one", asked: "2026-01-01T10:00:00Z", decided: "2026-01-01T10:01:00Z", choice: "a"}, {id: "two", asked: "2026-01-01T11:00:00Z", decided: "2026-01-01T11:01:00Z", choice: "a"}})
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	row := doc["decisions"].([]any)[0].(map[string]any)
	row["resolved_via"], row["resolved_by"] = "routed", "person"
	writeJSON(t, file, doc)
	got, err := Inspect(dir, file, Options{})
	if err != nil || len(got.Groups) != 2 || got.Groups[0].Baseline.NoHistory != 1 || got.Groups[1].Baseline.NoHistory != 1 {
		t.Fatalf("%+v %v", got, err)
	}
}
