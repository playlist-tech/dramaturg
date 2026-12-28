package metronome_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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
				InferredSignals: 7,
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

func makeOutcomeLink(kind, source, askID string, revision, resolutionSeq int64) map[string]any {
	return map[string]any{
		"kind": kind, "source": source,
		"decision": map[string]any{"ask_id": askID, "revision": revision, "resolution_seq": resolutionSeq},
	}
}

func addTrackedPlanApproval(l *eventLog, itemID, runID, flagID, propAt, appAt, repo string, tier int, decisions []map[string]any) (int64, int64) {
	propData := map[string]any{
		"item_id": itemID, "run_id": runID, "approver": planOwner,
		"slices": []map[string]any{{"title": "Slice " + itemID, "repo": repo}},
	}
	if len(decisions) > 0 {
		propData["decisions"] = decisions
	}
	l.add("plan_proposed", propAt, propData)
	propSeq := int64(len(l.events))
	l.add("flag_raised", propAt, map[string]any{
		"flag_id": flagID, "subject": map[string]any{"kind": "item", "id": itemID},
		"ask": "approve", "question": "Approve " + itemID + "?", "owner": planOwner,
	})
	l.add("flag_resolved", appAt, map[string]any{"flag_id": flagID, "answer": "plan approved", "resolution": "closed_without_answer"})
	l.add("plan_approved", appAt, map[string]any{"item_id": itemID, "revision": propSeq, "confirmed_tier": tier, "slice_ids": []string{itemID + ".1"}})
	return propSeq, int64(len(l.events))
}

func TestOutcomesExportAttributesHostAndHandLinksAndSuppressesItemFallback(t *testing.T) {
	l := &eventLog{t: t}
	l.add("workstream_created", "2026-06-01T07:00:00Z", map[string]any{"workstream": "acme"})

	l.add("item_added", "2026-06-01T07:10:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_EARLIER", "title": "Two approvals where first rolls back", "owner": planOwner, "predicted_tier": 2,
	})
	p1Seq, a1Seq := addTrackedPlanApproval(l, "I_EARLIER", "R_E1", "F_PLAN1", "2026-06-01T07:15:00Z", "2026-06-01T07:20:00Z", "acme/service", 2,
		[]map[string]any{{"question": "Format?", "options": []string{"CSV", "JSON"}, "assumed": "CSV"}})
	l.add("plan_decided", "2026-06-01T07:25:00Z", map[string]any{
		"item_id": "I_EARLIER", "revision": p1Seq,
		"overrides":    []map[string]any{{"decision": 1, "answer": "JSON"}},
		"changes":      []map[string]any{{"decision": 1, "previous": "CSV", "answer": "JSON"}},
		"outcome_link": makeOutcomeLink("reversed", "host", "F_PLAN1", p1Seq, a1Seq),
	})
	d1Seq := int64(len(l.events))
	l.add("plan_decided", "2026-06-01T07:26:00Z", map[string]any{
		"item_id": "I_EARLIER", "revision": d1Seq,
		"overrides":    []map[string]any{{"decision": 1, "answer": "CSV"}},
		"changes":      []map[string]any{{"decision": 1, "previous": "JSON", "answer": "CSV"}},
		"outcome_link": makeOutcomeLink("reversed", "host", "F_PLAN1", d1Seq, d1Seq),
	})
	l.add("amend_proposed", "2026-06-01T07:30:00Z", map[string]any{
		"item_id": "I_EARLIER", "run_id": "R_E2", "approver": planOwner,
		"slices": []map[string]any{{"replaces": 1, "title": "Export CSV v2", "repo": "acme/service"}},
	})
	p2Seq := int64(len(l.events))
	l.add("flag_raised", "2026-06-01T07:30:01Z", map[string]any{
		"flag_id": "F_AMEND1", "subject": map[string]any{"kind": "item", "id": "I_EARLIER"}, "ask": "approve", "question": "Approve amendment?", "owner": planOwner,
	})
	l.add("flag_resolved", "2026-06-01T07:35:00Z", map[string]any{"flag_id": "F_AMEND1", "answer": "amend approved", "resolution": "closed_without_answer"})
	l.add("amend_approved", "2026-06-01T07:35:00Z", map[string]any{
		"item_id": "I_EARLIER", "revision": p2Seq, "slice_ids": []string{"I_EARLIER.1"},
		"outcome_link": makeOutcomeLink("reversed", "host", "F_PLAN1", p1Seq, a1Seq),
	})
	l.add("outcome_link_recorded", "2026-06-01T08:00:00Z", map[string]any{
		"item_id": "I_EARLIER", "by": "operator-secret", "reason": "Confidential rollback note for initial slice",
		"outcome_link": makeOutcomeLink("rolled_back", "hand", "F_PLAN1", p1Seq, a1Seq),
	})
	l.add("item_done", "2026-06-01T08:30:00Z", map[string]any{"item_id": "I_EARLIER"})

	l.add("item_added", "2026-06-01T09:00:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_SIGNOFF", "title": "Signoff linked fix-forward and revert", "owner": planOwner, "predicted_tier": 2,
	})
	psSeq, _ := addTrackedPlanApproval(l, "I_SIGNOFF", "R_S1", "F_PLAN2", "2026-06-01T09:05:00Z", "2026-06-01T09:10:00Z", "acme/service", 2, nil)
	l.add("criteria_revised", "2026-06-01T09:15:00Z", map[string]any{
		"target": map[string]any{"kind": "item", "id": "I_SIGNOFF"}, "criteria": []string{"Health check passes"},
	})
	l.add("flag_raised", "2026-06-01T09:20:00Z", map[string]any{
		"flag_id": "F_SIGN", "subject": map[string]any{"kind": "item", "id": "I_SIGNOFF"},
		"ask": "verify", "criteria_revision": 1, "question": "Sign off release?", "owner": planOwner,
	})
	fSignRaisedSeq := int64(len(l.events))
	l.add("flag_resolved", "2026-06-01T09:25:00Z", map[string]any{"flag_id": "F_SIGN", "owner": planOwner, "answer": "Signed off", "resolution": "answered"})
	fSignResolvedSeq := int64(len(l.events))
	l.add("flag_raised", "2026-06-01T09:40:00Z", map[string]any{
		"flag_id": "F_RFAIL", "subject": map[string]any{"kind": "item", "id": "I_SIGNOFF"}, "ask": "decide", "question": "Release failed; next step?", "owner": planOwner,
	})
	fRfailRaisedSeq := int64(len(l.events))
	l.add("flag_resolved", "2026-06-01T09:45:00Z", map[string]any{"flag_id": "F_RFAIL", "owner": planOwner, "answer": "fix_forward", "resolution": "answered"})
	l.add("release_fix_forward", "2026-06-01T09:46:00Z", map[string]any{
		"item_id": "I_SIGNOFF", "flag_id": "F_RFAIL", "reason": "Health check regressed",
		"outcome_link": makeOutcomeLink("fixed_forward", "host", "F_SIGN", 1, fSignResolvedSeq),
	})
	l.add("flag_raised", "2026-06-01T10:00:00Z", map[string]any{
		"flag_id": "F_DFAIL", "subject": map[string]any{"kind": "item", "id": "I_SIGNOFF"}, "ask": "decide", "question": "Deploy failed; next step?", "owner": planOwner,
	})
	fDfailRaisedSeq := int64(len(l.events))
	l.add("flag_resolved", "2026-06-01T10:05:00Z", map[string]any{"flag_id": "F_DFAIL", "owner": planOwner, "answer": "revert", "resolution": "answered"})
	l.add("deploy_revert", "2026-06-01T10:06:00Z", map[string]any{
		"item_id": "I_SIGNOFF", "flag_id": "F_DFAIL", "reason": "Revert canary",
		"outcome_link": makeOutcomeLink("reverted", "host", "F_SIGN", 1, fSignResolvedSeq),
	})
	l.add("release_done", "2026-06-01T10:30:00Z", map[string]any{"item_id": "I_SIGNOFF"})

	l.add("item_added", "2026-06-01T11:00:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_AUTO", "title": "Auto-approved plan sent back", "owner": planOwner, "predicted_tier": 1,
	})
	paSeq, aaSeq := addTrackedPlanApproval(l, "I_AUTO", "R_A1", "F_AUTO", "2026-06-01T11:05:00Z", "2026-06-01T11:05:02Z", "acme/service", 1, nil)
	l.add("flag_raised", "2026-06-01T11:05:03Z", map[string]any{
		"flag_id": "F_NOTICE", "subject": map[string]any{"kind": "item", "id": "I_AUTO"}, "ask": "verify", "question": "Auto-approved notice", "owner": planOwner,
	})
	l.add("plan_auto_approved", "2026-06-01T11:05:03Z", map[string]any{"item_id": "I_AUTO", "notice_id": "F_NOTICE"})
	l.add("plan_sent_back", "2026-06-01T12:00:00Z", map[string]any{
		"item_id": "I_AUTO", "reason": "Send auto plan back", "slice_ids": []string{"I_AUTO.1"},
		"outcome_link": makeOutcomeLink("reopened", "host", "F_AUTO", paSeq, aaSeq),
	})

	l.add("item_added", "2026-06-01T12:30:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_MIX", "title": "Inferred PR reopen plus unmatched links", "owner": planOwner, "predicted_tier": 2,
	})
	pmSeq, amSeq := addTrackedPlanApproval(l, "I_MIX", "R_M1", "F_MIX", "2026-06-01T12:35:00Z", "2026-06-01T12:40:00Z", "acme/service", 2, nil)
	l.add("pr_opened", "2026-06-01T12:50:00Z", map[string]any{"slice_id": "I_MIX.1", "repo": "acme/service", "number": 77, "head_sha": "abcdef7"})
	l.add("pr_reopened", "2026-06-01T13:00:00Z", map[string]any{"pr": "acme/service#77"})
	l.add("outcome_link_recorded", "2026-06-01T13:10:00Z", map[string]any{
		"item_id": "I_MIX", "by": "pat-recorder", "reason": "Private reason on missing ask",
		"outcome_link": makeOutcomeLink("reopened", "hand", "F_MISSING", 99, 100),
	})
	l.add("outcome_link_recorded", "2026-06-01T13:11:00Z", map[string]any{
		"item_id": "I_MIX", "by": "pat-recorder", "reason": "Private reason on wrong signoff revision",
		"outcome_link": makeOutcomeLink("reverted", "hand", "F_SIGN", 999, fSignResolvedSeq),
	})
	l.add("outcome_link_recorded", "2026-06-01T13:11:30Z", map[string]any{
		"item_id": "I_MIX", "by": "pat-recorder", "reason": "Private reason on zero resolution_seq",
		"outcome_link": makeOutcomeLink("reverted", "hand", "F_MIX", pmSeq, 0),
	})
	l.add("outcome_link_recorded", "2026-06-01T13:12:00Z", map[string]any{
		"item_id": "I_MIX", "by": "pat-recorder", "reason": "Private reason on future kind",
		"outcome_link": makeOutcomeLink("future_kind", "hand", "F_MIX", pmSeq, amSeq),
	})
	l.add("item_done", "2026-06-03T12:00:00Z", map[string]any{"item_id": "I_MIX"})

	for mode, redact := range map[string]bool{"plain": false, "redacted": true} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			casesDir := filepath.Join(root, "cases")
			decPath := filepath.Join(root, "decisions.json")
			outPath := filepath.Join(root, "outcomes.json")

			summary, err := metronome.ExportEvents(l.events, metronome.Options{
				Redact:          redact,
				Key:             []byte("outcome-links-key"),
				OutcomesPath:    outPath,
				OutcomesHorizon: "24h",
			}, casesDir, decPath)
			if err != nil {
				t.Fatal(err)
			}

			wantSummary := metronome.OutcomesSummary{
				ObservedThrough:   "2026-06-03T12:00:00Z",
				Horizon:           "24h",
				Written:           8,
				Signals:           5,
				HostLinkSignals:   3,
				HandLinkSignals:   1,
				InferredSignals:   1,
				ReversedLinks:     2,
				LinksNotExported:  4,
				LinksUnrecognized: 1,
			}
			if summary.Outcomes == nil || *summary.Outcomes != wantSummary {
				t.Fatalf("summary.Outcomes = %+v, want %+v", summary.Outcomes, wantSummary)
			}

			rawOutcomes, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatal(err)
			}
			rawSummary, err := json.Marshal(summary)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{
				planOwner,
				"operator-secret",
				"pat-recorder",
				"Confidential rollback note",
				"Private reason",
				"Health check regressed",
				"Revert canary",
			} {
				if strings.Contains(string(rawOutcomes), forbidden) {
					t.Fatalf("outcomes.json leaked %q:\n%s", forbidden, rawOutcomes)
				}
				if strings.Contains(string(rawSummary), forbidden) {
					t.Fatalf("summary leaked %q:\n%s", forbidden, rawSummary)
				}
			}

			if !redact {
				type sigRow struct {
					Kind       string `json:"kind"`
					ObservedAt string `json:"observed_at"`
				}
				var doc struct {
					Decisions []struct {
						CaseID       string   `json:"case_id"`
						CaseRevision string   `json:"case_revision"`
						Signals      []sigRow `json:"signals"`
					} `json:"decisions"`
				}
				if err := json.Unmarshal(rawOutcomes, &doc); err != nil {
					t.Fatal(err)
				}
				byKey := map[string][]sigRow{}
				for _, d := range doc.Decisions {
					byKey[d.CaseID+"@"+d.CaseRevision] = d.Signals
				}

				firstApprovalKey := "plan-I_EARLIER@seq-" + itoa64(p1Seq)
				laterAmendKey := "amend-I_EARLIER@seq-" + itoa64(p2Seq)
				if got := byKey[firstApprovalKey]; len(got) != 1 || got[0] != (sigRow{Kind: "rolled_back", ObservedAt: "2026-06-01T08:00:00Z"}) {
					t.Fatalf("%s signals = %+v, want single rolled_back", firstApprovalKey, got)
				}
				if got, ok := byKey[laterAmendKey]; !ok || len(got) != 0 {
					t.Fatalf("%s signals = %+v (present=%t), want present with 0 signals", laterAmendKey, got, ok)
				}

				signoffPlanKey := "plan-I_SIGNOFF@seq-" + itoa64(psSeq)
				signoffAskKey := "ask-F_SIGN@seq-" + itoa64(fSignRaisedSeq)
				rfailKey := "ask-F_RFAIL@seq-" + itoa64(fRfailRaisedSeq)
				dfailKey := "ask-F_DFAIL@seq-" + itoa64(fDfailRaisedSeq)
				if got, ok := byKey[signoffPlanKey]; !ok || len(got) != 0 {
					t.Fatalf("%s signals = %+v (present=%t), want 0 signals (no item fallback on linked events)", signoffPlanKey, got, ok)
				}
				if got, ok := byKey[rfailKey]; !ok || len(got) != 0 {
					t.Fatalf("%s signals = %+v (present=%t), want 0 signals", rfailKey, got, ok)
				}
				if got, ok := byKey[dfailKey]; !ok || len(got) != 0 {
					t.Fatalf("%s signals = %+v (present=%t), want 0 signals", dfailKey, got, ok)
				}
				wantSignoffSigs := []sigRow{
					{Kind: "reopened", ObservedAt: "2026-06-01T09:46:00Z"},
					{Kind: "reverted", ObservedAt: "2026-06-01T10:06:00Z"},
				}
				if got := byKey[signoffAskKey]; len(got) != 2 || got[0] != wantSignoffSigs[0] || got[1] != wantSignoffSigs[1] {
					t.Fatalf("%s signals = %+v, want %+v", signoffAskKey, got, wantSignoffSigs)
				}

				autoKey := "plan-I_AUTO@seq-" + itoa64(paSeq)
				if got := byKey[autoKey]; len(got) != 1 || got[0] != (sigRow{Kind: "reopened", ObservedAt: "2026-06-01T12:00:00Z"}) {
					t.Fatalf("%s signals = %+v, want single reopened", autoKey, got)
				}

				mixKey := "plan-I_MIX@seq-" + itoa64(pmSeq)
				if got := byKey[mixKey]; len(got) != 1 || got[0] != (sigRow{Kind: "reopened", ObservedAt: "2026-06-01T13:00:00Z"}) {
					t.Fatalf("%s signals = %+v, want single inferred reopened", mixKey, got)
				}
			}

			baseDir := t.TempDir()
			if _, err := metronome.ExportEvents(l.events, metronome.Options{
				Redact: redact,
				Key:    []byte("outcome-links-key"),
			}, filepath.Join(baseDir, "cases"), filepath.Join(baseDir, "decisions.json")); err != nil {
				t.Fatal(err)
			}
			decWith, _ := os.ReadFile(decPath)
			decWithout, _ := os.ReadFile(filepath.Join(baseDir, "decisions.json"))
			if string(decWith) != string(decWithout) {
				t.Fatalf("decisions.json differed when --outcomes-out was enabled")
			}

			if _, err := report.ReadOutcomes(outPath); err != nil {
				t.Fatalf("ReadOutcomes failed: %v", err)
			}
		})
	}
}

func TestOutcomeLinksRespectWorkstreamCohortCutoffsHorizonAndInvalidPayloads(t *testing.T) {
	link := makeOutcomeLink

	t.Run("workstream and decided-since cohort filtering do not fall back to unrelated decisions", func(t *testing.T) {
		l := &eventLog{t: t}
		l.add("workstream_created", "2026-06-01T07:00:00Z", map[string]any{"workstream": "acme"})
		l.add("workstream_created", "2026-06-01T07:01:00Z", map[string]any{"workstream": "other"})
		l.add("item_added", "2026-06-01T07:10:00Z", map[string]any{"workstream": "acme", "item_id": "I1", "title": "Pre-cutoff signoff then in-cohort ask", "owner": planOwner})
		l.add("flag_raised", "2026-06-01T07:15:00Z", map[string]any{"flag_id": "F_OLD_SIGN", "subject": map[string]any{"kind": "item", "id": "I1"}, "ask": "verify", "question": "Old signoff?", "owner": planOwner})
		l.add("flag_resolved", "2026-06-01T07:20:00Z", map[string]any{"flag_id": "F_OLD_SIGN", "owner": planOwner, "answer": "Signed off", "resolution": "answered"})
		oldSignResolvedSeq := int64(len(l.events))

		l.add("flag_raised", "2026-06-01T09:00:00Z", map[string]any{"flag_id": "F_IN_COHORT", "subject": map[string]any{"kind": "item", "id": "I1"}, "ask": "answer", "question": "In-cohort question?", "owner": planOwner})
		l.add("flag_resolved", "2026-06-01T09:05:00Z", map[string]any{"flag_id": "F_IN_COHORT", "owner": planOwner, "answer": "Proceed", "resolution": "answered"})
		l.add("deploy_fix_forward", "2026-06-01T09:10:00Z", map[string]any{"item_id": "I1", "flag_id": "F_OTHER_FAIL", "outcome_link": link("fixed_forward", "host", "F_OLD_SIGN", 0, oldSignResolvedSeq)})
		l.add("item_done", "2026-06-03T09:00:00Z", map[string]any{"item_id": "I1"})

		l.add("item_added", "2026-06-01T09:15:00Z", map[string]any{"workstream": "other", "item_id": "I2", "title": "Other workstream item", "owner": planOwner})
		otherPropSeq, otherAppSeq := addTrackedPlanApproval(l, "I2", "RO1", "F_OTHER", "2026-06-01T09:16:00Z", "2026-06-01T09:17:00Z", "acme/other", 1, nil)
		l.add("plan_sent_back", "2026-06-01T09:20:00Z", map[string]any{"item_id": "I2", "reason": "Other workstream send-back", "outcome_link": link("reopened", "host", "F_OTHER", otherPropSeq, otherAppSeq)})
		l.add("outcome_link_recorded", "2026-06-01T09:21:00Z", map[string]any{"item_id": "I2", "by": "pat", "reason": "Other workstream unmatched link", "outcome_link": link("rolled_back", "hand", "F_OTHER", 999, 999)})

		dir := t.TempDir()
		summary, err := metronome.ExportEvents(l.events, metronome.Options{
			Workstream: "acme", DecidedSince: "2026-06-01T08:30:00Z", OutcomesPath: filepath.Join(dir, "outcomes.json"), OutcomesHorizon: "24h",
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
		if err != nil {
			t.Fatal(err)
		}
		want := metronome.OutcomesSummary{ObservedThrough: "2026-06-03T09:00:00Z", Horizon: "24h", Written: 1, LinksNotExported: 1}
		if summary.Outcomes == nil || *summary.Outcomes != want {
			t.Fatalf("summary.Outcomes = %+v, want %+v", summary.Outcomes, want)
		}
	})

	t.Run("late hand link on unsettled item stays unsettled and pre-decision skew is omitted", func(t *testing.T) {
		l := &eventLog{t: t}
		l.add("workstream_created", "2026-06-01T08:00:00Z", map[string]any{"workstream": "acme"})
		l.add("item_added", "2026-06-01T08:01:00Z", map[string]any{"workstream": "acme", "item_id": "I_UNSET", "title": "Unsettled late hand link", "owner": planOwner})
		puSeq, auSeq := addTrackedPlanApproval(l, "I_UNSET", "RU1", "F_UNSET", "2026-06-01T08:02:00Z", "2026-06-01T09:00:00Z", "acme/demo", 2, nil)
		l.add("outcome_link_recorded", "2026-06-02T10:00:00Z", map[string]any{"item_id": "I_UNSET", "by": "pat", "reason": "Rolled back after 25h", "outcome_link": link("rolled_back", "hand", "F_UNSET", puSeq, auSeq)})

		l.add("item_added", "2026-06-01T10:00:00Z", map[string]any{"workstream": "acme", "item_id": "I_SKEW", "title": "Skewed hand link", "owner": planOwner})
		pskSeq, askSeq := addTrackedPlanApproval(l, "I_SKEW", "RSK1", "F_SKEW", "2026-06-01T10:01:00Z", "2026-06-01T10:05:00Z", "acme/demo", 2, nil)
		l.add("outcome_link_recorded", "2026-06-01T10:04:59Z", map[string]any{"item_id": "I_SKEW", "by": "pat", "reason": "Clock skew", "outcome_link": link("reverted", "hand", "F_SKEW", pskSeq, askSeq)})
		l.add("item_done", "2026-06-03T00:00:00Z", map[string]any{"item_id": "I_SKEW"})

		dir := t.TempDir()
		summary, err := metronome.ExportEvents(l.events, metronome.Options{
			OutcomesPath: filepath.Join(dir, "outcomes.json"), OutcomesHorizon: "24h",
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
		if err != nil {
			t.Fatal(err)
		}
		want := metronome.OutcomesSummary{ObservedThrough: "2026-06-03T00:00:00Z", Horizon: "24h", Unsettled: 1, TimestampSkew: 1}
		if summary.Outcomes == nil || *summary.Outcomes != want {
			t.Fatalf("summary.Outcomes = %+v, want %+v", summary.Outcomes, want)
		}
	})

	t.Run("malformed outcome_link payload fails closed before writing files", func(t *testing.T) {
		l := &eventLog{t: t}
		l.add("workstream_created", "2026-06-01T08:00:00Z", map[string]any{"workstream": "acme"})
		l.add("item_added", "2026-06-01T08:01:00Z", map[string]any{"workstream": "acme", "item_id": "I1", "title": "Bad link", "owner": planOwner})
		l.add("plan_sent_back", "2026-06-01T08:05:00Z", map[string]any{"item_id": "I1", "reason": "Send back", "outcome_link": "not-an-object"})
		dir := t.TempDir()
		if _, err := metronome.ExportEvents(l.events, metronome.Options{
			OutcomesPath: filepath.Join(dir, "outcomes.json"), OutcomesHorizon: "24h",
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json")); err == nil {
			t.Fatal("expected error for malformed outcome_link payload")
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("files written before malformed outcome_link error: %v", entries)
		}
	})

	t.Run("cross-item or cross-workstream link cannot attach a signal to another item decision", func(t *testing.T) {
		l := &eventLog{t: t}
		l.add("workstream_created", "2026-06-01T08:00:00Z", map[string]any{"workstream": "acme"})
		l.add("workstream_created", "2026-06-01T08:00:01Z", map[string]any{"workstream": "other"})
		l.add("item_added", "2026-06-01T08:01:00Z", map[string]any{"workstream": "acme", "item_id": "I1", "title": "Target item", "owner": planOwner})
		p1Seq, a1Seq := addTrackedPlanApproval(l, "I1", "R1", "F1", "2026-06-01T08:02:00Z", "2026-06-01T08:03:00Z", "acme/demo", 1, nil)
		l.add("item_done", "2026-06-03T08:00:00Z", map[string]any{"item_id": "I1"})

		l.add("item_added", "2026-06-01T08:10:00Z", map[string]any{"workstream": "other", "item_id": "I_OTHER", "title": "Other workstream", "owner": planOwner})
		l.add("outcome_link_recorded", "2026-06-01T09:00:00Z", map[string]any{"item_id": "I_OTHER", "by": "pat", "reason": "Cross-workstream spoof attempt", "outcome_link": link("rolled_back", "hand", "F1", p1Seq, a1Seq)})
		l.add("item_added", "2026-06-01T08:11:00Z", map[string]any{"workstream": "acme", "item_id": "I_SIBLING", "title": "Same workstream other item", "owner": planOwner})
		l.add("outcome_link_recorded", "2026-06-01T09:01:00Z", map[string]any{"item_id": "I_SIBLING", "by": "pat", "reason": "Cross-item spoof attempt", "outcome_link": link("reverted", "hand", "F1", p1Seq, a1Seq)})

		dir := t.TempDir()
		summary, err := metronome.ExportEvents(l.events, metronome.Options{
			OutcomesPath: filepath.Join(dir, "outcomes.json"), OutcomesHorizon: "24h",
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
		if err != nil {
			t.Fatal(err)
		}
		want := metronome.OutcomesSummary{ObservedThrough: "2026-06-03T08:00:00Z", Horizon: "24h", Written: 1, LinksNotExported: 2}
		if summary.Outcomes == nil || *summary.Outcomes != want {
			t.Fatalf("summary.Outcomes = %+v, want %+v", summary.Outcomes, want)
		}
	})

	t.Run("in-window reversal without adverse signal is omitted while adverse or post-horizon reversal follow horizon rules", func(t *testing.T) {
		for _, tc := range []struct {
			name            string
			amendAt         string
			rollbackAt      string
			wantWritten     int
			wantHandSig     int
			wantRevLinks    int
			wantRevDecs     int
			wantPlanPresent bool
			wantPlanFinding string
		}{
			{
				name: "in-window amend reversal at +1h omits superseded plan", amendAt: "2026-06-01T10:00:00Z",
				wantWritten: 1, wantRevLinks: 1, wantRevDecs: 1, wantPlanPresent: false, wantPlanFinding: delegation.FindingNotEnough,
			},
			{
				name: "exact +24h boundary amend reversal omits superseded plan", amendAt: "2026-06-02T09:00:00Z",
				wantWritten: 1, wantRevLinks: 1, wantRevDecs: 1, wantPlanPresent: false, wantPlanFinding: delegation.FindingNotEnough,
			},
			{
				name: "in-window amend reversal with adverse rollback writes adverse", amendAt: "2026-06-01T10:00:00Z", rollbackAt: "2026-06-01T11:00:00Z",
				wantWritten: 2, wantHandSig: 1, wantRevLinks: 1, wantRevDecs: 0, wantPlanPresent: true, wantPlanFinding: delegation.FindingNotEnough,
			},
			{
				name: "post-horizon amend reversal at +25h leaves 24h window clean", amendAt: "2026-06-02T10:00:00Z",
				wantWritten: 2, wantRevLinks: 1, wantRevDecs: 0, wantPlanPresent: true, wantPlanFinding: delegation.FindingSupports,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l := &eventLog{t: t}
				l.add("workstream_created", "2026-06-01T08:00:00Z", map[string]any{"workstream": "acme"})
				l.add("item_added", "2026-06-01T08:01:00Z", map[string]any{"workstream": "acme", "item_id": "I1", "title": "Amended plan", "owner": planOwner})
				l.add("plan_proposed", "2026-06-01T08:05:00Z", map[string]any{
					"item_id": "I1", "run_id": "R1", "approver": planOwner, "slices": []map[string]any{{"title": "V1", "repo": "acme/demo"}},
				})
				p1Seq := int64(len(l.events))
				l.add("flag_raised", "2026-06-01T08:05:01Z", map[string]any{
					"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"}, "ask": "approve", "question": "Approve V1?", "owner": planOwner,
				})
				l.add("flag_resolved", "2026-06-01T09:00:00Z", map[string]any{"flag_id": "F1", "answer": "plan approved", "resolution": "closed_without_answer"})
				l.add("plan_approved", "2026-06-01T09:00:00Z", map[string]any{"item_id": "I1", "revision": p1Seq, "confirmed_tier": 1, "slice_ids": []string{"I1.1"}})
				a1Seq := int64(len(l.events))

				l.add("amend_proposed", tc.amendAt, map[string]any{
					"item_id": "I1", "run_id": "R2", "approver": planOwner, "slices": []map[string]any{{"replaces": 1, "title": "V2", "repo": "acme/demo"}},
				})
				p2Seq := int64(len(l.events))
				l.add("flag_raised", tc.amendAt, map[string]any{
					"flag_id": "F2", "subject": map[string]any{"kind": "item", "id": "I1"}, "ask": "approve", "question": "Approve V2?", "owner": planOwner,
				})
				l.add("flag_resolved", tc.amendAt, map[string]any{"flag_id": "F2", "answer": "amend approved", "resolution": "closed_without_answer"})
				l.add("amend_approved", tc.amendAt, map[string]any{
					"item_id": "I1", "revision": p2Seq, "slice_ids": []string{"I1.1"},
					"outcome_link": link("reversed", "host", "F1", p1Seq, a1Seq),
				})
				if tc.rollbackAt != "" {
					l.add("outcome_link_recorded", tc.rollbackAt, map[string]any{
						"item_id": "I1", "by": "pat", "reason": "Rollback V1",
						"outcome_link": link("rolled_back", "hand", "F1", p1Seq, a1Seq),
					})
				}
				l.add("item_done", "2026-06-04T12:00:00Z", map[string]any{"item_id": "I1"})

				root := t.TempDir()
				casesDir, decPath, outPath := filepath.Join(root, "cases"), filepath.Join(root, "decisions.json"), filepath.Join(root, "outcomes.json")
				sum, err := metronome.ExportEvents(l.events, metronome.Options{
					Key: []byte("rev-key"), OutcomesPath: outPath, OutcomesHorizon: "24h",
				}, casesDir, decPath)
				if err != nil {
					t.Fatal(err)
				}
				wantSum := metronome.OutcomesSummary{
					ObservedThrough: "2026-06-04T12:00:00Z", Horizon: "24h",
					Written: tc.wantWritten, Signals: tc.wantHandSig, HandLinkSignals: tc.wantHandSig,
					ReversedLinks: tc.wantRevLinks, ReversedDecisions: tc.wantRevDecs,
				}
				if sum.Outcomes == nil || *sum.Outcomes != wantSum {
					t.Fatalf("sum.Outcomes = %+v, want %+v", sum.Outcomes, wantSum)
				}
				rawOut, _ := os.ReadFile(outPath)
				if strings.Contains(string(rawOut), `"case_id": "plan-I1"`) != tc.wantPlanPresent {
					t.Fatalf("plan-I1 presence mismatch in:\n%s", rawOut)
				}
				if !strings.Contains(string(rawOut), `"case_id": "amend-I1"`) {
					t.Fatalf("replacement amend-I1 should remain clean in:\n%s", rawOut)
				}

				resDir := filepath.Join(root, "results")
				if _, err := backtest.Run(context.Background(), backtest.Config{
					CasesDir: casesDir, DecisionsFile: decPath, OutDir: resDir,
					Recorded: func(c format.Case) []backtest.Recorded {
						return []backtest.Recorded{{
							Advice: format.Advice{
								SchemaVersion: format.SchemaVersionV1, ID: "adv-" + c.ID, CaseID: c.ID, CaseRevision: c.Revision,
								Verdict: format.VerdictRecommend, RecommendedOption: "approve", Reason: "Proceed.", Confidence: "high",
							},
							RunID: "run-0123456789abcdef01234567", AssessedAt: ts("2026-06-01T08:06:00Z"),
						}}
					},
					Invoke: func(_ context.Context, c format.Case, _ bool) (format.Advice, record.Run) {
						t.Fatalf("unexpected runner call for %s", c.ID)
						return format.Advice{}, record.Run{}
					},
				}); err != nil {
					t.Fatal(err)
				}
				allRes, err := report.ReadResults(resDir)
				if err != nil {
					t.Fatal(err)
				}
				var planOnly []backtest.Result
				for _, r := range allRes {
					if r.CaseID == "plan-I1" {
						planOnly = append(planOnly, r)
					}
				}
				obs, err := report.ReadOutcomes(outPath)
				if err != nil {
					t.Fatal(err)
				}
				del, err := delegation.Assess(planOnly, &obs, delegation.Thresholds{
					MinDecisions: 1, MinProspective: 1, MinAgreementPercent: 95,
					MinMature: 1, MaxAdverse: 0, AuditSamplePercent: 20, ExpiresAfter: "720h",
				})
				if err != nil || len(del.Assessments) != 1 || del.Assessments[0].Finding != tc.wantPlanFinding {
					t.Fatalf("plan-I1 delegation = %+v (err=%v), want %s", del.Assessments, err, tc.wantPlanFinding)
				}
			})
		}
	})

	t.Run("events taking early switch continue paths still record outcome links", func(t *testing.T) {
		l := &eventLog{t: t}
		l.add("workstream_created", "2026-06-01T08:00:00Z", map[string]any{"workstream": "acme"})
		l.add("item_added", "2026-06-01T08:01:00Z", map[string]any{"workstream": "acme", "item_id": "I_REV", "title": "Orphan amend_approved reversal", "owner": planOwner})
		prSeq, arSeq := addTrackedPlanApproval(l, "I_REV", "RR1", "F_REV_PLAN", "2026-06-01T08:02:00Z", "2026-06-01T09:00:00Z", "acme/demo", 1, nil)
		l.add("amend_approved", "2026-06-01T10:00:00Z", map[string]any{
			"item_id": "I_REV", "revision": 999, "outcome_link": link("reversed", "host", "F_REV_PLAN", prSeq, arSeq),
		})
		l.add("item_done", "2026-06-03T09:00:00Z", map[string]any{"item_id": "I_REV"})

		l.add("item_added", "2026-06-01T08:05:00Z", map[string]any{"workstream": "acme", "item_id": "I_SB", "title": "Blank item_id send-back link", "owner": planOwner})
		psbSeq, asbSeq := addTrackedPlanApproval(l, "I_SB", "RSB1", "F_SB_PLAN", "2026-06-01T08:06:00Z", "2026-06-01T09:05:00Z", "acme/demo", 1, nil)
		l.add("plan_sent_back", "2026-06-01T10:05:00Z", map[string]any{
			"reason": "Blank item_id with explicit link", "outcome_link": link("reopened", "host", "F_SB_PLAN", psbSeq, asbSeq),
		})
		l.add("flag_resolved", "2026-06-01T10:06:00Z", map[string]any{
			"flag_id": "F_SB_PLAN", "answer": "paired close", "resolution": "closed_without_answer",
			"outcome_link": link("rolled_back", "hand", "F_MISSING_EARLY", 1, 2),
		})

		dir := t.TempDir()
		sum, err := metronome.ExportEvents(l.events, metronome.Options{
			OutcomesPath: filepath.Join(dir, "outcomes.json"), OutcomesHorizon: "24h",
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
		if err != nil {
			t.Fatal(err)
		}
		want := metronome.OutcomesSummary{
			ObservedThrough: "2026-06-03T09:00:00Z", Horizon: "24h",
			Written: 1, Signals: 1, HostLinkSignals: 1,
			ReversedLinks: 1, ReversedDecisions: 1, LinksNotExported: 1,
		}
		if sum.Outcomes == nil || *sum.Outcomes != want {
			t.Fatalf("sum.Outcomes = %+v, want %+v", sum.Outcomes, want)
		}
	})
}

func itoa64(v int64) string {
	return strconv.FormatInt(v, 10)
}
