package backtest

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func TestTextResultsBindThePersonAndAnswerWithoutCopyingEither(t *testing.T) {
	c := format.Case{Scope: "acme", ID: "one", Revision: "r1"}
	d := decisions.Decision{
		Scope: c.Scope, CaseID: c.ID, CaseRevision: c.Revision, Source: "human",
		DecidedAt: time.Date(2026, 2, 1, 10, 15, 0, 0, time.UTC), AskedPersonID: "owner-a", Answer: "hold",
	}
	r := initialResult(c, d, nil)
	b, err := json.Marshal(r)
	if err != nil || strings.Contains(string(b), d.AskedPersonID) || strings.Contains(string(b), d.Answer) {
		t.Fatalf("unexpected personal data or encoding failure: %s, %v", b, err)
	}
	if r.DecisionDigest == "" || r.DecisionDigest != DecisionDigest(d) {
		t.Fatal("no binding for the human answer")
	}
	for field, change := range map[string]func(*decisions.Decision){
		"recipient":         func(x *decisions.Decision) { x.AskedPersonID = "owner-b" },
		"missing recipient": func(x *decisions.Decision) { x.AskedPersonID = "" },
		"answer":            func(x *decisions.Decision) { x.Answer = "hold until Friday" },
		"scope":             func(x *decisions.Decision) { x.Scope = "other" },
		"case":              func(x *decisions.Decision) { x.CaseID = "two" },
		"revision":          func(x *decisions.Decision) { x.CaseRevision = "r2" },
		"time":              func(x *decisions.Decision) { x.DecidedAt = x.DecidedAt.Add(time.Nanosecond) },
	} {
		other := d
		change(&other)
		if got := DecisionDigest(other); got == "" || got == r.DecisionDigest {
			t.Errorf("changed %s did not produce a distinct binding", field)
		}
	}
	fixed := d
	fixed.OptionID, fixed.Answer = d.Answer, ""
	want := record.Digest([]byte(`["acme","one","r1","owner-a","hold","2026-02-01T10:15:00Z"]`))
	if got := DecisionDigest(fixed); got != want || got == r.DecisionDigest {
		t.Fatal("fixed-option binding changed or collided with text")
	}
	d.Source, d.AskedPersonID = "automatic", ""
	if DecisionDigest(d) != "" || DecisionDigest(decisions.Decision{Source: "human"}) != "" {
		t.Fatal("only human decisions have a binding")
	}
}

func TestFixedResultsBindTheAskedPersonWithoutStoringTheirIdentifier(t *testing.T) {
	c := format.Case{Scope: "acme", ID: "one", Revision: "r1"}
	d := decisions.Decision{Source: "human", Scope: c.Scope, CaseID: c.ID, CaseRevision: c.Revision, OptionID: "hold", AskedPersonID: "owner-a"}
	digest := func() string {
		b, err := json.Marshal(initialResult(c, d, nil))
		if err != nil || strings.Contains(string(b), "owner-a") {
			t.Fatalf("result leaked identity: %v", err)
		}
		var saved map[string]any
		if err := json.Unmarshal(b, &saved); err != nil {
			t.Fatal(err)
		}
		got, _ := saved["decision_digest"].(string)
		return got
	}
	original := digest()
	d.AskedPersonID = "owner-b"
	if original == "" || original == digest() {
		t.Fatal("changing only the asked person must change the decision binding")
	}
	d.AskedPersonID = ""
	if digest() == "" || digest() == original {
		t.Fatal("the absence of an asked person must also be bound")
	}
}

func TestRoutedResultsBindTheAnswererAndKeepBothIdentitiesPrivate(t *testing.T) {
	d := decisions.Decision{Settlement: decisions.Settlement{ResolvedVia: "routed", ResolvedBy: "person"}, Source: "human", AskedPersonID: "original-party", AnsweredPersonID: "actual-party", Answer: "yes"}
	r := initialResult(format.Case{}, d, nil)
	b, err := json.Marshal(r)
	if err != nil || strings.Contains(string(b), "party") || !strings.Contains(string(b), `"resolved_via":"routed"`) {
		t.Fatalf("unexpected result: %s %v", b, err)
	}
	d.AnsweredPersonID = "other-party"
	if r.DecisionDigest == DecisionDigest(d) {
		t.Error("decision binding missed changed answerer")
	}
	local := d
	local.AnsweredPersonID = ""
	local.ResolvedVia = "local"
	d.AnsweredPersonID = ""
	if DecisionDigest(local) == DecisionDigest(d) {
		t.Error("decision binding missed changed route")
	}
}
