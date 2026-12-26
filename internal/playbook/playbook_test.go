package playbook

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/format"
)

const rule = `{"id":"a","rule":"Test with fixtures","scope":"acme","status":"approved","approved_at":"2026-02-01T09:05:00Z"}`

func document(entries ...string) []byte {
	return []byte(`{"schema_version":"v1","entries":[` + strings.Join(entries, ",") + `]}`)
}

func TestBookIsValidatedInFullBeforeUse(t *testing.T) {
	for name, raw := range map[string][]byte{
		"malformed":          []byte("{"),
		"extra JSON":         append(document(), []byte("{}")...),
		"unknown version":    []byte(`{"schema_version":"v2","entries":[]}`),
		"no scope":           document(strings.Replace(rule, `"scope":"acme",`, "", 1)),
		"wildcard":           document(strings.Replace(rule, "acme", "acme*", 1)),
		"blank scope":        document(strings.Replace(rule, "acme", " ", 1)),
		"missing approval":   document(strings.Replace(rule, `,"approved_at":"2026-02-01T09:05:00Z"`, "", 1)),
		"bad time":           document(strings.Replace(rule, "01T09", "32T09", 1)),
		"unknown status":     document(strings.Replace(rule, "approved", "active", 1)),
		"duplicate":          document(rule, rule),
		"duplicate property": document(strings.Replace(rule, `"id":`, `"id":"b","id":`, 1)),
		"personal selector":  document(strings.Replace(rule, `"id":`, `"user":"pat","id":`, 1)),
		"no kinds":           document(strings.Replace(rule, `"id":`, `"decision_kinds":[],"id":`, 1)),
		"duplicate kind":     document(strings.Replace(rule, `"id":`, `"decision_kinds":["x","x"],"id":`, 1)),
		"oversize":           append(document(), []byte(strings.Repeat(" ", format.MaxDocumentBytes))...),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(raw)
			if err == nil || strings.Contains(err.Error(), "Test with fixtures") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestSelectionFiltersByScopeKindStatusAndExactApprovalTime(t *testing.T) {
	raw := document(rule,
		`{"id":"draft","rule":"Not yet","scope":"acme","status":"proposed","approved_at":"2025-01-01T00:00:00Z"}`,
		`{"id":"past","rule":"Withdrawn","scope":"acme","status":"retired","approved_at":"2025-01-01T00:00:00Z"}`,
		`{"id":"b","rule":"Check the plan","scope":"acme","status":"approved","approved_at":"2026-02-01T04:05:00.0000000001-05:00","decision_kinds":["plan","verify"]}`,
		`{"id":"c","rule":"Check the diff","scope":"other","status":"approved","approved_at":"2024-01-01T00:00:00Z"}`)
	b, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		scope, kind, asked string
		mode               Mode
		want               string
	}{
		{"acme", "plan", "2026-02-01T09:05:00Z", Historical, "a"},
		{"acme", "plan", "2026-02-01T09:05:00.00000000009Z", Historical, "a"},
		{"acme", "plan", "2026-02-01T09:05:00.00000000010Z", Historical, "ab"},
		{"acme", "verify", "2026-02-02T00:00:00Z", Live, "ab"},
		{"acme", "merge", "2026-02-02T00:00:00Z", Live, "a"},
		{"other", "plan", "2026-02-02T00:00:00Z", Live, "c"},
		{"acme", "plan", "2025-02-02T00:00:00Z", Historical, ""},
		{"acme", "plan", "2025-02-02T00:00:00Z", Counterfactual, "ab"},
		{"acme", "merge", "2025-02-02T00:00:00Z", Counterfactual, "a"},
		{"acme", "plan", "", Counterfactual, ""},
		{"acme", "plan", "", Live, ""},
		{"ACME", "plan", "2027-01-01T00:00:00Z", Counterfactual, ""},
		{"", "plan", "2027-01-01T00:00:00Z", Historical, ""},
	} {
		got, err := b.Apply(format.Case{Scope: tc.scope, DecisionKind: tc.kind, AskedAt: tc.asked}, tc.mode)
		if err != nil {
			t.Fatal(err)
		}
		ids, _ := Identity(got.Playbook)
		if strings.Join(ids, "") != tc.want {
			t.Errorf("%+v got %v", tc, ids)
		}
	}
}

func TestHistoryDoesNotTrustUndatedOrFutureInlineRules(t *testing.T) {
	b, err := Parse(document(rule))
	if err != nil {
		t.Fatal(err)
	}
	c := format.Case{Scope: "acme", AskedAt: "2026-02-02T00:00:00Z"}
	for _, in := range []format.PlaybookEntry{
		{ID: "inline", Scope: "acme", Rule: "Test"},
		{ID: "inline", Scope: "acme", Rule: "Test", ApprovedAt: "2027-01-01T00:00:00Z"},
		{ID: "a", Scope: "acme", Rule: "Duplicate", ApprovedAt: c.AskedAt},
	} {
		c.Playbook = []format.PlaybookEntry{in}
		if _, err := b.Apply(c, Historical); err == nil {
			t.Errorf("accepted %+v", in)
		}
	}
	c.Playbook = []format.PlaybookEntry{{ID: "inline", Rule: "Prefer offline", Scope: "acme", ApprovedAt: c.AskedAt}}
	got, err := b.Apply(c, Historical)
	if err != nil {
		t.Fatal(err)
	}
	ids, _ := Identity(got.Playbook)
	if strings.Join(ids, ",") != "inline,a" || len(c.Playbook) != 1 {
		t.Fatal(ids)
	}
	c.Question = strings.Repeat("x", format.MaxDocumentBytes)
	if _, err := b.Apply(c, Historical); err == nil {
		t.Fatal("oversized combined case")
	}
}

func TestPlaybookApprovalOrderAcrossLeapSecondAndLongIntervals(t *testing.T) {
	times := []string{"0001-01-01T00:00:00Z", "2016-12-31T23:59:59.9999999999999Z", "2017-01-01t00:59:60+01:00", "2016-12-31T23:59:60.1Z", "2017-01-01T00:00:00z", "9999-12-31T23:59:59.123Z"}
	for i, a := range times {
		for j, b := range times {
			if eligible(a, b, Historical) != (i <= j) {
				t.Errorf("%s <= %s", a, b)
			}
		}
	}
}

func TestPlaybookExampleLoads(t *testing.T) {
	b, err := Load("../../examples/playbook.json")
	if err != nil {
		t.Fatal(err)
	}
	c, err := format.ReadCaseFile("../../examples/backtest/cases/export.case.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.Apply(c, Historical)
	if err != nil || len(got.Playbook) != 1 {
		t.Fatalf("%+v, %v", got.Playbook, err)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := format.ParseCase(data); err != nil {
		t.Fatal(err)
	}
}

func TestSignOffExamplesValidateAndReceiveTheRule(t *testing.T) {
	b, err := Load("../../examples/sign-off/playbook.json")
	if err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob("../../examples/sign-off/cases/*.case.json")
	if err != nil || len(paths) != 5 {
		t.Fatalf("%d cases, %v", len(paths), err)
	}
	for _, path := range paths {
		c, err := format.ReadCaseFile(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		got, err := b.Apply(c, Historical)
		if err != nil || len(got.Playbook) != 1 || got.Playbook[0].ID != "release-sign-off" {
			t.Errorf("%s: %+v, %v", path, got.Playbook, err)
		}
	}
}
