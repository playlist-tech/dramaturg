package metronome_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
)

func TestPlanClaimsMeasureTheFirstExecutionPickupFromProposalAndApproval(t *testing.T) {
	l := askedPlanAndQuestion(t)
	l.add("plan_approved", "2026-05-01T09:05:00Z", map[string]any{"item_id": "I1", "slice_ids": []string{"I1.1"}})
	l.add("slice_claimed", "2026-05-01T09:05:10Z", map[string]any{"slice_id": "I9.1", "run_id": "R1"})
	l.add("slice_claimed", "2026-05-01T09:05:30Z", map[string]any{"slice_id": "I1.1", "run_id": "R2"})
	l.add("slice_claimed", "2026-05-01T09:08:00Z", map[string]any{"slice_id": "I1.1", "run_id": "R3"})

	dir := t.TempDir()
	summary, err := metronome.ExportEvents(l.events, metronome.Options{}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var output struct {
		Claims struct {
			Human struct {
				Approved int
				Claimed  int
				Proposal struct {
					Median float64 `json:"median_seconds"`
				} `json:"proposal_to_claim"`
				Approval struct {
					Median float64 `json:"median_seconds"`
				} `json:"approval_to_claim"`
			}
		} `json:"plan_claims"`
	}
	data := mustRawJSON(t, summary)
	if err := json.Unmarshal(data, &output); err != nil {
		t.Fatal(err)
	}
	h := output.Claims.Human
	if h.Approved != 1 || h.Claimed != 1 || h.Proposal.Median != 210 || h.Approval.Median != 30 {
		t.Fatalf("want one pickup 210s after proposal and 30s after approval, got %s", data)
	}
}

func exportClaimSummary(t *testing.T, l *eventLog, opts metronome.Options) (*metronome.PlanClaimSummary, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := metronome.ExportEvents(l.events, opts, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}
	return s.PlanClaims, dir
}

func TestPlanClaimsStayWithTheApprovedSlicesAndCountOnceAcrossReplans(t *testing.T) {
	l := askedPlanAndQuestion(t)
	l.add("plan_approved", "2026-05-01T09:04:00Z", map[string]any{"item_id": "I1", "slice_ids": []string{"I1.1"}})
	l.add("pr_adopted", "2026-05-01T09:04:10Z", map[string]any{"item_id": "I1", "workstream": "acme", "slice_id": "I1.2"})
	l.add("slice_claimed", "2026-05-01T09:04:30Z", map[string]any{"slice_id": "I1.2", "run_id": "R1"})
	l.add("plan_sent_back", "2026-05-01T09:05:00Z", map[string]any{"item_id": "I1"})
	l.add("plan_proposed", "2026-05-01T09:06:00Z", map[string]any{
		"item_id": "I1", "slices": []map[string]any{{"title": "Read"}, {"title": "Write"}},
	})
	l.add("plan_approved", "2026-05-01T09:08:00Z", map[string]any{"item_id": "I1", "slice_ids": []string{"I1.1", "I1.2"}})
	l.add("slice_claimed", "2026-05-01T09:08:00.25Z", map[string]any{"slice_id": "I1.2", "run_id": "R2"})
	l.add("slice_claimed", "2026-05-01T09:09:00Z", map[string]any{"slice_id": "I1.1", "run_id": "R3"})
	s, _ := exportClaimSummary(t, l, metronome.Options{})
	h := s.Human
	if h.Approved != 2 || h.NoClaimObserved != 1 || h.Claimed != 1 || h.ApprovalToClaim.MedianSeconds != 0.25 || h.ProposalToClaim.P90Seconds != 120.25 {
		t.Fatalf("only the second revision had a pickup, got %+v", h)
	}
}

func TestPlanClaimsKeepLaterEventsOutOfCasesAndDecisions(t *testing.T) {
	l := askedPlanAndQuestion(t)
	l.add("plan_approved", "2026-05-01T09:05:00Z", map[string]any{"item_id": "I1", "slice_ids": []string{"I1.1"}})
	opts := metronome.Options{Redact: true, Key: bytes.Repeat([]byte{1}, 32)}
	before, first := exportClaimSummary(t, l, opts)
	if before.Human.NoClaimObserved != 1 || before.Human.ApprovalToClaim != nil || before.Human.ProposalToClaim != nil {
		t.Fatalf("no claim must not contribute a duration, got %+v", before)
	}
	l.add("slice_claimed", "2026-05-01T09:05:00.000Z", map[string]any{"slice_id": "I1.1", "run_id": "R1"})
	after, second := exportClaimSummary(t, l, opts)
	if after.Human.Claimed != 1 || after.Human.ApprovalToClaim.MedianSeconds != 0 {
		t.Fatalf("same-time claim must contribute a measured zero, got %+v", after)
	}
	assertSameDirBytes(t, "cases", readDirTreeBytes(t, filepath.Join(first, "cases")), readDirTreeBytes(t, filepath.Join(second, "cases")))
	read := func(dir string) []byte {
		body, err := os.ReadFile(filepath.Join(dir, "decisions.json"))
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	if !bytes.Equal(read(first), read(second)) {
		t.Fatal("a later claim changed decisions")
	}
}

func TestPlanClaimsSeparateAutomaticApprovalsAndFilterOnTheDecision(t *testing.T) {
	l := askedPlanAndQuestion(t)
	l.add("plan_approved", "2026-05-01T09:04:00Z", map[string]any{"item_id": "I1", "slice_ids": []string{"I1.1"}})
	l.add("slice_claimed", "2026-05-01T09:04:30Z", map[string]any{"slice_id": "I1.1", "run_id": "R1"})
	l.add("item_added", "2026-05-01T09:05:00Z", map[string]any{"item_id": "I2", "workstream": "acme", "title": "Set the limit"})
	l.add("plan_proposed", "2026-05-01T09:05:15Z", map[string]any{"item_id": "I2", "slices": []map[string]any{{"title": "Validate"}}})
	l.add("plan_approved", "2026-05-01T09:05:20Z", map[string]any{"item_id": "I2", "slice_ids": []string{"I2.1"}})
	l.add("plan_auto_approved", "2026-05-01T09:05:21Z", map[string]any{"item_id": "I2"})
	l.add("slice_claimed", "2026-05-01T09:07:00Z", map[string]any{"slice_id": "I2.1", "run_id": "R2"})
	s, _ := exportClaimSummary(t, l, metronome.Options{})
	if s.Human.Claimed != 1 || s.Human.ApprovalToClaim.MedianSeconds != 30 || s.Automatic.Claimed != 1 || s.Automatic.ApprovalToClaim.MedianSeconds != 100 {
		t.Fatalf("expected distinct claim times, got %s", mustRawJSON(t, s))
	}
	s, _ = exportClaimSummary(t, l, metronome.Options{Workstream: "acme", AskedSince: "2026-05-01T09:05:15Z", DecidedSince: "2026-05-01T09:05:20Z"})
	if s.Human.Approved != 0 || s.Automatic.Approved != 1 || s.Automatic.ProposalToClaim.MedianSeconds != 105 {
		t.Fatalf("unexpected filtered claims %s", mustRawJSON(t, s))
	}
	for _, opts := range []metronome.Options{{Workstream: "elsewhere"}, {AskedSince: "2026-05-01T09:05:16Z"}, {DecidedSince: "2026-05-01T09:05:21Z"}} {
		if s, _ := exportClaimSummary(t, l, opts); s != nil {
			t.Fatalf("no approvals in cohort, got %s", mustRawJSON(t, s))
		}
	}
	dir := t.TempDir()
	pending, err := metronome.ExportPendingEvents(l.events, metronome.PendingOptions{}, filepath.Join(dir, "cases"), filepath.Join(dir, "pending.json"))
	if err != nil || pending.PlanClaims != nil {
		t.Fatalf("unexpected pending summary %+v, err %v", pending, err)
	}
}

func TestPlanClaimsKeepUnknownTimingOutOfMeasuredWaits(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []string
	}{
		{"no link", nil}, {"wrong item", []string{"I2.1"}}, {"partial proposal", []string{"I1.1", "I1.2"}}, {"clock reversal", []string{"I1.1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := askedPlanAndQuestion(t)
			l.add("plan_approved", "2026-05-01T09:05:00Z", map[string]any{"item_id": "I1", "slice_ids": tc.ids})
			l.add("slice_claimed", "2026-05-01T09:04:59Z", map[string]any{"slice_id": "I1.1", "run_id": "R1"})
			l.add("slice_claimed", "2026-05-01T09:08:00Z", map[string]any{"slice_id": "I1.1", "run_id": "R2"})
			s, _ := exportClaimSummary(t, l, metronome.Options{})
			if s.Human != (metronome.PlanClaimCounts{Approved: 1, Unknown: 1}) {
				t.Fatalf("expected unknown without retry substitution, got %s", mustRawJSON(t, s))
			}
		})
	}
}

func TestPlanClaimsStopAtAmendmentEvenWhenAnOriginalSliceRemains(t *testing.T) {
	l := askedPlanAndQuestion(t)
	l.add("plan_approved", "2026-05-01T09:05:00Z", map[string]any{"item_id": "I1", "slice_ids": []string{"I1.1"}})
	l.add("amend_proposed", "2026-05-01T09:05:10Z", map[string]any{"item_id": "I1", "slices": []map[string]any{{"title": "Add tests"}}})
	l.add("amend_approved", "2026-05-01T09:05:20Z", map[string]any{"item_id": "I1", "slice_ids": []string{"I1.1", "I1.2"}})
	l.add("slice_claimed", "2026-05-01T09:07:30Z", map[string]any{"slice_id": "I1.1", "run_id": "R1"})
	s, _ := exportClaimSummary(t, l, metronome.Options{})
	if s.Human != (metronome.PlanClaimCounts{Approved: 1, NoClaimObserved: 1}) {
		t.Fatalf("only one unclaimed plan should count, got %s", mustRawJSON(t, s))
	}
}

func TestPlanClaimsMedianAndNearestRankP90AreMeasuredPerPlan(t *testing.T) {
	l := &eventLog{t: t}
	l.add("workstream_created", "2026-05-01T09:00:00Z", map[string]any{"workstream": "acme"})
	for i := 1; i <= 10; i++ {
		id := fmt.Sprintf("I%d", i)
		at := ts("2026-05-01T09:00:00Z").Add(time.Duration(i) * time.Minute)
		l.add("item_added", at.Format(time.RFC3339), map[string]any{"item_id": id, "workstream": "acme", "title": "Validate"})
		l.add("plan_proposed", at.Add(time.Second).Format(time.RFC3339), map[string]any{"item_id": id, "slices": []map[string]any{{"title": "Check input"}}})
		l.add("plan_approved", at.Add(5*time.Second).Format(time.RFC3339), map[string]any{"item_id": id, "slice_ids": []string{id + ".1"}})
		l.add("slice_claimed", at.Add(time.Duration(16-i)*time.Second).Format(time.RFC3339), map[string]any{"slice_id": id + ".1", "run_id": "run-" + id})
	}
	s, _ := exportClaimSummary(t, l, metronome.Options{})
	h := s.Human
	if h.Claimed != 10 || h.ApprovalToClaim.MedianSeconds != 5.5 || h.ApprovalToClaim.P90Seconds != 9 || h.ProposalToClaim.MedianSeconds != 9.5 || h.ProposalToClaim.P90Seconds != 13 {
		t.Fatalf("unexpected distribution %s", mustRawJSON(t, h))
	}
}
