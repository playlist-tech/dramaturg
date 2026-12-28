package report

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
)

func openQuestion(id, kind, asked string, hold *OpenHold) OpenQuestion {
	return OpenQuestion{Scope: "acme", CaseID: id, CaseRevision: "r1", DecisionKind: kind, AskedAt: asked, Hold: hold}
}

func blockedCount(n int) *int { return &n }

func TestOpenQuestionsAreSplitByDocumentedHoldWithTheirAges(t *testing.T) {
	inForce := &OpenHold{Since: "2026-04-09T09:00:00Z", RevisitAt: "2026-04-20T00:00:00Z"}
	snapshot := Snapshot{AsOf: "2026-04-10T12:00:00Z", Pending: []OpenQuestion{
		openQuestion("held-old", "plan_approval", "2026-04-08T12:00:00Z", inForce),
		openQuestion("held-new", "plan_approval", "2026-04-10T10:00:00Z", &OpenHold{Since: "2026-04-10T12:00:00Z", RevisitAt: "2026-04-11T00:00:00Z"}),
		openQuestion("held-unaged", "ask_verify", "", inForce),
		openQuestion("lapsed", "plan_approval", "2026-04-10T06:00:00Z", &OpenHold{Since: "2026-04-09T00:00:00Z", RevisitAt: "2026-04-10T12:00:00Z"}),
		openQuestion("not-started", "ask_verify", "2026-04-10T11:00:00Z", &OpenHold{Since: "2026-04-10T12:00:01Z", RevisitAt: "2026-04-11T00:00:00Z"}),
		openQuestion("plain", "ask_verify", "2026-04-10T08:00:00Z", nil),
		openQuestion("decided", "plan_approval", "2026-04-10T08:00:00Z", nil),
	}}
	decided := result("plan_approval", backtest.StatusExact, yes())
	decided.Scope, decided.CaseID, decided.CaseRevision = "acme", "decided", "r1"
	undecided := result("plan_approval", backtest.StatusNotScored, nil)
	undecided.Scope, undecided.CaseID, undecided.CaseRevision, undecided.Source = "acme", "plain", "r1", ""

	report := BuildWith([]backtest.Result{decided, undecided}, nil, Options{MinCases: 1, Open: &snapshot})
	got := report.Open

	if got.Total != 6 || got.Decided != 1 || got.AsOf != "2026-04-10T12:00:00Z" {
		t.Fatalf("total %d, decided %d, as of %q", got.Total, got.Decided, got.AsOf)
	}
	if got.Held.Count != 3 || got.Held.AgeUnknown != 1 || *got.Held.OldestAgeSeconds != 172800 || *got.Held.MedianAgeSeconds != 90000 {
		t.Errorf("held group: %+v oldest %v median %v", got.Held, *got.Held.OldestAgeSeconds, *got.Held.MedianAgeSeconds)
	}
	if got.NotHeld.Count != 3 || got.NotHeld.AgeUnknown != 0 || *got.NotHeld.OldestAgeSeconds != 21600 || *got.NotHeld.MedianAgeSeconds != 14400 {
		t.Errorf("group with no documented hold: %+v oldest %v median %v", got.NotHeld, *got.NotHeld.OldestAgeSeconds, *got.NotHeld.MedianAgeSeconds)
	}
	want := []OpenKind{{DecisionKind: "ask_verify", Held: 1, NotHeld: 2}, {DecisionKind: "plan_approval", Held: 2, NotHeld: 1}}
	if len(got.Kinds) != 2 || got.Kinds[0] != want[0] || got.Kinds[1] != want[1] {
		t.Errorf("kinds %+v", got.Kinds)
	}
	if report.Cases != 2 || report.Agreements.Total != 1 {
		t.Errorf("open questions changed the decision figures: %d cases, %d agreements", report.Cases, report.Agreements.Total)
	}
	markdown := string(Markdown(report))
	for _, text := range []string{
		"## Questions still open",
		"As of 2026-04-10T12:00:00Z, 6 questions are still open. 1 more in the snapshot already have a decision in these results and are left out.",
		"| Under a documented hold | 3 | 48h0m0s | 25h0m0s | 1 |",
		"| No documented hold | 3 | 6h0m0s | 4h0m0s | 0 |",
		"| `plan_approval` | 2 | 1 |",
		"Only holds the host recorded are known.",
	} {
		if !strings.Contains(markdown, text) {
			t.Errorf("open questions section lacks %q:\n%s", text, markdown)
		}
	}
}

func TestAGroupWithNoMeasuredAgeShowsNoneAndNeverZero(t *testing.T) {
	snapshot := Snapshot{AsOf: "2026-04-10T12:00:00Z", Pending: []OpenQuestion{openQuestion("unaged", "ask_verify", "", nil)}}

	report := BuildWith(nil, nil, Options{MinCases: 1, Open: &snapshot})

	if report.Open.NotHeld.OldestAgeSeconds != nil || report.Open.Held.MedianAgeSeconds != nil || report.Open.NotHeld.AgeUnknown != 1 {
		t.Errorf("ages for unmeasured groups: %+v", report.Open)
	}
	data, err := json.Marshal(report.Open)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "age_seconds") {
		t.Errorf("JSON carries an age: %s", data)
	}
	markdown := string(Markdown(report))
	if !strings.Contains(markdown, "As of 2026-04-10T12:00:00Z, 1 question is still open.") ||
		!strings.Contains(markdown, "| No documented hold | 1 | n/a | n/a | 1 |") {
		t.Errorf("open questions section:\n%s", markdown)
	}
}

func TestWithoutASnapshotTheReportHasNoOpenQuestions(t *testing.T) {
	report := Build([]backtest.Result{result("plan_approval", backtest.StatusExact, yes())}, nil, 1)

	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "open_questions") || strings.Contains(string(Markdown(report)), "still open") {
		t.Error("a report without a snapshot mentions open questions")
	}
}

func TestReadSnapshotIgnoresHostFieldsAndRefusesWhatItCannotCount(t *testing.T) {
	write := func(t *testing.T, content string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "pending.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	entry := `{"scope":"acme","case_id":"c1","case_revision":"r1","decision_kind":"plan_approval","asked_at":"2026-04-10T08:00:00Z"`
	snapshot, err := ReadSnapshot(write(t, `{"schema_version":"host.pending.v1","as_of":"2026-04-10T12:00:00Z","pending":[`+
		entry+`,"asked_person_id":"person-1","case_file":"c1.case.json","hold":{"since":"2026-04-10T09:00:00Z","revisit_at":"2026-04-12T00:00:00Z"}}]}`))
	if err != nil || len(snapshot.Pending) != 1 || !snapshot.Pending[0].held(snapshot.AsOf) {
		t.Fatalf("a host manifest with extra fields: %+v, %v", snapshot, err)
	}

	bad := map[string]string{
		"not JSON":                 `{"as_of":`,
		"no as_of":                 `{"pending":[]}`,
		"no pending list":          `{"as_of":"2026-04-10T12:00:00Z"}`,
		"pending is null":          `{"as_of":"2026-04-10T12:00:00Z","pending":null}`,
		"as_of is not a time":      `{"as_of":"today","pending":[]}`,
		"no case identity":         `{"as_of":"2026-04-10T12:00:00Z","pending":[{"decision_kind":"plan_approval"}]}`,
		"no decision kind":         `{"as_of":"2026-04-10T12:00:00Z","pending":[{"case_id":"c1","case_revision":"r1"}]}`,
		"repeated question":        `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `},` + entry + `}]}`,
		"asked after as_of":        `{"as_of":"2026-04-10T07:00:00Z","pending":[` + entry + `}]}`,
		"asked_at is not a time":   `{"as_of":"2026-04-10T12:00:00Z","pending":[{"case_id":"c1","case_revision":"r1","decision_kind":"k","asked_at":"earlier"}]}`,
		"hold ends before start":   `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"hold":{"since":"2026-04-12T00:00:00Z","revisit_at":"2026-04-10T09:00:00Z"}}]}`,
		"hold without times":       `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"hold":{}}]}`,
		"blank blocker_key":        `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"blocker_key":"   "}]}`,
		"negative blocked_items":   `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"blocked_items":-1}]}`,
		"holds end before start":   `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"holds":[{"since":"2026-04-10T10:00:00Z","until":"2026-04-10T09:00:00Z"}]}]}`,
		"holds overlap":            `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"holds":[{"since":"2026-04-10T08:30:00Z","until":"2026-04-10T10:00:00Z"},{"since":"2026-04-10T09:30:00Z","until":"2026-04-10T11:00:00Z"}]}]}`,
		"holds end after as_of":    `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"holds":[{"since":"2026-04-10T09:00:00Z","until":"2026-04-10T12:00:01Z"}]}]}`,
		"holds start before asked": `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"holds":[{"since":"2026-04-10T07:59:59Z","until":"2026-04-10T09:00:00Z"}]}]}`,
	}
	for name, content := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadSnapshot(write(t, content)); err == nil || !strings.Contains(err.Error(), "open questions snapshot") {
				t.Errorf("error %v, want one naming the snapshot", err)
			}
		})
	}
	empty, err := ReadSnapshot(write(t, `{"as_of":"2026-04-10T12:00:00Z","pending":[]}`))
	if err != nil || len(empty.Pending) != 0 {
		t.Errorf("an empty pending list: %+v, %v", empty, err)
	}
	if _, err := ReadSnapshot(filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Error("a missing snapshot was accepted")
	}
}

func TestADecisionKindThatIsNotAPlainTokenIsShownAsADigest(t *testing.T) {
	hostile := "plan` |\n| injected | 9 | 9 |\n\n# Heading"
	snapshot := Snapshot{AsOf: "2026-04-10T12:00:00Z", Pending: []OpenQuestion{
		openQuestion("c1", hostile, "2026-04-10T08:00:00Z", nil),
		openQuestion("c2", hostile, "2026-04-10T09:00:00Z", nil),
		openQuestion("c3", "plan_approval", "2026-04-10T09:00:00Z", nil),
	}}

	report := BuildWith(nil, nil, Options{MinCases: 1, Open: &snapshot})

	kinds := report.Open.Kinds
	if len(kinds) != 2 || kinds[0].DecisionKind != "plan_approval" || !strings.HasPrefix(kinds[1].DecisionKind, "sha256:") || kinds[1].NotHeld != 2 {
		t.Fatalf("kinds %+v", kinds)
	}
	markdown := string(Markdown(report))
	if strings.Contains(markdown, "injected") || strings.Contains(markdown, "# Heading") {
		t.Errorf("the host's text reached the report:\n%s", markdown)
	}
	if !strings.Contains(markdown, "| `"+kinds[1].DecisionKind+"` | 0 | 2 |") {
		t.Errorf("no row for the digest:\n%s", markdown)
	}
}

func TestOpenQuestionsRankSharedBlockersByBlockedWorkAndWaitOutsideDocumentedHolds(t *testing.T) {
	activeHold := &OpenHold{Since: "2026-04-09T00:00:00Z", RevisitAt: "2026-04-20T00:00:00Z"}
	entries := []OpenQuestion{
		{
			Scope: "acme", CaseID: "keyless-b", CaseRevision: "r1", DecisionKind: "ask_answer",
			AskedAt: "2026-04-10T09:30:00Z", BlockedItems: blockedCount(2),
		},
		{
			Scope: "acme", CaseID: "cleared-hold-2items", CaseRevision: "r1", DecisionKind: "plan_approval",
			AskedAt: "2026-04-10T08:00:00Z", BlockerKey: "cleared-key", BlockedItems: blockedCount(2),
			Holds: []OpenHoldSpan{{Since: "2026-04-10T08:30:00Z", Until: "2026-04-10T11:00:00Z"}},
		},
		{
			Scope: "acme", CaseID: "shared-deploy-1", CaseRevision: "r1", DecisionKind: "ask_decide",
			AskedAt: "2026-04-10T07:00:00Z", BlockerKey: "deploy:R1", BlockedItems: blockedCount(4),
		},
		{
			Scope: "acme", CaseID: "shared-deploy-2", CaseRevision: "r1", DecisionKind: "ask_decide",
			AskedAt: "2026-04-10T10:00:00Z", BlockerKey: "deploy:R1", BlockedItems: blockedCount(4),
		},
		{
			Scope: "beta", CaseID: "other-scope-deploy", CaseRevision: "r1", DecisionKind: "ask_decide",
			AskedAt: "2026-04-10T11:00:00Z", BlockerKey: "deploy:R1", BlockedItems: blockedCount(3),
		},
		{
			Scope: "acme", CaseID: "zero-blocked", CaseRevision: "r1", DecisionKind: "ask_verify",
			AskedAt: "2026-04-10T01:00:00Z", BlockerKey: "done-item", BlockedItems: blockedCount(0),
		},
		{
			Scope: "acme", CaseID: "conflicting-a", CaseRevision: "r1", DecisionKind: "ask_decide",
			AskedAt: "2026-04-10T06:00:00Z", BlockerKey: "overlap-unknown", BlockedItems: blockedCount(2),
		},
		{
			Scope: "acme", CaseID: "conflicting-b", CaseRevision: "r1", DecisionKind: "ask_decide",
			AskedAt: "2026-04-10T07:00:00Z", BlockerKey: "overlap-unknown", BlockedItems: blockedCount(3),
		},
		{
			Scope: "acme", CaseID: "keyed-missing-count", CaseRevision: "r1", DecisionKind: "ask_decide",
			AskedAt: "2026-04-10T05:00:00Z", BlockerKey: "deploy:R1",
		},
		{
			Scope: "acme", CaseID: "missing-both-unaged", CaseRevision: "r1", DecisionKind: "ask_answer",
		},
		{
			Scope: "acme", CaseID: "held-same-key", CaseRevision: "r1", DecisionKind: "ask_decide",
			AskedAt: "2026-04-08T12:00:00Z", BlockerKey: "deploy:R1", BlockedItems: blockedCount(10),
			Hold: activeHold,
		},
		{
			Scope: "acme", CaseID: "held-unkeyed", CaseRevision: "r1", DecisionKind: "plan_approval",
			AskedAt: "2026-04-09T12:00:00Z", BlockedItems: blockedCount(5),
			Hold: activeHold,
		},
	}

	forward := BuildWith(nil, nil, Options{MinCases: 1, Open: &Snapshot{AsOf: "2026-04-10T12:00:00Z", Pending: entries}})
	reversed := slices.Clone(entries)
	slices.Reverse(reversed)
	backward := BuildWith(nil, nil, Options{MinCases: 1, Open: &Snapshot{AsOf: "2026-04-10T12:00:00Z", Pending: reversed}})

	forwardJSON, err := json.Marshal(forward.Open)
	if err != nil {
		t.Fatal(err)
	}
	backwardJSON, err := json.Marshal(backward.Open)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(forwardJSON, backwardJSON) {
		t.Fatalf("open blocker ranking depended on input order:\nforward:  %s\nbackward: %s", forwardJSON, backwardJSON)
	}
	if !bytes.Equal(Markdown(forward), Markdown(backward)) {
		t.Fatal("open blocker Markdown depended on input order")
	}

	got := forward.Open
	if got.WithoutBlockerKey != 3 || got.WithoutBlockedItems != 2 || got.InconsistentBlockedItems != 1 {
		t.Fatalf("missing/inconsistent counts: without_blocker_key=%d (want 3), without_blocked_items=%d (want 2), inconsistent=%d (want 1)",
			got.WithoutBlockerKey, got.WithoutBlockedItems, got.InconsistentBlockedItems)
	}

	if len(got.Blockers) != 8 {
		t.Fatalf("expected 8 unheld blocker groups, got %d: %+v", len(got.Blockers), got.Blockers)
	}
	if got.Blockers[0].Scope != "acme" || got.Blockers[0].BlockerKey != "deploy:R1" ||
		got.Blockers[0].Questions != 2 || got.Blockers[0].BlockedItems == nil || *got.Blockers[0].BlockedItems != 4 ||
		got.Blockers[0].WaitOutsideHoldsSeconds == nil || *got.Blockers[0].WaitOutsideHoldsSeconds != 18000 {
		t.Fatalf("rank 1 mismatch (held or uncounted asks must not merge into active deploy:R1 group): %+v", got.Blockers[0])
	}
	if got.Blockers[1].Scope != "beta" || got.Blockers[1].BlockerKey != "deploy:R1" ||
		got.Blockers[1].Questions != 1 || got.Blockers[1].BlockedItems == nil || *got.Blockers[1].BlockedItems != 3 {
		t.Fatalf("rank 2 mismatch (exact 3 in beta scope ranks ahead of at-least-3 lower bound): %+v", got.Blockers[1])
	}
	if got.Blockers[2].BlockerKey != "overlap-unknown" || got.Blockers[2].Questions != 2 ||
		got.Blockers[2].BlockedItems != nil || got.Blockers[2].MinBlockedItems == nil || *got.Blockers[2].MinBlockedItems != 3 {
		t.Fatalf("rank 3 mismatch (disagreeing 2 and 3 must omit exact blocked_items and rank by lower bound 3): %+v", got.Blockers[2])
	}
	if got.Blockers[3].BlockerKey != "" || got.Blockers[3].Cases[0].CaseID != "keyless-b" ||
		got.Blockers[3].WaitOutsideHoldsSeconds == nil || *got.Blockers[3].WaitOutsideHoldsSeconds != 9000 {
		t.Fatalf("rank 4 mismatch (2h30m unheld wait should beat 1h30m wait after subtracting cleared hold): %+v", got.Blockers[3])
	}
	if got.Blockers[4].BlockerKey != "cleared-key" ||
		got.Blockers[4].WaitOutsideHoldsSeconds == nil || *got.Blockers[4].WaitOutsideHoldsSeconds != 5400 ||
		got.Blockers[4].OldestAgeSeconds == nil || *got.Blockers[4].OldestAgeSeconds != 14400 {
		t.Fatalf("rank 5 mismatch (cleared hold should reduce 4h raw age to 1h30m wait outside holds): %+v", got.Blockers[4])
	}
	if got.Blockers[5].BlockerKey != "deploy:R1" || got.Blockers[5].Questions != 1 ||
		got.Blockers[5].BlockedItems != nil || got.Blockers[5].Cases[0].CaseID != "keyed-missing-count" {
		t.Fatalf("rank 6 mismatch (keyed entry without blocked_items must remain singleton and rank ahead of 0): %+v", got.Blockers[5])
	}
	if got.Blockers[6].BlockerKey != "" || got.Blockers[6].BlockedItems != nil ||
		got.Blockers[6].WaitOutsideHoldsSeconds != nil || got.Blockers[6].Cases[0].CaseID != "missing-both-unaged" {
		t.Fatalf("rank 7 mismatch (unknown blocked_items must rank ahead of explicit 0): %+v", got.Blockers[6])
	}
	if got.Blockers[7].BlockerKey != "done-item" || got.Blockers[7].BlockedItems == nil || *got.Blockers[7].BlockedItems != 0 {
		t.Fatalf("rank 8 mismatch (explicit blocked_items=0 must stay distinct from absent and rank after unknown): %+v", got.Blockers[7])
	}
	if !strings.Contains(string(forwardJSON), `"blocked_items":0`) || !strings.Contains(string(forwardJSON), `"min_blocked_items":3`) {
		t.Fatalf("JSON omitted explicit blocked_items 0 or min_blocked_items 3: %s", forwardJSON)
	}
	md := string(Markdown(forward))
	if !strings.Contains(md, "| at least 3 |") {
		t.Fatalf("Markdown lacks lower-bound blocked items label:\n%s", md)
	}

	if len(got.HeldBlockers) != 2 ||
		got.HeldBlockers[0].BlockerKey != "deploy:R1" || *got.HeldBlockers[0].BlockedItems != 10 ||
		got.HeldBlockers[1].Cases[0].CaseID != "held-unkeyed" || *got.HeldBlockers[1].BlockedItems != 5 {
		t.Fatalf("held blocker groups mismatch: %+v", got.HeldBlockers)
	}

	leap := BuildWith(nil, nil, Options{MinCases: 1, Open: &Snapshot{
		AsOf: "2017-01-01T00:00:00Z",
		Pending: []OpenQuestion{{
			Scope: "acme", CaseID: "leap", CaseRevision: "r1", DecisionKind: "ask_answer",
			AskedAt: "2016-12-31T23:59:59Z", BlockedItems: blockedCount(1),
		}},
	}})
	if *leap.Open.NotHeld.OldestAgeSeconds != 2 || *leap.Open.Blockers[0].OldestAgeSeconds != 2 || *leap.Open.Blockers[0].WaitOutsideHoldsSeconds != 2 {
		t.Fatalf("leap-second elapsed mismatch between summary and ranking: %+v", leap.Open)
	}
}

func TestOpenQuestionsSanitizeUntrustedBlockerAndCaseTokens(t *testing.T) {
	hostileScope := "acme` | bad |\n# InjectedScope"
	hostileKey := "key` | 999 |\n# InjectedKey"
	hostileCase := "case` | 888 |\n# InjectedCase"
	hostileRev := "rev` | 777"
	snapshot := Snapshot{AsOf: "2026-04-10T12:00:00Z", Pending: []OpenQuestion{{
		Scope: hostileScope, CaseID: hostileCase, CaseRevision: hostileRev, DecisionKind: "plan_approval",
		AskedAt: "2026-04-10T10:00:00Z", BlockerKey: hostileKey, BlockedItems: blockedCount(1),
	}}}

	built := BuildWith(nil, nil, Options{MinCases: 1, Open: &snapshot})
	if len(built.Open.Blockers) != 1 {
		t.Fatalf("expected 1 blocker group, got %+v", built.Open.Blockers)
	}
	g := built.Open.Blockers[0]
	for name, token := range map[string]string{
		"scope":       g.Scope,
		"blocker_key": g.BlockerKey,
		"case_id":     g.Cases[0].CaseID,
		"case_rev":    g.Cases[0].CaseRevision,
	} {
		if !strings.HasPrefix(token, "sha256:") {
			t.Errorf("%s was not hashed to an opaque digest: %q", name, token)
		}
	}
	md := string(Markdown(built))
	for _, leak := range []string{"InjectedScope", "InjectedKey", "InjectedCase", "777", "888", "999"} {
		if strings.Contains(md, leak) {
			t.Errorf("untrusted host string %q reached Markdown:\n%s", leak, md)
		}
	}
}
