package backtest

import (
	"context"
	"errors"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func TestNonHumanAndMissingDecisionsDoNotInvokeRunner(t *testing.T) {
	for _, tt := range []struct {
		source string
		err    error
		status string
	}{
		{"automatic", nil, StatusNotScored},
		{"", decisions.ErrNotFound, StatusNotScored},
		{"", errors.New("mismatch"), StatusFailed},
	} {
		c := format.Case{ID: "case-a"}
		d := decisions.Decision{Source: tt.source, Outcome: "unknown"}
		r := initialResult(c, d, tt.err)
		r.score(context.Background(), c, d, nil)
		if r.Status != tt.status || r.Agreed != nil || r.HumanWait != "" || r.RunID != "" || r.Source != tt.source {
			t.Errorf("unexpected result: %+v", r)
		}
	}
}

func TestJudgmentIsSeparateAndNeverUpgradesFailureToDisagreement(t *testing.T) {
	for _, tt := range []struct {
		first, second, status, failure string
		calls                          int
	}{
		{"abstain", "", StatusAbstained, "", 1},
		{"recommend", "abstain", StatusNotScored, "", 2},
		{"recommend", "timeout", StatusFailed, "timeout", 2},
		{"recommend", "disagree", StatusJudged, "", 2},
	} {
		t.Run(tt.status, func(t *testing.T) {
			c := format.Case{ID: "q", Scope: "team", DecisionKind: "question", Context: "other facts"}
			d := decisions.Decision{Source: "human", Answer: "Use a week", Outcome: "reverted", HumanWait: "0s"}
			r := initialResult(c, d, nil)
			n := 0
			r.score(context.Background(), c, d, func(_ context.Context, input format.Case, judge bool) (format.Advice, record.Run) {
				n++
				if !judge {
					if n != 1 || input.ID != c.ID || input.Context != c.Context {
						t.Fatal("initial case changed")
					}
					return format.Advice{Verdict: tt.first, RecommendedAnswer: "One day"}, record.Run{AdviceValid: true, RunID: "assessment", DurationMS: 5}
				}
				if n != 2 || input.Scope != "" || input.Context != "" || input.Evidence[1].Summary != d.Answer || input.Evidence[0].Summary != "One day" {
					t.Fatal("invalid comparison input")
				}
				run := record.Run{RunID: "judgment", DurationMS: 5, AdviceValid: true}
				if tt.second == "timeout" {
					run.Outcome = record.OutcomeTimeout
					run.AdviceValid = false
				}
				if tt.second == "abstain" {
					return format.Advice{Verdict: "abstain"}, run
				}
				return format.Advice{Verdict: "recommend", RecommendedOption: tt.second}, run
			})
			if r.Status != tt.status || r.Failure != tt.failure || n != tt.calls || r.DurationMS != int64(5*n) || r.RunID != "assessment" || r.HumanWait != "0s" || (n == 2) != (r.JudgeRunID == "judgment") {
				t.Errorf("unexpected result: %+v", r)
			}
			if (r.Agreed != nil) != (tt.status == StatusJudged) || r.Agreed != nil && *r.Agreed {
				t.Errorf("unexpected agreement: %+v", r)
			}
		})
	}
}
