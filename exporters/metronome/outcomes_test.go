package metronome_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/delegation"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
	"github.com/playlist-tech/dramaturg/internal/report"
)

func outcomesCohortFixture(t *testing.T) []metronome.Event {
	t.Helper()
	l := &eventLog{t: t}
	l.add("workstream_created", "2026-05-01T07:00:00Z", map[string]any{"workstream": "acme"})

	l.add("item_added", "2026-05-01T07:30:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_LATE", "title": "Late reopen outside window", "owner": planOwner, "predicted_tier": 2,
	})
	l.add("plan_proposed", "2026-05-01T07:45:00Z", map[string]any{
		"item_id": "I_LATE", "run_id": "RL1", "approver": planOwner,
		"slices": []map[string]any{{"title": "Slice L1", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-01T08:00:00Z", map[string]any{
		"item_id": "I_LATE", "revision": 3, "confirmed_tier": 2, "slice_ids": []string{"I_LATE.1"},
	})
	l.add("item_done", "2026-05-01T08:30:00Z", map[string]any{"item_id": "I_LATE"})

	l.add("flag_raised", "2026-05-01T09:00:00Z", map[string]any{
		"flag_id": "F_WS", "subject": map[string]any{"kind": "workstream", "id": "acme"},
		"ask": "answer", "question": "Freeze non-urgent deploys?", "owner": planOwner,
	})
	l.add("flag_resolved", "2026-05-01T09:30:00Z", map[string]any{
		"flag_id": "F_WS", "owner": planOwner, "answer": "Not today.", "resolution": "answered",
	})

	l.add("item_added", "2026-05-01T09:40:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_CLEAN", "title": "Clean mature feature", "owner": planOwner, "predicted_tier": 1,
	})
	l.add("plan_proposed", "2026-05-01T09:45:00Z", map[string]any{
		"item_id": "I_CLEAN", "run_id": "RC1", "approver": planOwner,
		"slices": []map[string]any{{"title": "Clean slice", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-01T10:00:00Z", map[string]any{
		"item_id": "I_CLEAN", "revision": 9, "confirmed_tier": 1, "slice_ids": []string{"I_CLEAN.1"},
	})
	l.add("plan_auto_approved", "2026-05-01T10:00:00Z", map[string]any{"item_id": "I_CLEAN", "notice_id": "N_CLEAN"})
	l.add("item_done", "2026-05-01T12:00:00Z", map[string]any{"item_id": "I_CLEAN"})

	l.add("item_added", "2026-05-01T10:30:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_WITHDRAWN", "title": "Withdrawn second plan", "owner": planOwner, "predicted_tier": 2,
	})
	l.add("plan_proposed", "2026-05-01T10:40:00Z", map[string]any{
		"item_id": "I_WITHDRAWN", "run_id": "RW1", "approver": planOwner,
		"slices": []map[string]any{{"title": "First attempt", "repo": "acme/service"}},
	})
	l.add("plan_declined", "2026-05-01T11:00:00Z", map[string]any{
		"item_id": "I_WITHDRAWN", "revision": 14, "reason": "Split first attempt.",
	})
	l.add("plan_proposed", "2026-05-01T11:05:00Z", map[string]any{
		"item_id": "I_WITHDRAWN", "run_id": "RW2", "approver": planOwner,
		"slices": []map[string]any{{"title": "Second attempt", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-01T11:10:00Z", map[string]any{
		"item_id": "I_WITHDRAWN", "revision": 16, "confirmed_tier": 2, "slice_ids": []string{"I_WITHDRAWN.1"},
	})
	l.add("plan_sent_back", "2026-05-01T14:00:00Z", map[string]any{
		"item_id": "I_WITHDRAWN", "reason": "Premise changed.",
	})

	l.add("item_added", "2026-05-02T08:30:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_REVERT", "title": "Reopened then reverted", "owner": planOwner, "predicted_tier": 2,
	})
	l.add("plan_proposed", "2026-05-02T08:45:00Z", map[string]any{
		"item_id": "I_REVERT", "run_id": "RR1", "approver": planOwner,
		"slices": []map[string]any{{"title": "Deployable slice", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-02T09:00:00Z", map[string]any{
		"item_id": "I_REVERT", "revision": 20, "confirmed_tier": 2, "slice_ids": []string{"I_REVERT.1"},
	})
	l.add("pr_opened", "2026-05-02T09:30:00Z", map[string]any{
		"slice_id": "I_REVERT.1", "repo": "acme/service", "number": 41, "head_sha": "abcdef1",
	})
	l.add("pr_reopened", "2026-05-02T10:00:00Z", map[string]any{"pr": "acme/service#41"})
	l.add("flag_raised", "2026-05-02T10:50:00Z", map[string]any{
		"flag_id": "F_REV", "subject": map[string]any{"kind": "item", "id": "I_REVERT"},
		"ask": "decide", "question": "Revert broken deploy?", "owner": planOwner,
	})
	l.add("flag_resolved", "2026-05-02T11:00:00Z", map[string]any{
		"flag_id": "F_REV", "owner": planOwner, "answer": "Revert immediately.", "resolution": "answered",
	})
	l.add("deploy_revert", "2026-05-02T11:05:00Z", map[string]any{
		"item_id": "I_REVERT", "flag_id": "F_REV",
	})
	l.add("item_done", "2026-05-02T11:20:00Z", map[string]any{"item_id": "I_REVERT"})

	l.add("item_added", "2026-05-02T11:30:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_FIX", "title": "Fix-forward item", "owner": planOwner, "predicted_tier": 2,
	})
	l.add("plan_proposed", "2026-05-02T11:40:00Z", map[string]any{
		"item_id": "I_FIX", "run_id": "RF1", "approver": planOwner,
		"slices": []map[string]any{{"title": "Fix slice", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-02T11:50:00Z", map[string]any{
		"item_id": "I_FIX", "revision": 29, "confirmed_tier": 2, "slice_ids": []string{"I_FIX.1"},
	})
	l.add("flag_raised", "2026-05-02T12:10:00Z", map[string]any{
		"flag_id": "F_DFF", "subject": map[string]any{"kind": "item", "id": "I_FIX"},
		"ask": "decide", "question": "Fix forward deploy?", "owner": planOwner,
	})
	l.add("flag_resolved", "2026-05-02T12:20:00Z", map[string]any{
		"flag_id": "F_DFF", "owner": planOwner, "answer": "Fix forward.", "resolution": "answered",
	})
	l.add("deploy_fix_forward", "2026-05-02T12:25:00Z", map[string]any{
		"item_id": "I_FIX", "flag_id": "F_DFF",
	})
	l.add("flag_raised", "2026-05-02T13:10:00Z", map[string]any{
		"flag_id": "F_RFF", "subject": map[string]any{"kind": "item", "id": "I_FIX"},
		"ask": "decide", "question": "Fix forward release?", "owner": planOwner,
	})
	l.add("flag_resolved", "2026-05-02T13:20:00Z", map[string]any{
		"flag_id": "F_RFF", "owner": planOwner, "answer": "Fix forward release.", "resolution": "answered",
	})
	l.add("release_fix_forward", "2026-05-02T13:25:00Z", map[string]any{
		"item_id": "I_FIX", "flag_id": "F_RFF",
	})
	l.add("release_done", "2026-05-02T14:00:00Z", map[string]any{"item_id": "I_FIX"})

	l.add("pr_reopened", "2026-05-03T09:00:00Z", map[string]any{"slice_id": "I_LATE.1"})

	l.add("item_added", "2026-05-05T05:30:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_PENDING", "title": "Still inside 24h window", "owner": planOwner, "predicted_tier": 2,
	})
	l.add("plan_proposed", "2026-05-05T05:45:00Z", map[string]any{
		"item_id": "I_PENDING", "run_id": "RP1", "approver": planOwner,
		"slices": []map[string]any{{"title": "Recent slice", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-05T06:00:00Z", map[string]any{
		"item_id": "I_PENDING", "revision": 40, "confirmed_tier": 2, "slice_ids": []string{"I_PENDING.1"},
	})
	l.add("item_done", "2026-05-05T12:00:00Z", map[string]any{"item_id": "I_PENDING"})
	return l.events
}

func TestOutcomesExportClassifiesSignalsHorizonsAndUnlinkedDecisionsAndJoinsReport(t *testing.T) {
	events := outcomesCohortFixture(t)

	for name, redact := range map[string]bool{"plain": false, "redacted": true} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			casesDir := filepath.Join(root, "cases")
			decisionsPath := filepath.Join(root, "decisions.json")
			outcomesPath := filepath.Join(root, "out", "outcomes.json")

			summary, err := metronome.ExportEvents(events, metronome.Options{
				Redact:          redact,
				Key:             []byte("stable-outcomes-key"),
				OutcomesPath:    outcomesPath,
				OutcomesHorizon: "24h",
			}, casesDir, decisionsPath)
			if err != nil {
				t.Fatal(err)
			}

			wantSummary := metronome.OutcomesSummary{
				ObservedThrough: "2026-05-05T12:00:00Z",
				Horizon:         "24h",
				Written:         9,
				Signals:         7,
				Unlinked:        1,
				Unsettled:       1,
			}
			if summary.Outcomes == nil || *summary.Outcomes != wantSummary {
				t.Fatalf("outcomes summary = %+v, want %+v", summary.Outcomes, wantSummary)
			}

			info, err := os.Stat(outcomesPath)
			if err != nil {
				t.Fatal(err)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Errorf("outcomes file permissions = %04o, want 0600", perm)
			}

			rawOutcomes, err := os.ReadFile(outcomesPath)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(rawOutcomes), planOwner) {
				t.Fatalf("outcomes.json leaked person identifier:\n%s", rawOutcomes)
			}
			if redact {
				for _, rawID := range []string{"acme", "I_CLEAN", "I_REVERT", "I_FIX", "F_REV", "F_DFF", "F_RFF"} {
					if strings.Contains(string(rawOutcomes), rawID) {
						t.Fatalf("redacted outcomes.json leaked %q:\n%s", rawID, rawOutcomes)
					}
				}
			} else {
				var doc struct {
					Decisions []struct {
						CaseID       string `json:"case_id"`
						CaseRevision string `json:"case_revision"`
						Signals      []struct {
							Kind       string `json:"kind"`
							ObservedAt string `json:"observed_at"`
						} `json:"signals"`
					} `json:"decisions"`
				}
				if err := json.Unmarshal(rawOutcomes, &doc); err != nil {
					t.Fatal(err)
				}
				byRev := map[string]int{}
				for _, d := range doc.Decisions {
					byRev[d.CaseID+"@"+d.CaseRevision] = len(d.Signals)
				}
				if _, present := byRev["ask-F_WS@seq-6"]; present {
					t.Errorf("workstream-subject ask should be omitted as unlinked, got %v", byRev)
				}
				if _, present := byRev["plan-I_WITHDRAWN@seq-14"]; present {
					t.Errorf("unfinished zero-signal decline on I_WITHDRAWN should be omitted as unsettled, got %v", byRev)
				}
				if byRev["plan-I_WITHDRAWN@seq-16"] != 1 {
					t.Errorf("plan_sent_back should attach to last approved plan: %v", byRev)
				}
				if byRev["plan-I_REVERT@seq-20"] != 2 || byRev["ask-F_REV@seq-24"] != 0 {
					t.Errorf("pr_reopened {pr} and deploy_revert should attach to prior item plan while excluding F_REV: %v", byRev)
				}
				if byRev["plan-I_FIX@seq-29"] != 2 || byRev["ask-F_DFF@seq-31"] != 1 || byRev["ask-F_RFF@seq-34"] != 0 {
					t.Errorf("fix_forward signal exclusions mismatch: %v", byRev)
				}
				if byRev["plan-I_LATE@seq-3"] != 1 {
					t.Errorf("expected post-horizon signal recorded on settled plan-I_LATE@seq-3, got %v", byRev)
				}
			}

			resultsDir := filepath.Join(root, "results")
			if _, err := backtest.Run(context.Background(), backtest.Config{
				CasesDir:      casesDir,
				DecisionsFile: decisionsPath,
				OutDir:        resultsDir,
				Invoke: func(_ context.Context, c format.Case, judge bool) (format.Advice, record.Run) {
					if judge {
						return format.Advice{
							SchemaVersion: format.SchemaVersionV1, ID: "adv-judge", CaseID: c.ID, CaseRevision: c.Revision,
							Verdict: format.VerdictRecommend, RecommendedOption: "agree", Reason: "Matches.", Confidence: "high",
						}, record.Run{RunID: "run-judge", AdviceValid: true}
					}
					adv := format.Advice{
						SchemaVersion: format.SchemaVersionV1, ID: "adv-" + c.ID, CaseID: c.ID, CaseRevision: c.Revision,
						Verdict: format.VerdictRecommend, Confidence: "high", Reason: "Proceed.",
					}
					if len(c.Options) > 0 {
						adv.RecommendedOption = "approve"
					} else {
						adv.RecommendedAnswer = "Proceed."
					}
					return adv, record.Run{RunID: "run-" + c.ID, AdviceValid: true}
				},
			}); err != nil {
				t.Fatal(err)
			}

			results, err := report.ReadResults(resultsDir)
			if err != nil {
				t.Fatal(err)
			}
			outcomes, err := report.ReadOutcomes(outcomesPath)
			if err != nil {
				t.Fatalf("ReadOutcomes failed: %v", err)
			}
			followUp, err := outcomes.Summarize(results)
			if err != nil {
				t.Fatalf("Summarize failed: %v", err)
			}
			wantAll := report.OutcomeCounts{Decisions: 11, Adverse: 4, Clean: 4, Pending: 1, Unknown: 2}
			if followUp.OutsideCohort != 0 || followUp.All != wantAll {
				t.Fatalf("OutsideCohort=%d All=%+v, want 0 and %+v", followUp.OutsideCohort, followUp.All, wantAll)
			}
		})
	}
}

func TestOutcomesExportUnlocksDelegationAndFollowsCohortFilters(t *testing.T) {
	l := &eventLog{t: t}
	l.add("workstream_created", "2026-05-01T07:00:00Z", map[string]any{"workstream": "acme"})
	l.add("workstream_created", "2026-05-01T07:01:00Z", map[string]any{"workstream": "other"})
	l.add("item_added", "2026-05-01T07:10:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_OLD", "title": "Before asked-since", "owner": planOwner,
	})
	l.add("plan_proposed", "2026-05-01T07:15:00Z", map[string]any{
		"item_id": "I_OLD", "run_id": "R0", "approver": planOwner,
		"slices": []map[string]any{{"title": "Old slice", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-01T07:20:00Z", map[string]any{
		"item_id": "I_OLD", "revision": 4, "confirmed_tier": 1, "slice_ids": []string{"I_OLD.1"},
	})
	l.add("item_added", "2026-05-01T08:01:00Z", map[string]any{
		"workstream": "acme", "item_id": "I1", "title": "Routine small change", "owner": planOwner, "predicted_tier": 1,
	})
	l.add("plan_proposed", "2026-05-01T08:02:00Z", map[string]any{
		"item_id": "I1", "run_id": "R1", "approver": planOwner,
		"slices": []map[string]any{{"title": "Routine slice", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-01T08:10:00Z", map[string]any{
		"item_id": "I1", "revision": 7, "confirmed_tier": 1, "slice_ids": []string{"I1.1"},
	})
	l.add("item_added", "2026-05-01T08:15:00Z", map[string]any{
		"workstream": "other", "item_id": "I_OTHER", "title": "Other scope", "owner": planOwner,
	})
	l.add("plan_proposed", "2026-05-01T08:16:00Z", map[string]any{
		"item_id": "I_OTHER", "run_id": "R2", "approver": planOwner,
		"slices": []map[string]any{{"title": "Other slice", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-01T08:20:00Z", map[string]any{
		"item_id": "I_OTHER", "revision": 10, "confirmed_tier": 1, "slice_ids": []string{"I_OTHER.1"},
	})
	l.add("item_done", "2026-05-03T09:00:00Z", map[string]any{"item_id": "I1"})

	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	decisionsPath := filepath.Join(root, "decisions.json")
	outcomesPath := filepath.Join(root, "outcomes.json")

	summary, err := metronome.ExportEvents(l.events, metronome.Options{
		Workstream:      "acme",
		AskedSince:      "2026-05-01T08:00:00Z",
		DecidedSince:    "2026-05-01T08:05:00Z",
		Key:             []byte("delegation-join-key"),
		OutcomesPath:    outcomesPath,
		OutcomesHorizon: "24h",
	}, casesDir, decisionsPath)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Outcomes == nil || summary.Outcomes.Written != 1 {
		t.Fatalf("filtered outcomes summary = %+v, want Written=1", summary.Outcomes)
	}

	resultsDir := filepath.Join(root, "results")
	if _, err := backtest.Run(context.Background(), backtest.Config{
		CasesDir:      casesDir,
		DecisionsFile: decisionsPath,
		OutDir:        resultsDir,
		Recorded: func(c format.Case) []backtest.Recorded {
			return []backtest.Recorded{{
				Advice: format.Advice{
					SchemaVersion: format.SchemaVersionV1, ID: "adv-recorded-1", CaseID: c.ID, CaseRevision: c.Revision,
					Verdict: format.VerdictRecommend, RecommendedOption: "approve", Reason: "Small reversible change.", Confidence: "high",
				},
				RunID:      "run-0123456789abcdef01234567",
				AssessedAt: ts("2026-05-01T08:03:00Z"),
			}}
		},
		Invoke: func(_ context.Context, c format.Case, _ bool) (format.Advice, record.Run) {
			t.Fatalf("unexpected runner invocation for %s", c.ID)
			return format.Advice{}, record.Run{}
		},
	}); err != nil {
		t.Fatal(err)
	}

	results, err := report.ReadResults(resultsDir)
	if err != nil {
		t.Fatal(err)
	}
	thresholds := delegation.Thresholds{
		MinDecisions: 1, MinProspective: 1, MinAgreementPercent: 95,
		MinMature: 1, MaxAdverse: 0, AuditSamplePercent: 20, ExpiresAfter: "720h",
	}

	withoutOutcomes, err := delegation.Assess(results, nil, thresholds)
	if err != nil {
		t.Fatal(err)
	}
	if len(withoutOutcomes.Assessments) != 1 || withoutOutcomes.Assessments[0].Finding != delegation.FindingNotEnough {
		t.Fatalf("without outcomes = %+v, want not_enough_evidence", withoutOutcomes.Assessments)
	}

	outcomes, err := report.ReadOutcomes(outcomesPath)
	if err != nil {
		t.Fatal(err)
	}
	withOutcomes, err := delegation.Assess(results, &outcomes, thresholds)
	if err != nil {
		t.Fatal(err)
	}
	if len(withOutcomes.Assessments) != 1 || withOutcomes.Assessments[0].Finding != delegation.FindingSupports || withOutcomes.Assessments[0].DraftRule == nil {
		t.Fatalf("with exported outcomes = %+v, want supports_delegation with draft rule", withOutcomes.Assessments)
	}

	plainDir := t.TempDir()
	plainSummary, err := metronome.ExportEvents(l.events, metronome.Options{}, filepath.Join(plainDir, "cases"), filepath.Join(plainDir, "decisions.json"))
	if err != nil || plainSummary.Outcomes != nil {
		t.Fatalf("unrequested outcomes summary = %+v, err = %v", plainSummary.Outcomes, err)
	}
	if encoded, _ := json.Marshal(plainSummary); strings.Contains(string(encoded), "outcomes") {
		t.Errorf("summary JSON mentions outcomes when unrequested: %s", encoded)
	}
}

func TestOutcomesExportHTTPDefaultsObservedThroughToMaxOfFetchCompletionAndLatestEvent(t *testing.T) {
	serve := func(at string) *http.Client {
		payload := []map[string]any{
			{"seq": 1, "id": "E1", "type": "workstream_created", "at": at, "data": map[string]any{"workstream": "acme"}},
			{"seq": 2, "id": "E2", "type": "item_added", "at": at, "data": map[string]any{"workstream": "acme", "item_id": "I1", "title": "Item", "owner": planOwner}},
			{"seq": 3, "id": "E3", "type": "plan_proposed", "at": at, "data": map[string]any{"item_id": "I1", "run_id": "R1", "approver": planOwner, "slices": []map[string]any{{"title": "Slice 1", "repo": "acme/service"}}}},
			{"seq": 4, "id": "E4", "type": "plan_approved", "at": at, "data": map[string]any{"item_id": "I1", "revision": 3, "confirmed_tier": 1, "slice_ids": []string{"I1.1"}}},
			{"seq": 5, "id": "E5", "type": "item_done", "at": at, "data": map[string]any{"item_id": "I1"}},
		}
		return inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("after") != "" && r.URL.Query().Get("after") != "0" {
				_, _ = w.Write([]byte("[]"))
				return
			}
			_ = json.NewEncoder(w).Encode(payload)
		})
	}

	beforeFetch := time.Now().UTC()
	dir := t.TempDir()
	outcomesPath := filepath.Join(dir, "outcomes.json")
	summary, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
		BaseURL: "https://metronome.example.com", Token: "tok", Client: serve("2025-01-10T08:05:00Z"),
		Options: metronome.Options{OutcomesPath: outcomesPath, OutcomesHorizon: "24h"},
	}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	if err != nil || summary.Outcomes == nil {
		t.Fatalf("err=%v summary=%+v", err, summary.Outcomes)
	}
	cutoff, err := format.ParseRFC3339DateTime(summary.Outcomes.ObservedThrough)
	if err != nil || cutoff.Before(beforeFetch) {
		t.Fatalf("HTTP default observed_through %q (err=%v) predates %s", summary.Outcomes.ObservedThrough, err, beforeFetch)
	}
	if _, err := report.ReadOutcomes(outcomesPath); err != nil {
		t.Fatal(err)
	}

	futureDir := t.TempDir()
	futureOutcomes := filepath.Join(futureDir, "outcomes.json")
	futureSummary, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
		BaseURL: "https://metronome.example.com", Token: "tok", Client: serve("2099-01-10T08:05:00Z"),
		Options: metronome.Options{OutcomesPath: futureOutcomes, OutcomesHorizon: "24h"},
	}, filepath.Join(futureDir, "cases"), filepath.Join(futureDir, "decisions.json"))
	if err != nil || futureSummary.Outcomes == nil || futureSummary.Outcomes.ObservedThrough != "2099-01-10T08:05:00Z" {
		t.Fatalf("future summary.Outcomes = %+v, err = %v", futureSummary.Outcomes, err)
	}
}

func TestOutcomesExportRefusesInvalidFlagsCutoffsClockSkewAndOverlappingPaths(t *testing.T) {
	events := outcomesCohortFixture(t)
	noNetwork := inMemoryClient(func(_ http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected HTTP request before option validation: %s", r.URL.String())
	})

	for name, opts := range map[string]metronome.Options{
		"missing horizon":         {OutcomesPath: "outcomes.json"},
		"zero horizon":            {OutcomesPath: "outcomes.json", OutcomesHorizon: "0s"},
		"negative horizon":        {OutcomesPath: "outcomes.json", OutcomesHorizon: "-24h"},
		"malformed horizon":       {OutcomesPath: "outcomes.json", OutcomesHorizon: "not-a-duration"},
		"horizon without path":    {OutcomesHorizon: "24h"},
		"cutoff without path":     {ObservedThrough: "2026-05-06T00:00:00Z"},
		"malformed cutoff":        {OutcomesPath: "outcomes.json", OutcomesHorizon: "24h", ObservedThrough: "not-rfc3339"},
		"cutoff before last item": {OutcomesPath: "outcomes.json", OutcomesHorizon: "24h", ObservedThrough: "2026-05-04T00:00:00Z"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			o := opts
			if o.OutcomesPath != "" {
				o.OutcomesPath = filepath.Join(dir, o.OutcomesPath)
			}
			if _, err := metronome.ExportEvents(events, o, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json")); err == nil {
				t.Fatalf("expected ExportEvents error for %s", name)
			}
			if name != "cutoff before last item" {
				if _, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
					BaseURL: "https://metronome.example.com", Token: "tok", Client: noNetwork, Options: o,
				}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json")); err == nil {
					t.Fatalf("expected ExportHTTP pre-network error for %s", name)
				}
			}
		})
	}

	t.Run("empty history without observed-through and pending refused", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := metronome.ExportEvents(nil, metronome.Options{
			OutcomesPath: filepath.Join(dir, "outcomes.json"), OutcomesHorizon: "24h",
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json")); err == nil || !strings.Contains(err.Error(), "--observed-through") {
			t.Fatalf("empty history error = %v", err)
		}
		po := metronome.PendingOptions{Options: metronome.Options{OutcomesPath: filepath.Join(dir, "outcomes.json"), OutcomesHorizon: "24h"}}
		if _, err := metronome.ExportPendingEvents(events, po, filepath.Join(dir, "cases"), ""); err == nil || !strings.Contains(err.Error(), "--pending") {
			t.Fatalf("ExportPendingEvents error = %v", err)
		}
		if _, err := metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
			BaseURL: "https://metronome.example.com", Token: "tok", Client: noNetwork, Options: po,
		}, filepath.Join(dir, "cases"), ""); err == nil || !strings.Contains(err.Error(), "--pending") {
			t.Fatalf("ExportPendingHTTP error = %v", err)
		}
	})

	t.Run("clock skew adverse signal omitted as unknown rather than clean or invalid", func(t *testing.T) {
		l := &eventLog{t: t}
		l.add("workstream_created", "2026-05-01T08:00:00Z", map[string]any{"workstream": "acme"})
		l.add("item_added", "2026-05-01T08:01:00Z", map[string]any{"workstream": "acme", "item_id": "I_SKEW", "title": "Clock skew reopen", "owner": planOwner})
		l.add("plan_proposed", "2026-05-01T08:02:00Z", map[string]any{"item_id": "I_SKEW", "run_id": "RS1", "approver": planOwner, "slices": []map[string]any{{"title": "Slice 1", "repo": "acme/service"}}})
		l.add("plan_approved", "2026-05-01T08:05:00Z", map[string]any{"item_id": "I_SKEW", "revision": 3, "confirmed_tier": 1, "slice_ids": []string{"I_SKEW.1"}})
		l.add("pr_reopened", "2026-05-01T08:04:59Z", map[string]any{"slice_id": "I_SKEW.1"})

		dir := t.TempDir()
		outcomesPath := filepath.Join(dir, "outcomes.json")
		summary, err := metronome.ExportEvents(l.events, metronome.Options{
			OutcomesPath: outcomesPath, OutcomesHorizon: "1h", ObservedThrough: "2026-05-02T00:00:00Z",
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
		if err != nil || summary.Outcomes == nil || summary.Outcomes.Written != 0 || summary.Outcomes.TimestampSkew != 1 {
			t.Fatalf("clock skew summary = %+v, err = %v", summary.Outcomes, err)
		}
		if _, err := report.ReadOutcomes(outcomesPath); err != nil {
			t.Fatal(err)
		}
	})

	for name, place := range map[string]func(dir string) metronome.Options{
		"an existing file": func(dir string) metronome.Options {
			path := filepath.Join(dir, "kept.json")
			if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			return metronome.Options{OutcomesPath: path, OutcomesHorizon: "24h"}
		},
		"an existing directory": func(dir string) metronome.Options {
			path := filepath.Join(dir, "existing-dir")
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			return metronome.Options{OutcomesPath: path, OutcomesHorizon: "24h"}
		},
		"a dangling symlink": func(dir string) metronome.Options {
			path := filepath.Join(dir, "dangling.json")
			if err := os.Symlink(filepath.Join(dir, "missing-target"), path); err != nil {
				t.Skip(err)
			}
			return metronome.Options{OutcomesPath: path, OutcomesHorizon: "24h"}
		},
		"inside the cases directory": func(dir string) metronome.Options {
			return metronome.Options{OutcomesPath: filepath.Join(dir, "cases", "outcomes.json"), OutcomesHorizon: "24h"}
		},
		"the decisions file in another letter case": func(dir string) metronome.Options {
			return metronome.Options{OutcomesPath: filepath.Join(dir, "DECISIONS.json"), OutcomesHorizon: "24h"}
		},
		"the reasons file in another letter case": func(dir string) metronome.Options {
			return metronome.Options{
				ReasonsPath:     filepath.Join(dir, "reasons.json"),
				OutcomesPath:    filepath.Join(dir, "REASONS.json"),
				OutcomesHorizon: "24h",
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			_, err := metronome.ExportEvents(events, place(dir), filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
			if err == nil || !strings.Contains(err.Error(), "outcomes output") {
				t.Fatalf("error = %v, want outcomes output refusal", err)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "cases")); !os.IsNotExist(statErr) {
				t.Errorf("cases directory was created before refusal")
			}
			if kept, readErr := os.ReadFile(filepath.Join(dir, "kept.json")); readErr == nil && string(kept) != "keep" {
				t.Errorf("existing file was modified")
			}
		})
	}
}

func TestOutcomesExportLinksHostPRReopenedAndRejectsSequenceGaps(t *testing.T) {
	for _, tc := range []struct {
		name           string
		adopted        bool
		renamed        bool
		renamePreOpen  bool
		reopenOldAlias bool
		otherRepo      bool
		settled        bool
		wantWrite      int
		wantSig        int
		wantUnset      int
	}{
		{name: "pr_opened + pr_reopened {pr}", settled: true, wantWrite: 1, wantSig: 1},
		{name: "pr_adopted + pr_reopened {pr}", adopted: true, settled: true, wantWrite: 1, wantSig: 1},
		{name: "repo_renamed + pr_reopened {pr}", renamed: true, settled: true, wantWrite: 1, wantSig: 1},
		{name: "repo_renamed + pr_reopened old repo alias", renamed: true, reopenOldAlias: true, settled: true, wantWrite: 1, wantSig: 1},
		{name: "repo_renamed before pr_opened old repo alias", renamePreOpen: true, settled: true, wantWrite: 1, wantSig: 1},
		{name: "unrelated repo same PR number unsettled", otherRepo: true, wantUnset: 1},
		{name: "unrelated repo same PR number settled", otherRepo: true, settled: true, wantWrite: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &eventLog{t: t}
			l.add("workstream_created", "2026-05-01T09:01:00Z", map[string]any{"workstream": "acme"})
			l.add("item_added", "2026-05-01T09:02:00Z", map[string]any{"workstream": "acme", "item_id": "I1", "title": "Check health", "owner": planOwner})
			l.add("plan_proposed", "2026-05-01T09:03:00Z", map[string]any{
				"item_id": "I1", "run_id": "R1", "approver": planOwner,
				"slices": []map[string]any{{"title": "Check health", "repo": "acme/demo"}},
			})
			l.add("plan_approved", "2026-05-01T09:04:00Z", map[string]any{"item_id": "I1", "revision": 3, "confirmed_tier": 2, "slice_ids": []string{"I1.1"}})
			if tc.renamePreOpen {
				l.add("repo_renamed", "2026-05-01T09:04:30Z", map[string]any{"from": "acme/demo", "to": "acme/renamed"})
			}
			if tc.adopted {
				l.add("pr_adopted", "2026-05-01T09:05:00Z", map[string]any{"workstream": "acme", "item_id": "I1", "slice_id": "I1.1", "repo": "acme/demo", "number": 17})
			} else {
				l.add("pr_opened", "2026-05-01T09:05:00Z", map[string]any{"slice_id": "I1.1", "repo": "acme/demo", "number": 17, "head_sha": "abcdef"})
			}
			prRef := "acme/demo#17"
			if tc.otherRepo {
				prRef = "other/demo#17"
			}
			if tc.renamed {
				l.add("repo_renamed", "2026-05-01T09:06:00Z", map[string]any{"from": "acme/demo", "to": "acme/renamed"})
				if !tc.reopenOldAlias {
					prRef = "acme/renamed#17"
				}
			}
			if tc.renamePreOpen {
				prRef = "acme/renamed#17"
			}
			l.add("pr_reopened", "2026-05-01T09:07:00Z", map[string]any{"pr": prRef})
			if tc.settled {
				l.add("item_done", "2026-05-01T09:08:00Z", map[string]any{"item_id": "I1"})
			}

			baseDir := t.TempDir()
			if _, err := metronome.ExportEvents(l.events, metronome.Options{Key: []byte("k")}, filepath.Join(baseDir, "cases"), filepath.Join(baseDir, "decisions.json")); err != nil {
				t.Fatal(err)
			}
			outDir := t.TempDir()
			outcomesPath := filepath.Join(outDir, "outcomes.json")
			summary, err := metronome.ExportEvents(l.events, metronome.Options{
				Key: []byte("k"), OutcomesPath: outcomesPath, OutcomesHorizon: "24h", ObservedThrough: "2026-05-07T00:00:00Z",
			}, filepath.Join(outDir, "cases"), filepath.Join(outDir, "decisions.json"))
			if err != nil {
				t.Fatal(err)
			}
			if summary.Outcomes == nil || summary.Outcomes.Written != tc.wantWrite || summary.Outcomes.Signals != tc.wantSig || summary.Outcomes.Unsettled != tc.wantUnset {
				t.Fatalf("summary.Outcomes = %+v, want Written=%d Signals=%d Unsettled=%d", summary.Outcomes, tc.wantWrite, tc.wantSig, tc.wantUnset)
			}
			baseDec, _ := os.ReadFile(filepath.Join(baseDir, "decisions.json"))
			outDec, _ := os.ReadFile(filepath.Join(outDir, "decisions.json"))
			if string(baseDec) != string(outDec) || (!tc.settled && !strings.Contains(string(outDec), `"outcome": "unknown"`)) {
				t.Fatalf("default decisions.json changed:\nbase=%s\nout=%s", baseDec, outDec)
			}
			baseCase, _ := os.ReadFile(filepath.Join(baseDir, "cases", "plan-I1-seq-3.case.json"))
			outCase, _ := os.ReadFile(filepath.Join(outDir, "cases", "plan-I1-seq-3.case.json"))
			if string(baseCase) != string(outCase) {
				t.Fatalf("case bytes differed")
			}
		})
	}

	t.Run("sequence gap refused for outcomes-out but allowed for ordinary export and out-of-order contiguous", func(t *testing.T) {
		l := &eventLog{t: t}
		l.add("workstream_created", "2026-05-01T09:01:00Z", map[string]any{"workstream": "acme"})
		l.add("item_added", "2026-05-01T09:02:00Z", map[string]any{"workstream": "acme", "item_id": "I1", "title": "Check health", "owner": planOwner})
		l.add("plan_proposed", "2026-05-01T09:03:00Z", map[string]any{
			"item_id": "I1", "run_id": "R1", "approver": planOwner,
			"slices": []map[string]any{{"title": "Check health", "repo": "acme/demo"}},
		})
		l.add("plan_approved", "2026-05-01T09:04:00Z", map[string]any{"item_id": "I1", "revision": 3, "confirmed_tier": 2, "slice_ids": []string{"I1.1"}})
		l.add("deploy_revert", "2026-05-01T09:05:00Z", map[string]any{"item_id": "I1", "flag_id": "F4"})
		l.add("item_done", "2026-05-04T00:00:00Z", map[string]any{"item_id": "I1"})

		gapped := append([]metronome.Event{}, l.events[:4]...)
		gapped = append(gapped, l.events[5])

		gapDir := t.TempDir()
		if _, err := metronome.ExportEvents(gapped, metronome.Options{
			OutcomesPath: filepath.Join(gapDir, "outcomes.json"), OutcomesHorizon: "24h",
		}, filepath.Join(gapDir, "cases"), filepath.Join(gapDir, "decisions.json")); err == nil || !strings.Contains(err.Error(), "contiguous") {
			t.Fatalf("expected contiguous sequence refusal on gapped events, got %v", err)
		}
		if entries, _ := os.ReadDir(gapDir); len(entries) != 0 {
			t.Fatalf("files written before gap refusal: %v", entries)
		}

		httpGapDir := t.TempDir()
		gapClient := inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("after") != "" && r.URL.Query().Get("after") != "0" {
				_, _ = w.Write([]byte("[]"))
				return
			}
			_ = json.NewEncoder(w).Encode(gapped)
		})
		if _, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
			BaseURL: "https://metronome.example.com", Token: "tok", Client: gapClient,
			Options: metronome.Options{OutcomesPath: filepath.Join(httpGapDir, "outcomes.json"), OutcomesHorizon: "24h"},
		}, filepath.Join(httpGapDir, "cases"), filepath.Join(httpGapDir, "decisions.json")); err == nil || !strings.Contains(err.Error(), "contiguous") {
			t.Fatalf("expected uncached HTTP gap refusal, got %v", err)
		}
		if entries, _ := os.ReadDir(httpGapDir); len(entries) != 0 {
			t.Fatalf("files written before HTTP gap refusal: %v", entries)
		}

		ordDir := t.TempDir()
		if _, err := metronome.ExportEvents(gapped, metronome.Options{}, filepath.Join(ordDir, "cases"), filepath.Join(ordDir, "decisions.json")); err != nil {
			t.Fatalf("ordinary export without --outcomes-out should allow sparse sequences: %v", err)
		}

		shuffled := []metronome.Event{l.events[2], l.events[0], l.events[5], l.events[3], l.events[1], l.events[4]}
		shufDir := t.TempDir()
		shufSum, err := metronome.ExportEvents(shuffled, metronome.Options{
			OutcomesPath: filepath.Join(shufDir, "outcomes.json"), OutcomesHorizon: "24h",
		}, filepath.Join(shufDir, "cases"), filepath.Join(shufDir, "decisions.json"))
		if err != nil || shufSum.Outcomes == nil || shufSum.Outcomes.Written != 1 || shufSum.Outcomes.Signals != 1 {
			t.Fatalf("out-of-order contiguous export: sum=%+v err=%v", shufSum.Outcomes, err)
		}
	})

	t.Run("late adverse signal on unsettled item stays unsettled and never unlocks delegation", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			signalAt    string
			bySlice     bool
			settledAt   string
			wantWritten int
			wantUnset   int
			wantFinding string
		}{
			{name: "unsettled +25h host pr_reopened stays unsettled", signalAt: "2026-05-02T10:00:00Z", wantUnset: 1, wantFinding: delegation.FindingNotEnough},
			{name: "unsettled +25h legacy slice pr_reopened stays unsettled", signalAt: "2026-05-02T10:00:00Z", bySlice: true, wantUnset: 1, wantFinding: delegation.FindingNotEnough},
			{name: "unsettled exact +24h boundary pr_reopened writes adverse", signalAt: "2026-05-02T09:00:00Z", wantWritten: 1, wantFinding: delegation.FindingNotEnough},
			{name: "settled after +25h legacy slice pr_reopened writes clean window", signalAt: "2026-05-02T10:00:00Z", bySlice: true, settledAt: "2026-05-02T12:00:00Z", wantWritten: 1, wantFinding: delegation.FindingSupports},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l := &eventLog{t: t}
				l.add("workstream_created", "2026-05-01T08:00:00Z", map[string]any{"workstream": "acme"})
				l.add("item_added", "2026-05-01T08:01:00Z", map[string]any{"workstream": "acme", "item_id": "I1", "title": "Check liveness", "owner": planOwner})
				l.add("plan_proposed", "2026-05-01T08:02:00Z", map[string]any{
					"item_id": "I1", "run_id": "R1", "approver": planOwner,
					"slices": []map[string]any{{"title": "Slice 1", "repo": "acme/demo"}},
				})
				l.add("plan_approved", "2026-05-01T09:00:00Z", map[string]any{"item_id": "I1", "revision": 3, "confirmed_tier": 2, "slice_ids": []string{"I1.1"}})
				l.add("pr_opened", "2026-05-01T09:05:00Z", map[string]any{"slice_id": "I1.1", "repo": "acme/demo", "number": 1, "head_sha": "abcd"})
				if tc.bySlice {
					l.add("pr_reopened", tc.signalAt, map[string]any{"slice_id": "I1.1"})
				} else {
					l.add("pr_reopened", tc.signalAt, map[string]any{"pr": "acme/demo#1"})
				}
				if tc.settledAt != "" {
					l.add("item_done", tc.settledAt, map[string]any{"item_id": "I1"})
				}
				l.add("workstream_created", "2026-05-03T09:00:00Z", map[string]any{"workstream": "other"})

				root := t.TempDir()
				casesDir := filepath.Join(root, "cases")
				decPath := filepath.Join(root, "decisions.json")
				outPath := filepath.Join(root, "outcomes.json")
				sum, err := metronome.ExportEvents(l.events, metronome.Options{
					Workstream: "acme", Key: []byte("late-key"), OutcomesPath: outPath, OutcomesHorizon: "24h",
				}, casesDir, decPath)
				if err != nil {
					t.Fatal(err)
				}
				if sum.Outcomes == nil || sum.Outcomes.Written != tc.wantWritten || sum.Outcomes.Unsettled != tc.wantUnset {
					t.Fatalf("sum.Outcomes = %+v, want Written=%d Unsettled=%d", sum.Outcomes, tc.wantWritten, tc.wantUnset)
				}

				resDir := filepath.Join(root, "results")
				if _, err := backtest.Run(context.Background(), backtest.Config{
					CasesDir: casesDir, DecisionsFile: decPath, OutDir: resDir,
					Recorded: func(c format.Case) []backtest.Recorded {
						return []backtest.Recorded{{
							Advice: format.Advice{
								SchemaVersion: format.SchemaVersionV1, ID: "adv-1", CaseID: c.ID, CaseRevision: c.Revision,
								Verdict: format.VerdictRecommend, RecommendedOption: "approve", Reason: "Proceed.", Confidence: "high",
							},
							RunID:      "run-0123456789abcdef01234567",
							AssessedAt: ts("2026-05-01T08:05:00Z"),
						}}
					},
					Invoke: func(_ context.Context, c format.Case, _ bool) (format.Advice, record.Run) {
						t.Fatalf("unexpected runner call for %s", c.ID)
						return format.Advice{}, record.Run{}
					},
				}); err != nil {
					t.Fatal(err)
				}
				results, err := report.ReadResults(resDir)
				if err != nil {
					t.Fatal(err)
				}
				obs, err := report.ReadOutcomes(outPath)
				if err != nil {
					t.Fatal(err)
				}
				del, err := delegation.Assess(results, &obs, delegation.Thresholds{
					MinDecisions: 1, MinProspective: 1, MinAgreementPercent: 95,
					MinMature: 1, MaxAdverse: 0, AuditSamplePercent: 20, ExpiresAfter: "720h",
				})
				if err != nil || len(del.Assessments) != 1 || del.Assessments[0].Finding != tc.wantFinding {
					t.Fatalf("delegation = %+v (err=%v), want %s", del.Assessments, err, tc.wantFinding)
				}
			})
		}
	})
}
