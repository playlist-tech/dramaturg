package metronome_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func TestAskedSinceFiltersCohortPreservesPrePilotContextSkipsPrePilotCodeHostAndWorksWithPending(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "S1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "S2", Type: "workstream_plan_gate_set", At: ts("2026-04-10T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme",
				"gate":       map[string]any{"approval": "human_from_tier", "human_from_tier": 1},
			}),
		},
		{
			Seq: 3, ID: "S3", Type: "item_added", At: ts("2026-04-10T08:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_OLD",
				"ref":   "https://github.com/acme/service/issues/1",
				"title": "Pre-pilot item", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 4, ID: "S4", Type: "flag_raised", At: ts("2026-04-10T08:59:59.999999999Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_PRE", "subject": map[string]any{"kind": "item", "id": "I_OLD"},
				"ask": "answer", "question": "Pre-pilot question?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 5, ID: "S5", Type: "flag_resolved", At: ts("2026-04-10T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_PRE", "answer": "Decided after pilot start, asked before", "resolution": "answered",
			}),
		},
		{
			Seq: 6, ID: "S6", Type: "item_added", At: ts("2026-04-10T08:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_PILOT",
				"ref":   "https://github.com/acme/service/issues/2",
				"title": "Pilot item created before pilot start", "intent": "Keep pre-pilot item and history.",
				"owner": "pat@example.com", "predicted_tier": 2,
			}),
		},
		{
			Seq: 7, ID: "S7", Type: "plan_proposed", At: ts("2026-04-10T08:40:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_PILOT",
				"slices":  []map[string]any{{"title": "Wide pre-pilot slice", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 8, ID: "S8", Type: "plan_declined", At: ts("2026-04-10T08:45:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_PILOT", "revision": 7, "reason": "PRE_PILOT_SEND_BACK_HISTORY",
			}),
		},
		{
			Seq: 9, ID: "S9", Type: "plan_proposed", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I_PILOT",
				"approver": "pat@example.com",
				"slices":   []map[string]any{{"title": "Split pilot slice", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 10, ID: "S10", Type: "plan_approved", At: ts("2026-04-10T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_PILOT", "revision": 9, "confirmed_tier": 2, "slice_ids": []string{"I_PILOT.1"},
			}),
		},
		{
			Seq: 11, ID: "S11", Type: "deploy_revert", At: ts("2026-04-10T09:20:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_PILOT"}),
		},
		{
			Seq: 12, ID: "S12", Type: "flag_raised", At: ts("2026-04-10T09:25:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_OPEN_PILOT", "subject": map[string]any{"kind": "item", "id": "I_PILOT"},
				"ask": "decide", "question": "Open pilot question?", "owner": "pat@example.com",
			}),
		},
	}

	var requestedPaths []string
	client := &http.Client{
		Transport: recordedTransport(func(r *http.Request) (*http.Response, error) {
			requestedPaths = append(requestedPaths, r.URL.Path)
			switch r.URL.Path {
			case "/repos/acme/service/pulls/2":
				return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
			case "/repos/acme/service/issues/2/comments":
				return jsonResponse(t, http.StatusOK, []map[string]any{
					{"id": 10, "body": "PILOT_ISSUE_COMMENT", "created_at": "2026-04-10T08:50:00Z", "updated_at": "2026-04-10T08:50:00Z"},
				}), nil
			default:
				return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
			}
		}),
	}

	dir := t.TempDir()
	casesDir := filepath.Join(dir, "cases")
	decPath := filepath.Join(dir, "decisions.json")
	sum, err := metronome.ExportEvents(events, metronome.Options{
		Workstream: "acme",
		AskedSince: "2026-04-10T11:00:00+02:00",
		CodeHost: metronome.CodeHostOptions{
			Enabled:      true,
			BaseURL:      "https://codehost.example.com",
			Token:        "tok",
			AllowedRepos: []string{"acme/service"},
			Client:       client,
		},
	}, casesDir, decPath)
	if err != nil {
		t.Fatalf("ExportEvents with AskedSince failed: %v", err)
	}
	if sum.CasesWritten != 1 || sum.DecisionsWritten != 1 {
		t.Fatalf("expected exactly 1 in-pilot resolved case, got %+v", sum)
	}
	for _, p := range requestedPaths {
		if strings.HasSuffix(p, "/1") || strings.Contains(p, "/issues/1/") || strings.Contains(p, "/pulls/1") {
			t.Fatalf("pre-pilot issue #1 triggered unexpected code-host lookup %q", p)
		}
	}

	c, err := format.ReadCaseFile(filepath.Join(casesDir, "plan-I_PILOT-seq-9.case.json"))
	if err != nil {
		t.Fatalf("expected plan-I_PILOT-seq-9.case.json: %v", err)
	}
	roles := evidenceByID(c)
	if !strings.Contains(roles[metronome.EvidenceItem].Summary, "Pilot item created before pilot start") {
		t.Fatalf("missing pre-pilot item context:\n%s", roles[metronome.EvidenceItem].Summary)
	}
	if !strings.Contains(roles[metronome.EvidenceHistory].Summary, "PRE_PILOT_SEND_BACK_HISTORY") {
		t.Fatalf("missing pre-pilot send-back history:\n%s", roles[metronome.EvidenceHistory].Summary)
	}
	if !strings.Contains(roles[metronome.EvidenceCodeHost].Summary, "PILOT_ISSUE_COMMENT") {
		t.Fatalf("missing code-host comment on in-pilot case:\n%s", roles[metronome.EvidenceCodeHost].Summary)
	}

	decRaw, err := os.ReadFile(decPath)
	if err != nil {
		t.Fatal(err)
	}
	decSet, err := decisions.Parse(decRaw)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := decSet.Lookup(c)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Outcome != "reverted" {
		t.Fatalf("expected post-decision revert outcome preserved, got %q", dec.Outcome)
	}

	emptyDir := t.TempDir()
	emptySum, err := metronome.ExportEvents(events, metronome.Options{
		Workstream: "acme",
		AskedSince: "2026-04-10T12:00:00Z",
	}, filepath.Join(emptyDir, "cases"), filepath.Join(emptyDir, "decisions.json"))
	if err != nil || emptySum.CasesWritten != 0 || emptySum.DecisionsWritten != 0 {
		t.Fatalf("expected empty valid cohort when AskedSince is after all resolved asks: sum=%+v err=%v", emptySum, err)
	}

	withOldOpen := append(append([]metronome.Event{}, events...), metronome.Event{
		Seq: 13, ID: "S13", Type: "flag_raised", At: ts("2026-04-10T08:15:00Z"),
		Data: mustRawJSON(t, map[string]any{
			"flag_id": "F_OLD_OPEN", "subject": map[string]any{"kind": "item", "id": "I_OLD"},
			"ask": "answer", "question": "Still open from before pilot", "owner": "pat@example.com",
		}),
	})
	requestedPaths = nil
	pendingDir := t.TempDir()
	pendingSum, err := metronome.ExportPendingEvents(withOldOpen, metronome.PendingOptions{
		Options: metronome.Options{
			Workstream: "acme",
			AskedSince: "2026-04-10T09:00:00Z",
			CodeHost: metronome.CodeHostOptions{
				Enabled:      true,
				BaseURL:      "https://codehost.example.com",
				Token:        "tok",
				AllowedRepos: []string{"acme/service"},
				Client:       client,
			},
		},
		AsOf: "2026-04-10T09:30:00Z",
	}, filepath.Join(pendingDir, "cases"), filepath.Join(pendingDir, "pending.json"))
	if err != nil {
		t.Fatalf("ExportPendingEvents with AskedSince failed: %v", err)
	}
	if pendingSum.CasesWritten != 1 {
		t.Fatalf("expected only F_OPEN_PILOT in pending cohort, got %+v", pendingSum)
	}
	for _, p := range requestedPaths {
		if strings.Contains(p, "/issues/1/") || strings.Contains(p, "/pulls/1") {
			t.Fatalf("pre-pilot open ask triggered unexpected code-host lookup %q", p)
		}
	}

	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		Options: metronome.Options{AskedSince: "2026-04-10T10:00:00Z"},
		AsOf:    "2026-04-10T09:30:00Z",
	}, filepath.Join(t.TempDir(), "cases"), ""); err == nil {
		t.Fatal("expected AskedSince > explicit AsOf to fail")
	}
}
