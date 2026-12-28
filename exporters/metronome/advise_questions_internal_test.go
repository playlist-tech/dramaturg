package metronome

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/format"
)

var questionLimits = AdvisorReplyLimits{
	MaxReplyBytes: defaultMaxReplyBytes, MaxMissingFacts: 2, MaxMissingFactRunes: 20,
	MaxQuestions: 2, MaxQuestionRunes: 20, MaxQuestionKeyRunes: 8,
}

func TestOwnerQuestionsKeepToTheBatchLimits(t *testing.T) {
	asked := []format.OwnerQuestion{
		{Owner: "owner-name-too-long", Question: "Dropped with its owner?"},
		{Owner: "team-a", Question: "A question that runs well past the limit?", BlockerKey: "blocker-key-too-long"},
		{Owner: " team-b\t", Question: " Short?\r\n", BlockerKey: "cutover"},
		{Owner: "team-c", Question: "Past the count?"},
	}

	got, err := advisorQuestions(asked, questionLimits)

	if err != nil {
		t.Fatal(err)
	}
	want := []AdvisorQuestion{
		{Owner: "team-a", Question: "A question that r..."},
		{Owner: "team-b", Question: "Short?", Blocker: "cutover"},
	}
	if len(got) != len(want) {
		t.Fatalf("questions = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("question %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestAnOwnerQuestionThatIsBlankAfterCleaningIsLeftOut(t *testing.T) {
	for name, q := range map[string]format.OwnerQuestion{
		"blank owner":    {Owner: " \t ", Question: "Who?"},
		"blank question": {Owner: "team-a", Question: " \n "},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := advisorQuestions([]format.OwnerQuestion{q}, questionLimits)

			if err != nil || len(got) != 0 {
				t.Fatalf("questions = %+v, error %v", got, err)
			}
		})
	}
}

func TestAnOwnerQuestionWithARunCredentialOrControlCharacterFailsTheReply(t *testing.T) {
	credential := "mrt_run1_" + strings.Repeat("a", 43)
	for name, q := range map[string]format.OwnerQuestion{
		"credential in question": {Owner: "team-a", Question: "Is " + credential + " still valid?"},
		"credential in owner":    {Owner: credential, Question: "Who?"},
		"credential in blocker":  {Owner: "team-a", Question: "Who?", BlockerKey: credential},
		"control in question":    {Owner: "team-a", Question: "Bell\a?"},
		"control in owner":       {Owner: "team\x00a", Question: "Who?"},
		"control in blocker":     {Owner: "team-a", Question: "Who?", BlockerKey: "cut\x1bover"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := advisorQuestions([]format.OwnerQuestion{q}, questionLimits)

			if err == nil || len(got) != 0 {
				t.Fatalf("questions = %+v, error %v", got, err)
			}
		})
	}
}

func TestMissingFactsKeepToTheBatchLimits(t *testing.T) {
	got := advisorMissingFacts([]string{"a fact that runs past the limit", "second", "third"}, questionLimits)

	if len(got) != 2 || got[0] != "a fact that runs..." || got[1] != "second" {
		t.Fatalf("missing facts = %q", got)
	}
	if advisorMissingFacts(nil, questionLimits) != nil {
		t.Fatal("no facts must give no list")
	}
}

func TestNegativeQuestionLimitsAreRefused(t *testing.T) {
	for _, lim := range []AdvisorReplyLimits{{MaxQuestions: -1}, {MaxQuestionRunes: -1}, {MaxQuestionKeyRunes: -1}} {
		if _, err := normalizeAdvisorLimits(lim); err == nil {
			t.Errorf("limits %+v were accepted", lim)
		}
	}
}

func TestAnOversizeReplyDropsQuestionsBeforeMissingFactsAndKeepsTheRecommendation(t *testing.T) {
	replies := []AdvisorReply{{
		FlagID: "F1", Token: "v1.token", Choice: "approve", Reason: "Ready.",
		MissingFacts: []string{strings.Repeat("f", 40)},
		Questions:    []AdvisorQuestion{{Owner: "team-a", Question: strings.Repeat("q", 80)}},
	}}
	size := func(mutate func(*AdvisorReply)) int {
		copied := []AdvisorReply{replies[0]}
		mutate(&copied[0])
		encoded, err := encodeAdvisorEnvelope(copied, defaultMaxReplyBytes)
		if err != nil {
			t.Fatal(err)
		}
		return len(encoded)
	}
	whole := size(func(*AdvisorReply) {})
	withoutQuestions := size(func(r *AdvisorReply) { r.Questions = nil })
	bare := size(func(r *AdvisorReply) { r.Questions, r.MissingFacts = nil, nil })

	for name, tt := range map[string]struct {
		limit        int
		facts, asked int
		tooLarge     bool
	}{
		"fits whole":             {limit: whole, facts: 1, asked: 1},
		"one byte short":         {limit: whole - 1, facts: 1},
		"fits without questions": {limit: withoutQuestions, facts: 1},
		"fits bare":              {limit: withoutQuestions - 1},
		"bare exactly":           {limit: bare},
		"never fits":             {limit: bare - 1, tooLarge: true},
	} {
		t.Run(name, func(t *testing.T) {
			limits := questionLimits
			limits.MaxReplyBytes = tt.limit

			encoded, err := encodeAdvisorEnvelopeWithinLimit(replies, limits)

			if tt.tooLarge {
				if !errors.Is(err, errAdvisorReplyTooLarge) || encoded != nil {
					t.Fatalf("error %v, %d bytes", err, len(encoded))
				}
				return
			}
			if err != nil || len(encoded) > tt.limit {
				t.Fatalf("error %v, %d bytes for a limit of %d", err, len(encoded), tt.limit)
			}
			var out struct {
				Recommendations []AdvisorReply `json:"recommendations"`
			}
			if err := json.Unmarshal(encoded, &out); err != nil {
				t.Fatal(err)
			}
			got := out.Recommendations[0]
			if got.Choice != "approve" || got.Reason != "Ready." || len(got.MissingFacts) != tt.facts || len(got.Questions) != tt.asked {
				t.Errorf("reply = %+v, want %d facts and %d questions", got, tt.facts, tt.asked)
			}
		})
	}
	if len(replies[0].Questions) != 1 || len(replies[0].MissingFacts) != 1 {
		t.Error("trimming changed the caller's replies")
	}
}

func TestAnOversizeReplyForAnOlderHostIsRefusedWhole(t *testing.T) {
	replies := []AdvisorReply{{FlagID: "F1", Token: "v1.token", Abstain: true, Reason: "Unknown.", MissingFacts: []string{strings.Repeat("f", 40)}}}
	whole, err := encodeAdvisorEnvelope(replies, defaultMaxReplyBytes)
	if err != nil {
		t.Fatal(err)
	}

	encoded, err := encodeAdvisorEnvelopeWithinLimit(replies, AdvisorReplyLimits{MaxReplyBytes: len(whole) - 1})

	if !errors.Is(err, errAdvisorReplyTooLarge) || encoded != nil {
		t.Fatalf("error %v, %d bytes", err, len(encoded))
	}
}
