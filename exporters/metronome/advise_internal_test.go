package metronome

import (
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
)

func TestFormatAdvisorReplyBindsPreparedAskCaseAndToken(t *testing.T) {
	choices := []AdvisorChoice{{ID: "approve", Label: "Approve"}, {ID: "send-back", Label: "Send back"}}
	planAsk := AdvisorAsk{
		FlagID:      "F9",
		Token:       "v1.plan-token",
		Delivery:    1,
		Kind:        "decide",
		Subject:     AdvisorSubject{Kind: "item", ID: "I4"},
		ItemID:      "I4",
		Question:    "Approve plan for I4?",
		Choices:     &choices,
		Owner:       "o_cb4d11d56e9e3ecf10f2e3e3",
		RaisedSeq:   45,
		RaisedAt:    "2026-11-26T09:00:00Z",
		ProposalSeq: 44,
		ProposalAt:  "2026-11-26T09:00:00Z",
		Context: []AdvisorPart{
			{ID: "item", Label: "Item", Data: []byte(`{"id":"I4","title":"item 4","status":"planning","tier":2}`)},
			{ID: "proposal", Label: "Proposed plan", Data: []byte(`[{"title":"Slice 1","repo":"acme/app","criteria":[]}]`)},
		},
	}
	amendAsk := AdvisorAsk{
		FlagID:      "F11",
		Token:       "v1.amend-token",
		Delivery:    1,
		Kind:        "decide",
		Subject:     AdvisorSubject{Kind: "item", ID: "I5"},
		ItemID:      "I5",
		Question:    "Approve amendment for I5?",
		Choices:     &choices,
		Owner:       "o_cb4d11d56e9e3ecf10f2e3e3",
		RaisedSeq:   56,
		RaisedAt:    "2026-11-26T09:00:00Z",
		ProposalSeq: 55,
		ProposalAt:  "2026-11-26T09:00:00Z",
		Context: []AdvisorPart{
			{ID: "item", Label: "Item", Data: []byte(`{"id":"I5","title":"item 5","status":"executing","tier":2}`)},
			{ID: "amendment", Label: "Proposed amendment", Data: []byte(`{"affected":[1],"patch":[{"title":"Slice 2","repo":"acme/app","criteria":[]}]}`)},
		},
	}
	batch := AdvisorBatch{
		SchemaVersion: AdvisorBatchSchemaV1,
		Workstream:    "default",
		Advisor:       "advice",
		AsOf:          "2026-11-26T09:00:00Z",
		AsOfSeq:       56,
		Limits: AdvisorReplyLimits{
			MaxReplyBytes:       defaultMaxReplyBytes,
			MaxReasonRunes:      defaultMaxReasonRunes,
			MaxAnswerRunes:      defaultMaxAnswerRunes,
			MaxMissingFacts:     defaultMaxMissingFacts,
			MaxMissingFactRunes: defaultMaxMissingFactRunes,
			MaxIntegrityBytes:   defaultMaxIntegrityBytes,
		},
		Asks: []AdvisorAsk{planAsk, amendAsk},
	}

	origCase, eligible, _, err := BuildAdvisorCase(batch, planAsk)
	if err != nil || !eligible {
		t.Fatalf("BuildAdvisorCase: eligible=%v err=%v", eligible, err)
	}
	advice := format.Advice{
		SchemaVersion:     format.SchemaVersionV1,
		ID:                "confidential sentence from untrusted model",
		CaseID:            origCase.ID,
		CaseRevision:      origCase.Revision,
		Verdict:           "recommend",
		RecommendedOption: "approve",
		Reason:            "Ready.",
		Confidence:        "high",
	}
	rawAtt, err := attachment.Encode(origCase, origCase, advice, planAsk.Owner, "run-123", time.Date(2026, 11, 26, 9, 1, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	att, err := attachment.Parse(rawAtt)
	if err != nil {
		t.Fatal(err)
	}

	validPrep := preparedAsk{index: 0, batch: batch, ask: planAsk, token: planAsk.Token, orig: origCase}
	reply, err := formatAdvisorReply(validPrep, playbook.Book{}, att)
	if err != nil {
		t.Fatalf("formatAdvisorReply valid: %v", err)
	}
	if strings.Contains(reply.Integrity, advice.ID) {
		t.Fatalf("raw advice.ID exposed in integrity: %s", reply.Integrity)
	}

	changedToken := validPrep
	changedToken.ask.Token = "v1.other-token"
	if _, err := formatAdvisorReply(changedToken, playbook.Book{}, att); err == nil {
		t.Fatal("expected formatAdvisorReply to reject mutated token")
	}

	changedQuestion := validPrep
	changedQuestion.ask.Question = "Updated question?"
	changedQuestion.ask.Token = "v1.updated-token"
	changedQuestion.token = "v1.updated-token"
	if _, err := formatAdvisorReply(changedQuestion, playbook.Book{}, att); err == nil {
		t.Fatal("expected formatAdvisorReply to reject changed ask question against original attachment")
	}

	otherAsk := validPrep
	otherAsk.ask = amendAsk
	otherAsk.token = amendAsk.Token
	if _, err := formatAdvisorReply(otherAsk, playbook.Book{}, att); err == nil {
		t.Fatal("expected formatAdvisorReply to reject cross-ask substitution with same owner")
	}
}

func TestAdvisorTimeReservesShutdownAndOutputOnce(t *testing.T) {
	for _, tc := range []struct {
		total, run, shutdown time.Duration
	}{
		{0, 0, 0},
		{time.Second, 450 * time.Millisecond, 450 * time.Millisecond},
		{10 * time.Second, 5 * time.Second, 4 * time.Second},
		{2 * time.Minute, 114 * time.Second, 4 * time.Second},
	} {
		run, shutdown := advisorBudget(tc.total)
		if run != tc.run || shutdown != tc.shutdown {
			t.Errorf("total %v: run %v, shutdown %v, want %v and %v", tc.total, run, shutdown, tc.run, tc.shutdown)
		}
	}
}
