package metronome

import (
	"fmt"
	"slices"
	"time"
)

type PlanClaimSummary struct {
	Human     PlanClaimCounts `json:"human"`
	Automatic PlanClaimCounts `json:"automatic"`
}

type PlanClaimCounts struct {
	Approved        int             `json:"approved"`
	Claimed         int             `json:"claimed"`
	NoClaimObserved int             `json:"no_claim_observed"`
	Unknown         int             `json:"unknown"`
	ProposalToClaim *PlanClaimTimes `json:"proposal_to_claim,omitempty"`
	ApprovalToClaim *PlanClaimTimes `json:"approval_to_claim,omitempty"`
}

type PlanClaimTimes struct {
	MedianSeconds float64 `json:"median_seconds"`
	P90Seconds    float64 `json:"p90_seconds"`
}

type planClaim struct {
	proposed time.Time
	first    time.Time
	unknown  bool
}

func newPlanClaim(plan *pendingProposal, ids []string) *planClaim {
	c := &planClaim{proposed: plan.askedAt}
	if len(ids) == 0 || len(ids) != len(plan.slices) {
		c.unknown = true
	}
	for i, id := range ids {
		if id != fmt.Sprintf("%s.%d", plan.itemID, i+1) {
			c.unknown = true
		}
	}
	return c
}

func observePlanClaim(records []exportedRecord, it *itemState, sl *sliceState, at time.Time) {
	if it == nil || it.lastApprovedPlanIdx < 0 || it.done || sl.droppedAtSeq != 0 || sl.approvalSeq != it.approvedPlanSeq {
		return
	}
	rec := &records[it.lastApprovedPlanIdx]
	c := rec.planClaim
	if c == nil || c.unknown || !c.first.IsZero() || rec.decidedSeq != it.approvedPlanSeq || it.terminalAtSeq >= rec.decidedSeq {
		return
	}
	c.first = at
	c.unknown = at.IsZero() || at.Before(rec.decision.DecidedAt)
}

func summarizePlanClaims(records []exportedRecord) *PlanClaimSummary {
	var human, automatic claimSamples
	for _, rec := range records {
		c := rec.planClaim
		if c == nil {
			continue
		}
		group := &human
		if rec.decision.Source == "automatic" {
			group = &automatic
		}
		group.counts.Approved++
		switch {
		case c.unknown:
			group.counts.Unknown++
		case c.first.IsZero():
			group.counts.NoClaimObserved++
		default:
			group.counts.Claimed++
			group.proposals = append(group.proposals, c.first.Sub(c.proposed).Seconds())
			group.approvals = append(group.approvals, c.first.Sub(rec.decision.DecidedAt).Seconds())
		}
	}
	if human.counts.Approved+automatic.counts.Approved == 0 {
		return nil
	}
	return &PlanClaimSummary{Human: human.summary(), Automatic: automatic.summary()}
}

type claimSamples struct {
	counts               PlanClaimCounts
	proposals, approvals []float64
}

func (s claimSamples) summary() PlanClaimCounts {
	s.counts.ProposalToClaim = claimTimes(s.proposals)
	s.counts.ApprovalToClaim = claimTimes(s.approvals)
	return s.counts
}

func claimTimes(seconds []float64) *PlanClaimTimes {
	n := len(seconds)
	if n == 0 {
		return nil
	}
	slices.Sort(seconds)
	return &PlanClaimTimes{
		MedianSeconds: (seconds[(n-1)/2] + seconds[n/2]) / 2,
		P90Seconds:    seconds[n-1-n/10],
	}
}
