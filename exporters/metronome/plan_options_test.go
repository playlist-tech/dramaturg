package metronome_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func optionIDs(c format.Case) []string {
	out := make([]string, len(c.Options))
	for i, opt := range c.Options {
		out[i] = opt.ID
	}
	return out
}

func TestBacklogAuthoredPlanApprovalExportsOnlyApproveOption(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")

	events := []metronome.Event{
		{Seq: 1, ID: "E1", Type: "workstream_created", At: ts("2026-04-12T08:00:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme"})},
		{Seq: 2, ID: "E2", Type: "item_added", At: ts("2026-04-12T08:01:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_DIRECT",
			"ref":        "acme/app#1",
			"title":      "Direct backlog slices",
			"owner":      "pat@example.com",
			"slices": []map[string]any{
				{"title": "Ship CLI flag", "repo": "acme/app"},
			},
		})},
		{Seq: 3, ID: "E3", Type: "plan_started", At: ts("2026-04-12T08:02:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_DIRECT"})},
		{Seq: 4, ID: "E4", Type: "plan_proposed", At: ts("2026-04-12T08:02:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id":  "I_DIRECT",
			"source":   "backlog",
			"approver": "pat@example.com",
			"slices":   []map[string]any{{"title": "Ship CLI flag", "repo": "acme/app"}},
		})},
		{Seq: 5, ID: "E5", Type: "item_added", At: ts("2026-04-12T08:03:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_HAND_REPL",
			"ref":        "acme/app#2",
			"title":      "Backlog item replaced by hand proposal",
			"owner":      "pat@example.com",
			"slices": []map[string]any{
				{"title": "Original backlog slice", "repo": "acme/app"},
			},
		})},
		{Seq: 6, ID: "E6", Type: "plan_started", At: ts("2026-04-12T08:04:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_HAND_REPL"})},
		{Seq: 7, ID: "E7", Type: "plan_proposed", At: ts("2026-04-12T08:04:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id":  "I_HAND_REPL",
			"source":   "backlog",
			"approver": "pat@example.com",
			"slices":   []map[string]any{{"title": "Original backlog slice", "repo": "acme/app"}},
		})},
		{Seq: 8, ID: "E8", Type: "plan_proposed", At: ts("2026-04-12T08:05:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id":  "I_HAND_REPL",
			"source":   "hand",
			"approver": "pat@example.com",
			"slices": []map[string]any{
				{"title": "Replacement slice 1", "repo": "acme/app"},
				{"title": "Replacement slice 2", "repo": "acme/app"},
			},
		})},
		{Seq: 9, ID: "E9", Type: "item_added", At: ts("2026-04-12T08:06:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_MIXED_REF",
			"ref":        "acme/app#3",
			"title":      "Mixed source_ref and authored slice",
			"owner":      "pat@example.com",
			"slices": []map[string]any{
				{"title": "Child slice", "repo": "acme/app", "source_ref": "acme/app#30"},
				{"title": "Authored slice without source_ref", "repo": "acme/app"},
			},
		})},
		{Seq: 10, ID: "E10", Type: "plan_started", At: ts("2026-04-12T08:07:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_MIXED_REF"})},
		{Seq: 11, ID: "E11", Type: "plan_proposed", At: ts("2026-04-12T08:07:30Z"), Data: mustRawJSON(t, map[string]any{
			"item_id":  "I_MIXED_REF",
			"source":   "hand",
			"approver": "pat@example.com",
			"slices":   []map[string]any{{"title": "Combined slice", "repo": "acme/app"}},
		})},
		{Seq: 12, ID: "E12", Type: "item_added", At: ts("2026-04-12T08:08:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_LEGACY",
			"ref":        "acme/old-lib#4",
			"title":      "Legacy omitted-source backlog proposal",
			"started":    "In Progress",
			"owner":      "pat@example.com",
			"slices": []map[string]any{
				{"title": "Legacy slice", "repo": "acme/old-lib"},
			},
		})},
		{Seq: 13, ID: "E13", Type: "repo_renamed", At: ts("2026-04-12T08:08:30Z"), Data: mustRawJSON(t, map[string]any{"from": "acme/old-lib", "to": "acme/new-lib"})},
		{Seq: 14, ID: "req-leg/0", Type: "plan_started", Actor: "pat@example.com", At: ts("2026-04-12T08:09:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_LEGACY"})},
		{Seq: 15, ID: "req-leg/1", Type: "plan_proposed", Actor: "pat@example.com", At: ts("2026-04-12T08:09:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id":  "I_LEGACY",
			"approver": "pat@example.com",
			"slices":   []map[string]any{{"title": "Legacy slice", "repo": "acme/new-lib"}},
		})},
		{Seq: 16, ID: "E16", Type: "item_added", At: ts("2026-04-12T08:10:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_SRC_ONLY",
			"ref":        "acme/app#5",
			"title":      "Explicit source=backlog without item_added slices",
			"owner":      "pat@example.com",
		})},
		{Seq: 17, ID: "E17", Type: "plan_proposed", At: ts("2026-04-12T08:10:30Z"), Data: mustRawJSON(t, map[string]any{
			"item_id":  "I_SRC_ONLY",
			"source":   "backlog",
			"approver": "pat@example.com",
			"slices":   []map[string]any{{"title": "Backlog source slice", "repo": "acme/app"}},
		})},
		{Seq: 18, ID: "E18", Type: "plan_approved", At: ts("2026-04-12T08:15:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_DIRECT", "revision": 4, "confirmed_tier": 1, "slice_ids": []string{"I_DIRECT.1"}})},
		{Seq: 19, ID: "E19", Type: "plan_approved", At: ts("2026-04-12T08:16:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_HAND_REPL", "revision": 8, "confirmed_tier": 1, "slice_ids": []string{"I_HAND_REPL.1", "I_HAND_REPL.2"}})},
		{Seq: 20, ID: "E20", Type: "plan_approved", At: ts("2026-04-12T08:17:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_MIXED_REF", "revision": 11, "confirmed_tier": 1, "slice_ids": []string{"I_MIXED_REF.1"}})},
		{Seq: 21, ID: "E21", Type: "plan_approved", At: ts("2026-04-12T08:18:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_LEGACY", "revision": 15, "confirmed_tier": 1, "slice_ids": []string{"I_LEGACY.1"}})},
		{Seq: 22, ID: "E22", Type: "plan_approved", At: ts("2026-04-12T08:19:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_SRC_ONLY", "revision": 17, "confirmed_tier": 1, "slice_ids": []string{"I_SRC_ONLY.1"}})},
	}

	for _, redact := range []bool{false, true} {
		pendDir := t.TempDir()
		if _, err := metronome.ExportPendingEvents(events[:17], metronome.PendingOptions{
			Options: metronome.Options{Workstream: "acme", Redact: redact, Key: key},
		}, filepath.Join(pendDir, "cases"), filepath.Join(pendDir, "pending.json")); err != nil {
			t.Fatalf("redact=%v pending export failed: %v", redact, err)
		}

		resDir := t.TempDir()
		if _, err := metronome.ExportEvents(events, metronome.Options{
			Workstream: "acme", Redact: redact, Key: key,
		}, filepath.Join(resDir, "cases"), filepath.Join(resDir, "decisions.json")); err != nil {
			t.Fatalf("redact=%v resolved export failed: %v", redact, err)
		}

		pendEntries, err := os.ReadDir(filepath.Join(pendDir, "cases"))
		if err != nil {
			t.Fatal(err)
		}
		if len(pendEntries) != 5 {
			t.Fatalf("redact=%v expected 5 pending cases, got %d", redact, len(pendEntries))
		}
		for _, entry := range pendEntries {
			pendRaw, err := os.ReadFile(filepath.Join(pendDir, "cases", entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			resRaw, err := os.ReadFile(filepath.Join(resDir, "cases", entry.Name()))
			if err != nil {
				t.Fatalf("redact=%v missing matching resolved case %s: %v", redact, entry.Name(), err)
			}
			if !bytes.Equal(pendRaw, resRaw) {
				t.Fatalf("redact=%v pending and resolved case bytes differed for %s:\npending=%s\nresolved=%s", redact, entry.Name(), string(pendRaw), string(resRaw))
			}
			parsed, err := format.ParseCase(resRaw)
			if err != nil {
				t.Fatal(err)
			}
			if got := optionIDs(parsed); !reflect.DeepEqual(got, []string{"approve"}) {
				t.Fatalf("redact=%v case %s options = %v, want [approve]", redact, entry.Name(), got)
			}
			sendBackAdvice := mustRawJSON(t, map[string]any{
				"schema_version":     "v1",
				"case_id":            parsed.ID,
				"case_revision":      parsed.Revision,
				"verdict":            "recommend",
				"recommended_option": "send_back",
				"confidence":         "medium",
				"reason":             "Split the slice.",
				"evidence_ids":       []string{parsed.Evidence[0].ID},
				"missing_facts":      []string{},
			})
			if _, err := format.ParseAdviceForCase(parsed, sendBackAdvice); err == nil {
				t.Fatalf("redact=%v expected ParseAdviceForCase to reject send_back on %s", redact, entry.Name())
			}
		}
	}
}

func TestAmendStartedImportedClaimantAndUpdatedItemsKeepSendBackOption(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")

	events := []metronome.Event{
		{Seq: 1, ID: "K1", Type: "workstream_created", At: ts("2026-04-12T09:00:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme"})},
		{Seq: 2, ID: "K2", Type: "item_added", At: ts("2026-04-12T09:01:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_AMEND_BL",
			"title":      "Backlog item that later proposes an amend",
			"owner":      "pat@example.com",
			"slices":     []map[string]any{{"title": "Authored slice", "repo": "acme/app"}},
		})},
		{Seq: 3, ID: "K3", Type: "plan_proposed", At: ts("2026-04-12T09:02:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_AMEND_BL", "source": "backlog", "slices": []map[string]any{{"title": "Authored slice", "repo": "acme/app"}},
		})},
		{Seq: 4, ID: "K4", Type: "plan_approved", At: ts("2026-04-12T09:03:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_AMEND_BL", "revision": 3, "confirmed_tier": 1, "slice_ids": []string{"I_AMEND_BL.1"},
		})},
		{Seq: 5, ID: "K5", Type: "amend_proposed", At: ts("2026-04-12T09:04:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_AMEND_BL", "slices": []map[string]any{{"title": "Added amend slice", "repo": "acme/app"}},
		})},
		{Seq: 6, ID: "K6", Type: "item_added", At: ts("2026-04-12T09:05:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_STARTED",
			"title":      "Already started item with slices",
			"started":    " Active ",
			"owner":      "pat@example.com",
			"slices":     []map[string]any{{"title": "Draft slice", "repo": "acme/app"}},
		})},
		{Seq: 7, ID: "K7", Type: "plan_proposed", At: ts("2026-04-12T09:06:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_STARTED", "source": "run", "run_id": "R1", "slices": []map[string]any{{"title": "Planned slice", "repo": "acme/app"}},
		})},
		{Seq: 8, ID: "K8", Type: "item_added", At: ts("2026-04-12T09:07:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_IMPORTED",
			"title":      "Imported child slices item",
			"owner":      "pat@example.com",
			"slices": []map[string]any{
				{"title": "Child 1", "repo": "acme/app", "source_ref": "acme/app#101"},
				{"title": "Child 2", "repo": "acme/app", "source_ref": "acme/app#102"},
			},
		})},
		{Seq: 9, ID: "K9", Type: "plan_proposed", At: ts("2026-04-12T09:08:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_IMPORTED", "source": "imported", "slices": []map[string]any{
				{"title": "Child 1", "repo": "acme/app", "source_ref": "acme/app#101"},
				{"title": "Child 2", "repo": "acme/app", "source_ref": "acme/app#102"},
			},
		})},
		{Seq: 10, ID: "K10", Type: "item_added", At: ts("2026-04-12T09:09:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_CLAIMANT",
			"title":      "Run-backed claimant with source=backlog",
			"owner":      "pat@example.com",
		})},
		{Seq: 11, ID: "K11", Type: "plan_proposed", At: ts("2026-04-12T09:10:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_CLAIMANT", "source": "backlog", "run_id": "R2", "slices": []map[string]any{{"title": "Claimant slice", "repo": "acme/app"}},
		})},
		{Seq: 12, ID: "K12", Type: "item_added", At: ts("2026-04-12T09:11:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_UPD_STARTED",
			"title":      "Unstarted at add then started before plan",
			"owner":      "pat@example.com",
			"slices":     []map[string]any{{"title": "Authored slice", "repo": "acme/app"}},
		})},
		{Seq: 13, ID: "K13", Type: "item_updated", At: ts("2026-04-12T09:11:30Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_UPD_STARTED",
			"title":   "Unstarted at add then started before plan",
			"started": "In Progress",
		})},
		{Seq: 14, ID: "K14", Type: "plan_proposed", At: ts("2026-04-12T09:12:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_UPD_STARTED", "source": "run", "run_id": "R3", "slices": []map[string]any{{"title": "Planner slice", "repo": "acme/app"}},
		})},
		{Seq: 15, ID: "K15", Type: "item_added", At: ts("2026-04-12T09:13:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_UPD_IMPORTED",
			"title":      "Replaced with imported slices while ready",
			"owner":      "pat@example.com",
			"slices":     []map[string]any{{"title": "Authored slice", "repo": "acme/app"}},
		})},
		{Seq: 16, ID: "K16", Type: "item_updated", At: ts("2026-04-12T09:13:30Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_UPD_IMPORTED",
			"title":   "Replaced with imported slices while ready",
			"imported_slices": []map[string]any{
				{"title": "Imported child", "repo": "acme/app", "source_ref": "acme/app#201"},
			},
		})},
		{Seq: 17, ID: "K17", Type: "plan_proposed", At: ts("2026-04-12T09:14:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_UPD_IMPORTED", "source": "imported", "slices": []map[string]any{
				{"title": "Imported child", "repo": "acme/app", "source_ref": "acme/app#201"},
			},
		})},
		{Seq: 18, ID: "K18", Type: "item_added", At: ts("2026-04-12T09:15:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme",
			"item_id":    "I_RESTORED_BL",
			"title":      "Started at add, shelved, restored unstarted",
			"started":    "In Progress",
			"owner":      "pat@example.com",
			"slices":     []map[string]any{{"title": "Authored slice", "repo": "acme/app"}},
		})},
		{Seq: 19, ID: "K19", Type: "item_shelved", At: ts("2026-04-12T09:15:20Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_RESTORED_BL"})},
		{Seq: 20, ID: "K20", Type: "item_restored", At: ts("2026-04-12T09:15:40Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_RESTORED_BL",
			"title":   "Started at add, shelved, restored unstarted",
		})},
		{Seq: 21, ID: "K21", Type: "plan_started", At: ts("2026-04-12T09:16:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_RESTORED_BL"})},
		{Seq: 22, ID: "K22", Type: "item_updated", At: ts("2026-04-12T09:16:10Z"), Data: mustRawJSON(t, map[string]any{
			"item_id":         "I_RESTORED_BL",
			"title":           "Started at add, shelved, restored unstarted (refreshed)",
			"started":         "In Progress",
			"imported_slices": []map[string]any{},
		})},
		{Seq: 23, ID: "K23", Type: "plan_proposed", At: ts("2026-04-12T09:16:20Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_RESTORED_BL", "source": "hand", "slices": []map[string]any{{"title": "Hand replacement", "repo": "acme/app"}},
		})},
		{Seq: 24, ID: "K24", Type: "amend_declined", At: ts("2026-04-12T09:20:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_AMEND_BL", "revision": 5, "reason": "Rethink"})},
		{Seq: 25, ID: "K25", Type: "plan_declined", At: ts("2026-04-12T09:21:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_STARTED", "revision": 7, "reason": "Split"})},
		{Seq: 26, ID: "K26", Type: "plan_declined", At: ts("2026-04-12T09:22:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_IMPORTED", "revision": 9, "reason": "Plan fresh"})},
		{Seq: 27, ID: "K27", Type: "plan_declined", At: ts("2026-04-12T09:23:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_CLAIMANT", "revision": 11, "reason": "Revise"})},
		{Seq: 28, ID: "K28", Type: "plan_declined", At: ts("2026-04-12T09:24:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_UPD_STARTED", "revision": 14, "reason": "Revise"})},
		{Seq: 29, ID: "K29", Type: "plan_declined", At: ts("2026-04-12T09:25:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_UPD_IMPORTED", "revision": 17, "reason": "Revise"})},
		{Seq: 30, ID: "K30", Type: "plan_approved", At: ts("2026-04-12T09:26:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_RESTORED_BL", "revision": 23, "confirmed_tier": 1, "slice_ids": []string{"I_RESTORED_BL.1"}})},
	}

	pendDir := t.TempDir()
	if _, err := metronome.ExportPendingEvents(events[:23], metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: key},
	}, filepath.Join(pendDir, "cases"), ""); err != nil {
		t.Fatalf("pending export failed: %v", err)
	}

	resDir := t.TempDir()
	if _, err := metronome.ExportEvents(events, metronome.Options{
		Workstream: "acme", Key: key,
	}, filepath.Join(resDir, "cases"), filepath.Join(resDir, "decisions.json")); err != nil {
		t.Fatalf("resolved export failed: %v", err)
	}

	wantOptions := map[string][]string{
		"plan-I_AMEND_BL-seq-3.case.json":      {"approve"},
		"amend-I_AMEND_BL-seq-5.case.json":     {"approve", "send_back"},
		"plan-I_STARTED-seq-7.case.json":       {"approve", "send_back"},
		"plan-I_IMPORTED-seq-9.case.json":      {"approve", "send_back"},
		"plan-I_CLAIMANT-seq-11.case.json":     {"approve", "send_back"},
		"plan-I_UPD_STARTED-seq-14.case.json":  {"approve", "send_back"},
		"plan-I_UPD_IMPORTED-seq-17.case.json": {"approve", "send_back"},
		"plan-I_RESTORED_BL-seq-23.case.json":  {"approve"},
	}
	for name, want := range wantOptions {
		resCase, err := format.ReadCaseFile(filepath.Join(resDir, "cases", name))
		if err != nil {
			t.Fatalf("read resolved %s: %v", name, err)
		}
		if got := optionIDs(resCase); !reflect.DeepEqual(got, want) {
			t.Fatalf("resolved %s options = %v, want %v", name, got, want)
		}
		if name != "plan-I_AMEND_BL-seq-3.case.json" {
			pendCase, err := format.ReadCaseFile(filepath.Join(pendDir, "cases", name))
			if err != nil {
				t.Fatalf("read pending %s: %v", name, err)
			}
			if got := optionIDs(pendCase); !reflect.DeepEqual(got, want) {
				t.Fatalf("pending %s options = %v, want %v", name, got, want)
			}
		}
	}

	midProposalUpdate := []metronome.Event{
		{Seq: 1, ID: "U1", Type: "workstream_created", At: ts("2026-04-12T10:00:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme"})},
		{Seq: 2, ID: "U2", Type: "item_added", At: ts("2026-04-12T10:01:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme", "item_id": "I_MID", "title": "Started item updated while proposal pending", "started": "Active", "owner": "pat@example.com",
			"slices": []map[string]any{{"title": "S1", "repo": "acme/app"}},
		})},
		{Seq: 3, ID: "U3", Type: "plan_proposed", At: ts("2026-04-12T10:02:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_MID", "source": "hand", "slices": []map[string]any{{"title": "S1", "repo": "acme/app"}},
		})},
		{Seq: 4, ID: "U4", Type: "item_updated", At: ts("2026-04-12T10:03:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_MID", "title": "Started item updated while proposal pending",
		})},
		{Seq: 5, ID: "U5", Type: "plan_approved", At: ts("2026-04-12T10:04:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_MID", "revision": 3, "confirmed_tier": 1, "slice_ids": []string{"I_MID.1"},
		})},
	}
	midPendDir := t.TempDir()
	if _, err := metronome.ExportPendingEvents(midProposalUpdate[:4], metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: key},
	}, filepath.Join(midPendDir, "cases"), ""); err != nil {
		t.Fatal(err)
	}
	midResDir := t.TempDir()
	if _, err := metronome.ExportEvents(midProposalUpdate, metronome.Options{
		Workstream: "acme", Key: key,
	}, filepath.Join(midResDir, "cases"), filepath.Join(midResDir, "decisions.json")); err != nil {
		t.Fatal(err)
	}
	midPendCase, err := format.ReadCaseFile(filepath.Join(midPendDir, "cases", "plan-I_MID-seq-3.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	midResCase, err := format.ReadCaseFile(filepath.Join(midResDir, "cases", "plan-I_MID-seq-3.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := optionIDs(midPendCase); !reflect.DeepEqual(got, []string{"approve", "send_back"}) {
		t.Fatalf("pending mid-proposal update options = %v, want [approve send_back]", got)
	}
	if got := optionIDs(midResCase); !reflect.DeepEqual(got, []string{"approve", "send_back"}) {
		t.Fatalf("resolved mid-proposal update options = %v, want [approve send_back]", got)
	}

	basePrefix := []metronome.Event{
		{Seq: 1, ID: "B1", Type: "workstream_created", At: ts("2026-04-12T10:10:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme"})},
		{Seq: 2, ID: "B2", Type: "item_added", At: ts("2026-04-12T10:11:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme", "item_id": "I_HIST_DECL", "title": "Historical host allowed decline on backlog plan", "owner": "pat@example.com",
			"slices": []map[string]any{{"title": "S1", "repo": "acme/app"}},
		})},
		{Seq: 3, ID: "B3", Type: "plan_proposed", At: ts("2026-04-12T10:12:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_HIST_DECL", "source": "backlog", "slices": []map[string]any{{"title": "S1", "repo": "acme/app"}},
		})},
		{Seq: 4, ID: "B4", Type: "flag_raised", At: ts("2026-04-12T10:12:00Z"), Data: mustRawJSON(t, map[string]any{
			"flag_id": "F_BL", "subject": map[string]any{"kind": "item", "id": "I_HIST_DECL"}, "ask": "approve", "question": "Approve?", "owner": "pat@example.com",
		})},
	}
	approvedEnding := append(append([]metronome.Event{}, basePrefix...),
		metronome.Event{Seq: 5, ID: "B5A", Type: "plan_approved", At: ts("2026-04-12T10:13:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_HIST_DECL", "revision": 3, "confirmed_tier": 1, "slice_ids": []string{"I_HIST_DECL.1"},
		})},
	)
	declinedEnding := append(append([]metronome.Event{}, basePrefix...),
		metronome.Event{Seq: 5, ID: "B5D", Type: "plan_declined", At: ts("2026-04-12T10:13:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_HIST_DECL", "revision": 3, "reason": "Contradictory decline",
		})},
		metronome.Event{Seq: 6, ID: "B6", Type: "item_added", At: ts("2026-04-12T10:14:00Z"), Data: mustRawJSON(t, map[string]any{
			"workstream": "acme", "item_id": "I_LATER_OPEN", "title": "Current open backlog plan", "owner": "pat@example.com",
			"slices": []map[string]any{{"title": "S2", "repo": "acme/app"}},
		})},
		metronome.Event{Seq: 7, ID: "B7", Type: "plan_proposed", At: ts("2026-04-12T10:15:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_LATER_OPEN", "source": "backlog", "slices": []map[string]any{{"title": "S2", "repo": "acme/app"}},
		})},
	)

	for _, redact := range []bool{false, true} {
		pendPreDir := t.TempDir()
		if _, err := metronome.ExportPendingEvents(basePrefix, metronome.PendingOptions{
			Options: metronome.Options{Workstream: "acme", Redact: redact, Key: key},
		}, filepath.Join(pendPreDir, "cases"), ""); err != nil {
			t.Fatalf("redact=%v pending prefix export failed: %v", redact, err)
		}
		appDir := t.TempDir()
		if _, err := metronome.ExportEvents(approvedEnding, metronome.Options{
			Workstream: "acme", Redact: redact, Key: key,
		}, filepath.Join(appDir, "cases"), filepath.Join(appDir, "decisions.json")); err != nil {
			t.Fatalf("redact=%v approved ending export failed: %v", redact, err)
		}
		declDir := t.TempDir()
		if _, err := metronome.ExportEvents(declinedEnding, metronome.Options{
			Workstream: "acme", Redact: redact, Key: key,
		}, filepath.Join(declDir, "cases"), filepath.Join(declDir, "decisions.json")); err != nil {
			t.Fatalf("redact=%v expected contradictory plan_declined not to abort ExportEvents: %v", redact, err)
		}

		entries, err := os.ReadDir(filepath.Join(pendPreDir, "cases"))
		if err != nil || len(entries) != 1 {
			t.Fatalf("redact=%v expected 1 pending case, got %d (%v)", redact, len(entries), err)
		}
		caseName := entries[0].Name()
		pendBytes, err := os.ReadFile(filepath.Join(pendPreDir, "cases", caseName))
		if err != nil {
			t.Fatal(err)
		}
		appBytes, err := os.ReadFile(filepath.Join(appDir, "cases", caseName))
		if err != nil {
			t.Fatal(err)
		}
		declBytes, err := os.ReadFile(filepath.Join(declDir, "cases", caseName))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(pendBytes, appBytes) || !bytes.Equal(appBytes, declBytes) {
			t.Fatalf("redact=%v case bytes leaked final resolution:\npending=%s\napproved=%s\ndeclined=%s", redact, string(pendBytes), string(appBytes), string(declBytes))
		}
		parsedDeclCase, err := format.ParseCase(declBytes)
		if err != nil {
			t.Fatal(err)
		}
		if got := optionIDs(parsedDeclCase); !reflect.DeepEqual(got, []string{"approve"}) {
			t.Fatalf("redact=%v declined backlog case options = %v, want [approve] (no answer leakage)", redact, got)
		}
		decRaw, err := os.ReadFile(filepath.Join(declDir, "decisions.json"))
		if err != nil {
			t.Fatal(err)
		}
		decSet, err := decisions.Parse(decRaw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decSet.Lookup(parsedDeclCase); err == nil {
			t.Fatalf("redact=%v expected Lookup against [approve] case with send_back decision to fail so backtest marks invalid_decision", redact)
		}

		histPendDir := t.TempDir()
		if _, err := metronome.ExportPendingEvents(declinedEnding, metronome.PendingOptions{
			Options: metronome.Options{Workstream: "acme", Redact: redact, Key: key},
		}, filepath.Join(histPendDir, "cases"), ""); err != nil {
			t.Fatalf("redact=%v expected historical plan_declined not to abort ExportPendingEvents: %v", redact, err)
		}
		pendLaterEntries, err := os.ReadDir(filepath.Join(histPendDir, "cases"))
		if err != nil || len(pendLaterEntries) != 1 {
			t.Fatalf("redact=%v expected 1 later pending case, got %d (%v)", redact, len(pendLaterEntries), err)
		}
		laterCase, err := format.ReadCaseFile(filepath.Join(histPendDir, "cases", pendLaterEntries[0].Name()))
		if err != nil {
			t.Fatal(err)
		}
		if got := optionIDs(laterCase); !reflect.DeepEqual(got, []string{"approve"}) {
			t.Fatalf("redact=%v later pending backlog case options = %v, want [approve]", redact, got)
		}
	}
}
