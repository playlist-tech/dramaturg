package backtest

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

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
