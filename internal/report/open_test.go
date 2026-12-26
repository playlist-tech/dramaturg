package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
)

func openQuestion(id, kind, asked string, hold *OpenHold) OpenQuestion {
	return OpenQuestion{Scope: "acme", CaseID: id, CaseRevision: "r1", DecisionKind: kind, AskedAt: asked, Hold: hold}
}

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
		"not JSON":               `{"as_of":`,
		"no as_of":               `{"pending":[]}`,
		"no pending list":        `{"as_of":"2026-04-10T12:00:00Z"}`,
		"pending is null":        `{"as_of":"2026-04-10T12:00:00Z","pending":null}`,
		"as_of is not a time":    `{"as_of":"today","pending":[]}`,
		"no case identity":       `{"as_of":"2026-04-10T12:00:00Z","pending":[{"decision_kind":"plan_approval"}]}`,
		"no decision kind":       `{"as_of":"2026-04-10T12:00:00Z","pending":[{"case_id":"c1","case_revision":"r1"}]}`,
		"repeated question":      `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `},` + entry + `}]}`,
		"asked after as_of":      `{"as_of":"2026-04-10T07:00:00Z","pending":[` + entry + `}]}`,
		"asked_at is not a time": `{"as_of":"2026-04-10T12:00:00Z","pending":[{"case_id":"c1","case_revision":"r1","decision_kind":"k","asked_at":"earlier"}]}`,
		"hold ends before start": `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"hold":{"since":"2026-04-12T00:00:00Z","revisit_at":"2026-04-10T09:00:00Z"}}]}`,
		"hold without times":     `{"as_of":"2026-04-10T12:00:00Z","pending":[` + entry + `,"hold":{}}]}`,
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
