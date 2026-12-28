package decisions_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const choice = `{
	"scope":"example","case_id":"change-1","case_revision":"r1",
	"source":"human","decided_at":"2026-01-15T12:01:00Z","option_id":"hold",
	"asked_person_id":"p1","human_wait":"1m","outcome":"reopened"
}`

func document(records ...string) []byte {
	return []byte(`{"schema_version":"v1","decisions":[` + strings.Join(records, ",") + `]}`)
}

func fixedCase() format.Case {
	return format.Case{
		Scope: "example", ID: "change-1", Revision: "r1",
		AskedAt: "2026-01-15T13:00:00+01:00",
		Options: []format.Option{{ID: "hold", Label: "Hold"}},
	}
}

func TestLookupUsesExactScopeIDAndRevision(t *testing.T) {
	other := strings.ReplaceAll(strings.ReplaceAll(choice, "r1", "r2"), "p1", "p2")
	crossScope := strings.ReplaceAll(strings.ReplaceAll(choice, "example", "another"), "p1", "p3")
	set, err := decisions.Parse(document(choice, other, crossScope))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ scope, rev, person string }{
		{"example", "r1", "p1"}, {"example", "r2", "p2"}, {"another", "r1", "p3"},
	} {
		c := fixedCase()
		c.Scope, c.Revision = tt.scope, tt.rev
		got, err := set.Lookup(c)
		if err != nil || got.AskedPersonID != tt.person || got.OptionID != "hold" || got.Outcome != "reopened" {
			t.Fatalf("lookup %v: got %+v, %v", tt, got, err)
		}
	}
	for _, changed := range []func(*format.Case){
		func(c *format.Case) { c.ID = "change-2" },
		func(c *format.Case) { c.Revision = "r3" },
		func(c *format.Case) { c.Scope = "" },
	} {
		c := fixedCase()
		changed(&c)
		if _, err := set.Lookup(c); !errors.Is(err, decisions.ErrNotFound) {
			t.Fatalf("want no match, got %v", err)
		}
	}
}

func TestParseRejectsInvalidDecisionFiles(t *testing.T) {
	automatic := strings.Replace(choice, `"human"`, `"automatic"`, 1)
	change := func(from, to string) []byte {
		return document(strings.Replace(choice, from, to, 1))
	}
	for _, tt := range []struct {
		name  string
		data  []byte
		field string
	}{
		{"wrong version", []byte(`{"schema_version":"v2","decisions":[]}`), "schema_version"},
		{"multiple documents", append(document(choice), '{', '}'), "trailing"},
		{"invalid UTF8", []byte{0xff}, "UTF-8"},
		{"too large", bytes.Repeat([]byte(" "), format.MaxDocumentBytes+1), "limit"},
		{"duplicate decision", document(choice, choice), "decisions[1]"},
		{"duplicate key", change(`"hold"`, `"hold","option_id":"go"`), "option_id"},
		{"unknown field", change(`"hold"`, `"hold","prompt":"secret"`), "prompt"},
		{"missing ID", change(`"case_id":"change-1",`, ""), "case_id"},
		{"blank revision", change("r1", " "), "case_revision"},
		{"bad timestamp", change("2026-01-15T12:01:00Z", "yesterday"), "decided_at"},
		{"unknown outcome", change("reopened", "maybe"), "outcome"},
		{"both labels", change(`"hold"`, `"hold","answer":"Wait"`), "option_id"},
		{"neither label", change(`"option_id":"hold",`, ""), "option_id"},
		{"blank answer", change(`"option_id":"hold"`, `"answer":" "`), "answer"},
		{"invalid wait", change("1m", "soon"), "human_wait"},
		{"negative wait", change("1m", "-1m"), "human_wait"},
		{"automatic with wait", document(automatic), "human_wait"},
		{"automatic with wait only", document(strings.Replace(automatic, `"asked_person_id":"p1",`, "", 1)), "human_wait"},
		{"automatic with person only", document(strings.Replace(automatic, `"human_wait":"1m",`, "", 1)), "asked_person_id"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := decisions.Parse(tt.data); err == nil || !strings.Contains(err.Error(), tt.field) {
				t.Fatalf("want error mentioning %s, got %v", tt.field, err)
			}
		})
	}
}

func TestLookupRejectsWrongOptionKindAndChronology(t *testing.T) {
	set, err := decisions.Parse(document(choice))
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*format.Case){
		func(c *format.Case) { c.Options[0].ID = "approve" },
		func(c *format.Case) { c.Options = nil },
		func(c *format.Case) { c.AskedAt = "2026-01-15T12:01:01Z" },
	} {
		c := fixedCase()
		change(&c)
		if _, err := set.Lookup(c); err == nil || errors.Is(err, decisions.ErrNotFound) {
			t.Fatalf("want incompatible record, got %v", err)
		}
	}
}

func TestReadKeepsAutomaticUnknownAndImmediateWaitsDistinct(t *testing.T) {
	const responses = `{"schema_version":"v1","decisions":[
		{"case_id":"a","case_revision":"r1","source":"automatic","decided_at":"2026-01-10T10:02:00Z","answer":"hold"},
		{"case_id":"b","case_revision":"r1","source":"human","decided_at":"2026-01-10T10:01:00Z","answer":"hold","human_wait":"0s","outcome":"reverted"},
		{"case_id":"c","case_revision":"r1","source":"human","decided_at":"2026-01-10T10:01:00Z","answer":"hold","outcome":"rolled_back"}
	]}`
	set, err := decisions.Read(strings.NewReader(responses))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ id, source, wait, outcome string }{
		{"a", "automatic", "", "unknown"},
		{"b", "human", "0s", "reverted"},
		{"c", "human", "", "rolled_back"},
	} {
		c := format.Case{ID: tt.id, Revision: "r1", AskedAt: "2026-01-10T10:01:00Z"}
		d, err := set.Lookup(c)
		if err != nil || d.Source != tt.source || d.HumanWait != tt.wait || d.Outcome != tt.outcome {
			t.Errorf("lookup %s: got %+v, %v", tt.id, d, err)
		}
	}
}

func TestParseRejectsTrailingAnswersWithoutEchoingThem(t *testing.T) {
	data := append(document(choice), []byte(` "private held-out answer"`)...)
	if _, err := decisions.Parse(data); err == nil || !strings.Contains(err.Error(), "trailing") || strings.Contains(err.Error(), "private held-out answer") {
		t.Fatalf("expected a trailing data error without the value, got %v", err)
	}
}

func TestReadPreservesInputErrors(t *testing.T) {
	want := errors.New("cannot read decisions")
	if _, err := decisions.Read(iotest.ErrReader(want)); !errors.Is(err, want) {
		t.Fatalf("want input error, got %v", err)
	}
}

func TestReadStopsAtTheDocumentLimit(t *testing.T) {
	r := bytes.NewReader(make([]byte, format.MaxDocumentBytes+100))
	if _, err := decisions.Read(r); err == nil || !strings.Contains(err.Error(), "limit") || r.Len() != 99 {
		t.Fatalf("expected a bounded read, got %d unread bytes and %v", r.Len(), err)
	}
}

func TestLookupRejectsAWaitLongerThanTheDecisionWindow(t *testing.T) {
	set, err := decisions.Parse(document(choice))
	if err != nil {
		t.Fatal(err)
	}
	c := fixedCase()
	c.AskedAt = "2026-01-15T12:00:59Z"
	if _, err := set.Lookup(c); err == nil || !strings.Contains(err.Error(), "human_wait") {
		t.Fatalf("want invalid wait, got %v", err)
	}
}

func TestSyntheticCasesKeepLabelsOutOfAssessmentInputs(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "backtest")
	data, err := os.ReadFile(filepath.Join(dir, "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}
	set, err := decisions.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "cases", "*.case.json"))
	if err != nil || len(paths) != 3 {
		t.Fatalf("expected three cases, got %v, %v", paths, err)
	}
	want := map[string]string{"export": "approve", "rollout": "hold", "retention": "Keep failed deliveries for 14 days."}
	var file decisions.File
	if err := json.Unmarshal(data, &file); err != nil || len(file.Decisions) != len(paths) {
		t.Fatalf("expected one decision per case, got %d, %v", len(file.Decisions), err)
	}
	heldOut := []string{`"outcome"`, `"option_id"`, `"answer"`, `"human_wait"`, `"asked_person_id"`, `"decided_at"`}
	for _, d := range file.Decisions {
		heldOut = append(heldOut, d.Answer, d.AskedPersonID, d.DecidedAt.Format(time.RFC3339))
	}
	for _, name := range paths {
		c, err := format.ReadCaseFile(name)
		if err != nil {
			t.Fatal(err)
		}
		before, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		d, err := set.Lookup(c)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want[c.ID] != d.OptionID+d.Answer {
			t.Fatalf("%s: unexpected label", c.ID)
		}
		delete(want, c.ID)
		after, err := json.Marshal(c)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("lookup modified case %q", c.ID)
		}
		for _, s := range heldOut {
			if s != "" && bytes.Contains(before, []byte(s)) {
				t.Fatalf("%s: found held-out data", c.ID)
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing cases: %v", want)
	}
}

func TestDecisionsEnforceStrictRFC3339DateTimeOnDecidedAtAndAskedAt(t *testing.T) {
	for _, validDecided := range []string{
		"2026-03-14t16:25:00z",
		"1990-12-31T23:59:60Z",
		"1990-12-31t15:59:60-08:00",
	} {
		doc := []byte(`{"schema_version":"v1","decisions":[{"case_id":"c1","case_revision":"r1","source":"human","decided_at":"` + validDecided + `","answer":"ok"}]}`)
		set, err := decisions.Parse(doc)
		if err != nil {
			t.Fatalf("expected valid RFC 3339 decided_at %q to pass, got %v", validDecided, err)
		}
		c := format.Case{ID: "c1", Revision: "r1", AskedAt: validDecided}
		if _, err := set.Lookup(c); err != nil {
			t.Fatalf("Lookup with asked_at=%q and decided_at=%q failed: %v", validDecided, validDecided, err)
		}
	}

	nextSecondDoc := []byte(`{"schema_version":"v1","decisions":[{"case_id":"c1","case_revision":"r1","source":"human","decided_at":"1991-01-01T00:00:00Z","human_wait":"1s","answer":"ok"}]}`)
	nextSecondSet, err := decisions.Parse(nextSecondDoc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nextSecondSet.Lookup(format.Case{ID: "c1", Revision: "r1", AskedAt: "1990-12-31T23:59:60Z"}); err != nil {
		t.Fatalf("expected 1s wait from 23:59:60Z leap second to 00:00:00Z to succeed, got %v", err)
	}

	inLeapDoc := []byte(`{"schema_version":"v1","decisions":[{"case_id":"c1","case_revision":"r1","source":"human","decided_at":"1990-12-31T23:59:60.1Z","answer":"ok"}]}`)
	inLeapSet, err := decisions.Parse(inLeapDoc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inLeapSet.Lookup(format.Case{ID: "c1", Revision: "r1", AskedAt: "1990-12-31T23:59:60.9Z"}); err == nil {
		t.Fatal("expected decided_at 23:59:60.1Z before asked_at 23:59:60.9Z to fail")
	}

	for _, invalidDecided := range []string{
		"2026-03-14T23:59:60Z",
		"2026-03-15T08:59:60+09:00",
		"2026-03-14T16:25:00,5Z",
		"2026-03-14T6:25:00Z",
		"1990-12-31T23:58:60Z",
		"1990-12-31T15:59:60-07:00",
	} {
		doc := []byte(`{"schema_version":"v1","decisions":[{"case_id":"c1","case_revision":"r1","source":"human","decided_at":"` + invalidDecided + `","answer":"ok"}]}`)
		if _, err := decisions.Parse(doc); err == nil || !strings.Contains(err.Error(), "decided_at") {
			t.Errorf("expected invalid RFC 3339 decided_at %q to fail on decided_at, got %v", invalidDecided, err)
		}
	}
}

func TestLookupChecksExactOrderAndWholeNanosecondsAvailableToWait(t *testing.T) {
	for _, tt := range []struct {
		asked, decided, wait, problem string
	}{
		{"2026-03-14T16:25:00.1234567899Z", "2026-03-14T16:25:00.1234567891Z", "0s", "decided_at"},
		{"2026-03-14T16:25:00.1234567891Z", "2026-03-14T16:25:00.1234567899Z", "0s", ""},
		{"2026-03-14T16:25:00.1234567891Z", "2026-03-14T17:25:00.12345678910+01:00", "0s", ""},
		{"2026-03-14T16:25:00.9999999999Z", "2026-03-14T16:25:01Z", "1ns", "human_wait"},
		{"2026-03-14T16:25:00.999999999Z", "2026-03-14T16:25:01Z", "1ns", ""},
		{"2400-01-01T00:00:00Z", "1990-12-31T23:59:60Z", "0s", "decided_at"},
		{"1990-12-31T23:59:60Z", "2400-01-01T00:00:00Z", "1s", ""},
		{"1990-12-31T23:59:59Z", "1991-01-01T00:00:00Z", "2s", ""},
		{"1990-12-31T23:59:59Z", "1991-01-01T00:00:00Z", "2001ms", "human_wait"},
		{"1991-01-01T08:59:60+09:00", "1991-01-01T00:00:00Z", "1s", ""},
		{"1991-01-01T00:00:00Z", "1990-12-31T23:59:59Z", "0s", "decided_at"},
		{"1991-12-31T23:59:59Z", "1992-01-01T00:00:00Z", "2s", "human_wait"},
	} {
		record := strings.NewReplacer("2026-01-15T12:01:00Z", tt.decided, "1m", tt.wait).Replace(choice)
		set, err := decisions.Parse(document(record))
		if err != nil {
			t.Fatal(err)
		}
		c := fixedCase()
		c.AskedAt = tt.asked
		_, err = set.Lookup(c)
		if (err == nil) != (tt.problem == "") || (err != nil && !strings.Contains(err.Error(), tt.problem)) {
			t.Errorf("ask %s, decision %s, wait %s: got %v, wanted error field %q", tt.asked, tt.decided, tt.wait, err, tt.problem)
		}
	}
}

func TestDecisionsParseAndLookupValidateHoldIntervalsAndRoundTripJSON(t *testing.T) {
	validDoc := document(`{
		"scope":"example","case_id":"change-1","case_revision":"r1",
		"source":"human","decided_at":"2026-01-15T12:10:00Z","option_id":"hold",
		"asked_person_id":"p1","human_wait":"10m","outcome":"clean",
		"holds":[
			{"since":"2026-01-15T12:00:00Z","until":"2026-01-15T12:04:00Z"},
			{"since":"2026-01-15T12:05:00Z","until":"2026-01-15T12:10:00Z"}
		]
	}`)
	set, err := decisions.Parse(validDoc)
	if err != nil {
		t.Fatalf("expected valid holds to parse, got %v", err)
	}
	c := fixedCase()
	c.AskedAt = "2026-01-15T12:00:00Z"
	got, err := set.Lookup(c)
	if err != nil {
		t.Fatalf("expected valid holds to pass Lookup, got %v", err)
	}
	if len(got.Holds) != 2 || got.Holds[0].SinceRFC3339() != "2026-01-15T12:00:00Z" || got.Holds[1].UntilRFC3339() != "2026-01-15T12:10:00Z" {
		t.Fatalf("unexpected parsed holds: %+v", got.Holds)
	}

	marshaled, err := json.Marshal(decisions.File{SchemaVersion: "v1", Decisions: []decisions.Decision{got}})
	if err != nil {
		t.Fatalf("marshal round-trip failed: %v", err)
	}
	if _, err := decisions.Parse(marshaled); err != nil {
		t.Fatalf("re-parse marshaled decision with holds failed: %v\njson=%s", err, string(marshaled))
	}

	cAfterHoldStart := fixedCase()
	cAfterHoldStart.AskedAt = "2026-01-15T12:00:01Z"
	if _, err := set.Lookup(cAfterHoldStart); err == nil || !strings.Contains(err.Error(), "asked_at") {
		t.Fatalf("expected hold before asked_at to fail Lookup, got %v", err)
	}

	for _, tt := range []struct {
		name  string
		holds string
		src   string
		field string
	}{
		{"automatic with holds", `[{"since":"2026-01-15T12:00:00Z","until":"2026-01-15T12:01:00Z"}]`, "automatic", "holds"},
		{"unknown hold property", `[{"since":"2026-01-15T12:00:00Z","until":"2026-01-15T12:01:00Z","reason":"secret"}]`, "human", "reason"},
		{"invalid RFC3339 since", `[{"since":"not-a-time","until":"2026-01-15T12:01:00Z"}]`, "human", "since"},
		{"zero length hold", `[{"since":"2026-01-15T12:00:30Z","until":"2026-01-15T12:00:30Z"}]`, "human", "holds[0]"},
		{"reversed hold", `[{"since":"2026-01-15T12:00:40Z","until":"2026-01-15T12:00:20Z"}]`, "human", "holds[0]"},
		{"overlapping holds", `[{"since":"2026-01-15T12:00:00Z","until":"2026-01-15T12:00:40Z"},{"since":"2026-01-15T12:00:30Z","until":"2026-01-15T12:00:50Z"}]`, "human", "holds[1]"},
		{"unsorted holds", `[{"since":"2026-01-15T12:00:30Z","until":"2026-01-15T12:00:40Z"},{"since":"2026-01-15T12:00:10Z","until":"2026-01-15T12:00:20Z"}]`, "human", "holds[1]"},
		{"hold after decided_at", `[{"since":"2026-01-15T12:00:30Z","until":"2026-01-15T12:01:01Z"}]`, "human", "holds[0]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := `{"case_id":"c1","case_revision":"r1","source":"` + tt.src + `","decided_at":"2026-01-15T12:01:00Z","answer":"ok","holds":` + tt.holds + `}`
			if _, err := decisions.Parse(document(rec)); err == nil || !strings.Contains(err.Error(), tt.field) {
				t.Fatalf("expected error mentioning %q, got %v", tt.field, err)
			}
		})
	}
}

func TestConflictingResolutionMarkersAreRejected(t *testing.T) {
	for _, fields := range []string{
		`"resolved_via":"routed","resolved_by":"policy"`,
		`"resolved_via":"routed"`,
		`"resolved_via":"local","resolved_by":"person","answered_person_id":"other"`,
		`"answered_person_id":"other"`,
	} {
		if _, err := decisions.Parse(document(strings.Replace(choice, "{", "{"+fields+",", 1))); err == nil {
			t.Errorf("accepted %s on human decision", fields)
		}
	}
}
