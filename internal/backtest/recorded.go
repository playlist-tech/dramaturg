package backtest

import (
	"context"

	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

type recordedInput struct {
	Advice     format.Advice
	RunID      string
	AssessedAt string
	Failure    string
}

func (it *item) attach(candidates []Recorded, matchAskedPerson bool) recordedInput {
	if it.result.Status == StatusFailed || it.decision.Source != "human" {
		return recordedInput{}
	}
	var shown *Recorded
	reassigned := false
	for i, candidate := range candidates {
		if !candidate.AssessedAt.Before(it.decision.DecidedAt) {
			continue
		}
		reassigned = reassigned || shown != nil && candidate.Recipient != shown.Recipient
		if shown == nil || candidate.AssessedAt.After(shown.AssessedAt) {
			shown = &candidates[i]
		}
	}
	switch {
	case len(candidates) == 0:
		it.result.Status, it.result.Failure = StatusFailed, record.OutcomeNoAdvice
	case shown == nil:
		it.result.Status, it.result.Failure = StatusFailed, FailureAdviceAfterDecision
	case reassigned:
		it.result.Status, it.result.Failure = StatusFailed, FailureRecipientChanged
	case matchAskedPerson && !attachment.MatchesRecipient(it.snapshot.Scope, it.decision.AskedPersonID, shown.Recipient):
		it.result.Status, it.result.Failure = StatusFailed, FailureRecipientUnverified
	case shown.Failure != "":
		it.result.Status, it.result.Failure = StatusFailed, shown.Failure
	case !decides(it.snapshot, shown.Advice):
		it.result.Status, it.result.Failure = StatusFailed, record.OutcomeInvalidAdvice
	}
	if it.result.Status == StatusFailed {
		return recordedInput{Failure: it.result.Failure}
	}
	it.recorded = shown
	it.result.PlaybookIDs, it.result.PlaybookDigest = shown.PlaybookIDs, shown.PlaybookDigest
	it.result.AdviceLead = it.decision.DecidedAt.Sub(shown.AssessedAt).String()
	return recordedInput{Advice: shown.Advice, RunID: shown.RunID, AssessedAt: shown.AssessedAt.UTC().Format("2006-01-02T15:04:05.999999999Z")}
}

func decides(c format.Case, advice format.Advice) bool {
	c.Evidence, advice.EvidenceIDs = nil, nil
	return format.ValidateAdviceForCase(c, advice) == nil
}

func (it item) invoke(cfg Config) Invoke {
	if it.recorded == nil {
		return cfg.Invoke
	}
	return func(ctx context.Context, c format.Case, judge bool) (format.Advice, record.Run) {
		if judge {
			return cfg.Invoke(ctx, c, true)
		}
		return it.recorded.Advice, record.Run{RunID: it.recorded.RunID, AdviceValid: true}
	}
}
