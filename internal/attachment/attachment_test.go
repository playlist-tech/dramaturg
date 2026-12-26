package attachment

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
)

var completed = time.Date(2026, 4, 1, 12, 30, 1, 123, time.FixedZone("example", 3600))

func example(t *testing.T, name string) (format.Case, format.Advice) {
	t.Helper()
	base := filepath.Join("..", "..", "examples", name)
	c, err := format.ReadCaseFile(base + ".case.json")
	if err != nil {
		t.Fatal(err)
	}
	advice, err := format.ReadAdviceFile(base + ".advice.json")
	if err != nil {
		t.Fatal(err)
	}
	return c, advice
}

func TestRetriesHaveOneTargetAndDistinctRunIDs(t *testing.T) {
	for _, name := range []string{"fixed-option-plan", "free-text-question", "missing-evidence-abstain"} {
		t.Run(name, func(t *testing.T) {
			c, advice := example(t, name)
			var previous Attachment
			for _, id := range []string{"run-1", "run-2"} {
				data, err := Encode(c, c, advice, "recipient-key", id, completed)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(data, []byte("recipient-key")) {
					t.Fatal("raw key in attachment")
				}
				a, err := Parse(data)
				if err != nil {
					t.Fatal(err)
				}
				if err := a.CheckCurrent(c, playbook.Book{}, "recipient-key"); err != nil {
					t.Fatal(err)
				}
				if a.RunID != id || a.AssessedAt != "2026-04-01T11:30:01.000000123Z" || a.Advice.ID != advice.ID || a.Advice.Verdict != advice.Verdict {
					t.Fatal("lost assessment identity or verdict")
				}
				if previous.RunID != "" && (a.RecipientDigest != previous.RecipientDigest || a.InputDigest != previous.InputDigest) {
					t.Fatal("retry changed target")
				}
				previous = a
			}
		})
	}
}

func TestRejectsDriftWithinARevision(t *testing.T) {
	c, advice := example(t, "fixed-option-plan")
	data, err := Encode(c, c, advice, "one", "run-1", completed)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*format.Case){
		"scope":    func(c *format.Case) { c.Scope += "2" },
		"kind":     func(c *format.Case) { c.DecisionKind += "2" },
		"id":       func(c *format.Case) { c.ID += "2" },
		"revision": func(c *format.Case) { c.Revision += "2" },
		"question": func(c *format.Case) { c.Question += "2" },
		"evidence": func(c *format.Case) { c.Evidence[0].Summary += "2" },
		"label":    func(c *format.Case) { c.Options[0].Label += "2" },
		"rule":     func(c *format.Case) { c.Playbook[0].Rule += "2" },
	} {
		changed, _ := example(t, "fixed-option-plan")
		change(&changed)
		if a.CheckCase(changed) == nil {
			t.Errorf("accepted changed %s", name)
		}
	}
	if a.CheckCurrent(c, playbook.Book{}, "two") == nil {
		t.Error("accepted reassignment")
	}
	a.Advice.EvidenceIDs = []string{"missing"}
	if a.CheckCase(c) == nil {
		t.Error("accepted missing evidence")
	}
	a.Advice = advice
	a.Advice.RecommendedOption = "unknown"
	if a.CheckCase(c) == nil {
		t.Error("accepted unknown option")
	}
}

func TestRejectsInvalidAttachments(t *testing.T) {
	c, advice := example(t, "fixed-option-plan")
	data, err := Encode(c, c, advice, "one", "run-1", completed)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{`"v1"`, `"v2"`}, {`"scope":`, `"scope":"extra","scope":`},
		{`"advice":{`, `"advice":{"unexpected":true,`},
		{`"id":"adv-acme-export-101-r3",`, ""},
		{`"recommend"`, `"approve"`}, {"sha256:", "sha1:"},
		{"Z\"", "+00:00\""}, {`"playbook_digest"`, `"unknown"`},
	} {
		if _, err := Parse([]byte(strings.Replace(string(data), pair[0], pair[1], 1))); err == nil {
			t.Errorf("accepted substitution %q", pair)
		}
	}
	if _, err := Encode(c, c, advice, "one", "run-1", completed.AddDate(-1, 0, 0)); err == nil {
		t.Error("accepted pre-ask assessment")
	}
	path := filepath.Join(t.TempDir(), "huge.attachment.json")
	if err := os.WriteFile(path, append(data, bytes.Repeat([]byte(" "), format.MaxDocumentBytes)...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil {
		t.Error("accepted oversized attachment")
	}
}

func TestBindingCannotPairTwoDifferentQuestions(t *testing.T) {
	c, advice := example(t, "fixed-option-plan")
	other := c
	other.Question = "A different question"
	other.Playbook = append(other.Playbook, format.PlaybookEntry{ID: "extra", Scope: c.Scope, Rule: "Additional guidance"})
	if _, err := Encode(c, other, advice, "one", "run-1", completed); err == nil {
		t.Fatal("bound to a question the runner never saw")
	}
}
