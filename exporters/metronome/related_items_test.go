package metronome_test

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func TestRelatedItemsDefaultOffInvarianceStructuredLinksAsOfIsolationAndRedaction(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "R1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "R2", Type: "workstream_created", At: ts("2026-04-10T08:00:01Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "other-ws"}),
		},
		{
			Seq: 3, ID: "R3", Type: "item_added", At: ts("2026-04-10T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "other-ws", "item_id": "I_OTHER_WS",
				"ref":    "https://github.com/acme/shared/issues/99",
				"title":  "OTHER_WS_SECRET_TITLE",
				"labels": []string{"epic-billing"},
				"prs":    []string{"https://github.com/acme/shared/pull/50"},
				"owner":  "pat@example.com",
			}),
		},
		{
			Seq: 4, ID: "R4", Type: "item_added", At: ts("2026-04-10T08:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_UPSTREAM",
				"ref":            "https://github.com/acme/contracts/issues/10",
				"title":          "Contract schema migration",
				"labels":         []string{"epic-billing"},
				"owner":          "pat@example.com",
				"predicted_tier": 2,
			}),
		},
		{
			Seq: 5, ID: "R5", Type: "plan_proposed", At: ts("2026-04-10T08:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_UPSTREAM",
				"slices":  []map[string]any{{"title": "Publish v2 contract", "repo": "acme/contracts"}},
				"decisions": []map[string]any{
					{"question": "Wire format?", "assumed": "protobuf-v2"},
				},
			}),
		},
		{
			Seq: 6, ID: "R6", Type: "plan_approved", At: ts("2026-04-10T08:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_UPSTREAM", "revision": 5, "confirmed_tier": 2, "slice_ids": []string{"I_UPSTREAM.1"},
			}),
		},
		{
			Seq: 7, ID: "R7", Type: "pr_opened", At: ts("2026-04-10T08:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I_UPSTREAM.1", "repo": "acme/contracts", "number": 77, "head_sha": "abc123",
			}),
		},
		{
			Seq: 8, ID: "R8", Type: "pr_merged", At: ts("2026-04-10T08:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I_UPSTREAM.1", "merge_commit": "def456",
			}),
		},
		{
			Seq: 9, ID: "R9", Type: "release_reported", At: ts("2026-04-10T08:07:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_UPSTREAM", "outcome": "succeeded", "summary": "Switched billing payload to nested envelope",
			}),
		},
		{
			Seq: 10, ID: "R10", Type: "item_done", At: ts("2026-04-10T08:08:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_UPSTREAM"}),
		},
		{
			Seq: 11, ID: "R11", Type: "item_added", At: ts("2026-04-10T08:09:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_SAME_TITLE_UNLINKED",
				"ref":   "https://github.com/acme/unrelated/issues/404",
				"title": "Implement billing consumer retry worker",
				"owner": "pat@example.com",
			}),
		},
		{
			Seq: 12, ID: "R12", Type: "item_added", At: ts("2026-04-10T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_UNPLANNED_SIB",
				"ref":    "https://github.com/acme/worker/issues/12",
				"title":  "Unplanned billing sibling",
				"labels": []string{"epic-billing"},
				"owner":  "pat@example.com",
			}),
		},
		{
			Seq: 13, ID: "R13", Type: "item_added", At: ts("2026-04-10T08:11:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_TARGET",
				"ref":            "https://github.com/acme/worker/issues/20",
				"title":          "Implement billing consumer retry worker",
				"labels":         []string{"epic-billing"},
				"after":          []string{"acme/contracts#10", "acme/shared#99", "acme/missing#888"},
				"prs":            []string{"https://github.com/acme/shared/pull/50"},
				"owner":          "pat@example.com",
				"predicted_tier": 2,
			}),
		},
		{
			Seq: 14, ID: "R14", Type: "plan_proposed", At: ts("2026-04-10T08:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_TARGET",
				"slices":  []map[string]any{{"title": "Consume contract v2", "repo": "acme/worker"}},
			}),
		},
		{
			Seq: 15, ID: "R15", Type: "flag_raised", At: ts("2026-04-10T08:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_TARGET_PLAN", "subject": map[string]any{"kind": "item", "id": "I_TARGET"},
				"ask": "approve", "question": "Approve target plan?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 16, ID: "R16", Type: "item_added", At: ts("2026-04-10T08:20:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_LATE_SIBLING",
				"ref":    "https://github.com/acme/worker/issues/25",
				"title":  "FUTURE_SIBLING_ADDED_AFTER_ASK",
				"labels": []string{"epic-billing"},
				"after":  []string{"acme/worker#20"},
				"owner":  "pat@example.com",
			}),
		},
		{
			Seq: 17, ID: "R17", Type: "plan_approved", At: ts("2026-04-10T08:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_TARGET", "revision": 14, "confirmed_tier": 2, "slice_ids": []string{"I_TARGET.1"},
			}),
		},
	}

	stableKey := []byte("0123456789abcdef0123456789abcdef")

	defaultDir1 := t.TempDir()
	if _, err := metronome.ExportEvents(events[:12], metronome.Options{
		Workstream: "acme", Key: stableKey,
	}, filepath.Join(defaultDir1, "cases"), filepath.Join(defaultDir1, "decisions.json")); err != nil {
		t.Fatal(err)
	}
	defaultDir2 := t.TempDir()
	if _, err := metronome.ExportEvents(events, metronome.Options{
		Workstream: "acme", Key: stableKey, RelatedItems: false,
	}, filepath.Join(defaultDir2, "cases"), filepath.Join(defaultDir2, "decisions.json")); err != nil {
		t.Fatal(err)
	}
	offBytes1, err := os.ReadFile(filepath.Join(defaultDir1, "cases", "plan-I_UPSTREAM-seq-5.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	offBytes2, err := os.ReadFile(filepath.Join(defaultDir2, "cases", "plan-I_UPSTREAM-seq-5.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(offBytes1, offBytes2) {
		t.Fatal("default RelatedItems=false export altered case bytes")
	}
	targetDefaultCase, err := format.ReadCaseFile(filepath.Join(defaultDir2, "cases", "plan-I_TARGET-seq-14.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, present := evidenceByID(targetDefaultCase)[metronome.EvidenceRelatedItems]; present {
		t.Fatal("expected related-items role omitted when RelatedItems is false")
	}

	var codeHostPaths []string
	client := &http.Client{
		Transport: recordedTransport(func(r *http.Request) (*http.Response, error) {
			codeHostPaths = append(codeHostPaths, r.URL.Path)
			return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
		}),
	}

	onDir := t.TempDir()
	if _, err := metronome.ExportEvents(events, metronome.Options{
		Workstream:   "acme",
		Key:          stableKey,
		RelatedItems: true,
		CodeHost: metronome.CodeHostOptions{
			Enabled:      true,
			BaseURL:      "https://codehost.example.com",
			Token:        "tok",
			AllowedRepos: []string{"acme/worker", "acme/contracts"},
			Client:       client,
		},
	}, filepath.Join(onDir, "cases"), filepath.Join(onDir, "decisions.json")); err != nil {
		t.Fatalf("ExportEvents with RelatedItems=true failed: %v", err)
	}

	for _, p := range codeHostPaths {
		if strings.Contains(p, "/acme/contracts/pulls/77") || strings.Contains(p, "/acme/worker/issues/12") {
			t.Fatalf("related-items leaked sibling reference into target code-host lookups: %s", p)
		}
	}

	targetCase, err := format.ReadCaseFile(filepath.Join(onDir, "cases", "plan-I_TARGET-seq-14.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	relEv, ok := evidenceByID(targetCase)[metronome.EvidenceRelatedItems]
	if !ok {
		t.Fatal("expected related-items role on I_TARGET when RelatedItems=true")
	}
	summary := relEv.Summary

	for _, mustContain := range []string{
		"Sibling I_UPSTREAM: Contract schema migration",
		"status: done",
		"after:acme/contracts#10",
		"shared_label:epic-billing",
		"Publish v2 contract [acme/contracts]",
		"PR acme/contracts#77 merged",
		"Wire format? -> protobuf-v2",
		"Switched billing payload to nested envelope",
		"Sibling I_UNPLANNED_SIB: Unplanned billing sibling",
		"I_UNPLANNED_SIB has no approved plan yet",
		"dependency acme/shared#99 belongs to another workstream and was excluded",
		"dependency acme/missing#888 is not recorded in this workstream as of this question",
	} {
		if !strings.Contains(summary, mustContain) {
			t.Fatalf("expected related-items summary to contain %q, got:\n%s", mustContain, summary)
		}
	}

	for _, mustNotContain := range []string{
		"OTHER_WS_SECRET_TITLE",
		"I_OTHER_WS",
		"other-ws",
		"I_SAME_TITLE_UNLINKED",
		"FUTURE_SIBLING_ADDED_AFTER_ASK",
		"I_LATE_SIBLING",
	} {
		if strings.Contains(summary, mustNotContain) {
			t.Fatalf("related-items summary leaked %q:\n%s", mustNotContain, summary)
		}
	}

	if strings.Index(summary, "Sibling I_UPSTREAM") > strings.Index(summary, "Sibling I_UNPLANNED_SIB") {
		t.Fatalf("expected direct after dependency I_UPSTREAM to rank ahead of label-only I_UNPLANNED_SIB:\n%s", summary)
	}

	pendDir := t.TempDir()
	if _, err := metronome.ExportPendingEvents(events[:16], metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey, RelatedItems: true},
	}, filepath.Join(pendDir, "cases"), ""); err != nil {
		t.Fatal(err)
	}
	pendCase, err := format.ReadCaseFile(filepath.Join(pendDir, "cases", "plan-I_TARGET-seq-14.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	pendRel := evidenceByID(pendCase)[metronome.EvidenceRelatedItems].Summary
	if !strings.Contains(pendRel, "Sibling I_LATE_SIBLING") || !strings.Contains(pendRel, "depended_on_by") {
		t.Fatalf("expected --pending snapshot to include sibling added while ask remained open:\n%s", pendRel)
	}

	redactDir := t.TempDir()
	if _, err := metronome.ExportEvents(events, metronome.Options{
		Workstream: "acme", Key: stableKey, RelatedItems: true, Redact: true,
	}, filepath.Join(redactDir, "cases"), filepath.Join(redactDir, "decisions.json")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(redactDir, "cases"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected 2 redacted cases, got %d err=%v", len(entries), err)
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(redactDir, "cases", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"I_UPSTREAM", "Contract schema", "epic-billing", "protobuf-v2", "acme/contracts"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("redacted case %s leaked %q:\n%s", entry.Name(), secret, string(raw))
			}
		}
	}
}

func TestRelatedItemsEnforcesCountAndByteCapsWhilePreservingGaps(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "C1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
	}
	seq := int64(2)
	longDecisionAnswer := strings.Repeat("契約仕様の確認事項", 40)
	for i := 1; i <= 7; i++ {
		id := fmt.Sprintf("I_SIB_%d", i)
		events = append(events,
			metronome.Event{
				Seq: seq, ID: fmt.Sprintf("C%d", seq), Type: "item_added", At: ts("2026-04-10T08:01:00Z"),
				Data: mustRawJSON(t, map[string]any{
					"workstream": "acme", "item_id": id,
					"ref": fmt.Sprintf("acme/app#%d", i), "title": fmt.Sprintf("Sibling %d %s", i, strings.Repeat("界", 180)),
					"labels": []string{"shared-wave"}, "owner": "pat@example.com",
				}),
			},
			metronome.Event{
				Seq: seq + 1, ID: fmt.Sprintf("C%d", seq+1), Type: "plan_proposed", At: ts("2026-04-10T08:02:00Z"),
				Data: mustRawJSON(t, map[string]any{
					"item_id": id,
					"slices": []map[string]any{
						{"title": "Slice 1 " + strings.Repeat("甲", 120), "repo": "acme/app-service-alpha"},
						{"title": "Slice 2 " + strings.Repeat("乙", 120), "repo": "acme/app-service-beta"},
						{"title": "Slice 3 " + strings.Repeat("丙", 120), "repo": "acme/app-service-gamma"},
						{"title": "Slice 4 " + strings.Repeat("丁", 120), "repo": "acme/app-service-delta"},
						{"title": "Slice 5 " + strings.Repeat("戊", 120), "repo": "acme/app-service-epsilon"},
						{"title": "Slice 6 " + strings.Repeat("己", 120), "repo": "acme/app-service-zeta"},
						{"title": "Slice 7 " + strings.Repeat("庚", 120), "repo": "acme/app-service-eta"},
					},
					"decisions": []map[string]any{
						{"question": "Q1 " + strings.Repeat("問", 120), "assumed": longDecisionAnswer},
						{"question": "Q2 " + strings.Repeat("題", 120), "assumed": longDecisionAnswer},
						{"question": "Q3 " + strings.Repeat("案", 120), "assumed": longDecisionAnswer},
						{"question": "Q4 " + strings.Repeat("件", 120), "assumed": longDecisionAnswer},
					},
				}),
			},
			metronome.Event{
				Seq: seq + 2, ID: fmt.Sprintf("C%d", seq+2), Type: "plan_approved", At: ts("2026-04-10T08:03:00Z"),
				Data: mustRawJSON(t, map[string]any{
					"item_id": id, "revision": seq + 1, "confirmed_tier": 1,
					"slice_ids": []string{id + ".1", id + ".2", id + ".3", id + ".4", id + ".5", id + ".6", id + ".7"},
				}),
			},
			metronome.Event{
				Seq: seq + 3, ID: fmt.Sprintf("C%d", seq+3), Type: "release_reported", At: ts("2026-04-10T08:04:00Z"),
				Data: mustRawJSON(t, map[string]any{
					"item_id": id, "outcome": "succeeded", "summary": strings.Repeat("検証完了報告詳細", 40),
				}),
			},
		)
		seq += 4
	}

	events = append(events,
		metronome.Event{
			Seq: seq, ID: fmt.Sprintf("C%d", seq), Type: "item_added", At: ts("2026-04-10T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_MAIN",
				"ref": "acme/app#99", "title": "Main item", "labels": []string{"shared-wave"}, "owner": "pat@example.com",
			}),
		},
		metronome.Event{
			Seq: seq + 1, ID: fmt.Sprintf("C%d", seq+1), Type: "flag_raised", At: ts("2026-04-10T08:11:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_MAIN", "subject": map[string]any{"kind": "item", "id": "I_MAIN"},
				"ask": "answer", "question": "Which queue?", "owner": "pat@example.com",
			}),
		},
	)

	dir := t.TempDir()
	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", RelatedItems: true},
	}, filepath.Join(dir, "cases"), ""); err != nil {
		t.Fatal(err)
	}
	c, err := format.ReadCaseFile(filepath.Join(dir, "cases", fmt.Sprintf("ask-F_MAIN-seq-%d.case.json", seq+1)))
	if err != nil {
		t.Fatal(err)
	}
	rel := evidenceByID(c)[metronome.EvidenceRelatedItems].Summary
	if len(rel) > 12<<10 {
		t.Fatalf("expected related-items summary <= 12 KiB, got %d bytes", len(rel))
	}
	if !strings.Contains(rel, "[shortened: exceeded 12288-byte related-items summary limit]") {
		t.Fatalf("expected byte-cap shortened marker in summary:\n%s", rel)
	}
	if !strings.Contains(rel, "omitted 2 lower-ranked linked sibling item(s)") {
		t.Fatalf("expected omitted sibling gap preserved under cap:\n%s", rel)
	}
	if strings.Contains(rel, "Sibling I_SIB_1:") || strings.Contains(rel, "Sibling I_SIB_2:") {
		t.Fatalf("expected oldest lower-ranked siblings I_SIB_1 and I_SIB_2 omitted when 7 share label:\n%s", rel)
	}
}

func TestRelatedItemsDroppedSlicesReleaseReopenHostBindingSelfRefProposalParityAndRepoRename(t *testing.T) {
	manyUnmatched := make([]string, 0, 82)
	manyUnmatched = append(manyUnmatched, "acme/new#1", "some-source-id")
	for i := 1; i <= 80; i++ {
		manyUnmatched = append(manyUnmatched, fmt.Sprintf("acme/unrecorded#%d", i))
	}

	events := []metronome.Event{
		{
			Seq: 1, ID: "X1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "X2", Type: "item_added", At: ts("2026-04-10T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_ALL_DROPPED",
				"ref": "acme/old#1", "title": "All slices dropped sibling", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 3, ID: "X3", Type: "plan_proposed", At: ts("2026-04-10T08:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_ALL_DROPPED",
				"slices":  []map[string]any{{"title": "Dropped slice", "repo": "acme/old"}},
			}),
		},
		{
			Seq: 4, ID: "X4", Type: "plan_approved", At: ts("2026-04-10T08:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_ALL_DROPPED", "revision": 3, "confirmed_tier": 1, "slice_ids": []string{"I_ALL_DROPPED.1"},
			}),
		},
		{
			Seq: 5, ID: "X5", Type: "deploy_recorded", At: ts("2026-04-10T08:03:30Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_ALL_DROPPED"}),
		},
		{
			Seq: 6, ID: "X6", Type: "slice_dropped", At: ts("2026-04-10T08:04:00Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I_ALL_DROPPED.1", "reason": "obsolete"}),
		},
		{
			Seq: 7, ID: "X7", Type: "repo_renamed", At: ts("2026-04-10T08:04:30Z"),
			Data: mustRawJSON(t, map[string]any{"from": "acme/old", "to": "acme/new"}),
		},
		{
			Seq: 8, ID: "X8", Type: "item_added", At: ts("2026-04-10T08:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_MIXED",
				"ref": "acme/app#10", "title": "Mixed terminal slices", "labels": []string{"grp-a"}, "owner": "pat@example.com",
			}),
		},
		{
			Seq: 9, ID: "X9", Type: "plan_proposed", At: ts("2026-04-10T08:05:10Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_MIXED",
				"slices": []map[string]any{
					{"title": "Merged part", "repo": "acme/app"},
					{"title": "Dropped part", "repo": "acme/app"},
				},
			}),
		},
		{
			Seq: 10, ID: "X10", Type: "plan_approved", At: ts("2026-04-10T08:05:20Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_MIXED", "revision": 9, "confirmed_tier": 1, "slice_ids": []string{"I_MIXED.1", "I_MIXED.2"},
			}),
		},
		{
			Seq: 11, ID: "X11", Type: "pr_merged", At: ts("2026-04-10T08:05:30Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I_MIXED.1", "merge_commit": "aaa"}),
		},
		{
			Seq: 12, ID: "X12", Type: "slice_dropped", At: ts("2026-04-10T08:05:40Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I_MIXED.2", "reason": "trimmed"}),
		},
		{
			Seq: 13, ID: "X13", Type: "item_added", At: ts("2026-04-10T08:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_REOPENED_REL",
				"ref": "acme/app#11", "title": "Release reopened sibling", "labels": []string{"grp-a"}, "owner": "pat@example.com",
			}),
		},
		{
			Seq: 14, ID: "X14", Type: "plan_proposed", At: ts("2026-04-10T08:06:10Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_REOPENED_REL",
				"slices":  []map[string]any{{"title": "Shipped then reopened", "repo": "acme/app"}},
			}),
		},
		{
			Seq: 15, ID: "X15", Type: "plan_approved", At: ts("2026-04-10T08:06:20Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_REOPENED_REL", "revision": 14, "confirmed_tier": 1, "slice_ids": []string{"I_REOPENED_REL.1"},
			}),
		},
		{
			Seq: 16, ID: "X16", Type: "pr_merged", At: ts("2026-04-10T08:06:30Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I_REOPENED_REL.1", "merge_commit": "bbb"}),
		},
		{
			Seq: 17, ID: "X17", Type: "release_done", At: ts("2026-04-10T08:06:40Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_REOPENED_REL"}),
		},
		{
			Seq: 18, ID: "X18", Type: "pr_reopened", At: ts("2026-04-10T08:06:50Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I_REOPENED_REL.1"}),
		},
		{
			Seq: 19, ID: "X19", Type: "item_added", At: ts("2026-04-10T08:07:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_OTHER_HOST",
				"ref":   "https://other.example.com/acme/app/issues/10",
				"title": "DIFFERENT_HOST_SIBLING",
				"prs":   []string{"https://other.example.com/acme/app/pull/50"},
				"owner": "pat@example.com",
			}),
		},
		{
			Seq: 20, ID: "X20", Type: "item_added", At: ts("2026-04-10T08:07:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_PR50",
				"ref": "acme/app#500", "title": "Owns PR 50 on github.com",
				"prs": []string{"acme/app#50"}, "owner": "pat@example.com",
			}),
		},
		{
			Seq: 21, ID: "X21", Type: "item_added", At: ts("2026-04-10T08:08:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_PARITY",
				"ref":    "some-source-id",
				"title":  "Proposal PR parity target",
				"labels": []string{"grp-a"},
				"after":  manyUnmatched,
				"prs":    []string{"#50"},
				"owner":  "pat@example.com",
			}),
		},
		{
			Seq: 22, ID: "X22", Type: "plan_proposed", At: ts("2026-04-10T08:09:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_PARITY",
				"slices":  []map[string]any{{"title": "Target slice", "repo": "acme/app"}},
			}),
		},
		{
			Seq: 23, ID: "X23", Type: "flag_raised", At: ts("2026-04-10T08:09:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_PARITY", "subject": map[string]any{"kind": "item", "id": "I_PARITY"},
				"ask": "approve", "question": "Approve I_PARITY?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 24, ID: "X24", Type: "item_added", At: ts("2026-04-10T08:09:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_OTHER_PR50",
				"ref": "acme/other#501", "title": "PR 50 in acme/other",
				"prs": []string{"acme/other#50"}, "owner": "pat@example.com",
			}),
		},
		{
			Seq: 25, ID: "X25", Type: "item_added", At: ts("2026-04-10T08:09:40Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_INVERSE",
				"ref":   "acme/other#123",
				"title": "Ambiguous bare PR target",
				"prs":   []string{"#50"},
				"owner": "pat@example.com",
			}),
		},
		{
			Seq: 26, ID: "X26", Type: "plan_proposed", At: ts("2026-04-10T08:09:50Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_INVERSE",
				"slices":  []map[string]any{{"title": "Slice in acme/app", "repo": "acme/app"}},
			}),
		},
		{
			Seq: 27, ID: "X27", Type: "flag_raised", At: ts("2026-04-10T08:09:50Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_INV", "subject": map[string]any{"kind": "item", "id": "I_INVERSE"},
				"ask": "approve", "question": "Approve I_INVERSE?", "owner": "pat@example.com",
			}),
		},
	}

	stableKey := []byte("0123456789abcdef0123456789abcdef")
	pendParityDir := t.TempDir()
	if _, err := metronome.ExportPendingEvents(events[:23], metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey, RelatedItems: true},
	}, filepath.Join(pendParityDir, "cases"), ""); err != nil {
		t.Fatal(err)
	}

	pendDir := t.TempDir()
	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey, RelatedItems: true},
	}, filepath.Join(pendDir, "cases"), ""); err != nil {
		t.Fatal(err)
	}

	resolvedEvents := append(append([]metronome.Event(nil), events...),
		metronome.Event{
			Seq: 28, ID: "X28", Type: "plan_declined", At: ts("2026-04-10T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_PARITY", "revision": 22, "reason": "check"}),
		},
		metronome.Event{
			Seq: 29, ID: "X29", Type: "plan_declined", At: ts("2026-04-10T08:10:10Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_INVERSE", "revision": 26, "reason": "check"}),
		},
	)
	resDir := t.TempDir()
	if _, err := metronome.ExportEvents(resolvedEvents, metronome.Options{
		Workstream: "acme", Key: stableKey, RelatedItems: true,
	}, filepath.Join(resDir, "cases"), filepath.Join(resDir, "decisions.json")); err != nil {
		t.Fatal(err)
	}

	pendParityBytes, err := os.ReadFile(filepath.Join(pendParityDir, "cases", "plan-I_PARITY-seq-22.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	resParityBytes, err := os.ReadFile(filepath.Join(resDir, "cases", "plan-I_PARITY-seq-22.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pendParityBytes, resParityBytes) {
		t.Fatalf("pending and resolved case bytes differed for I_PARITY:\npending=%s\nresolved=%s", string(pendParityBytes), string(resParityBytes))
	}

	parityCase, err := format.ParseCase(resParityBytes)
	if err != nil {
		t.Fatal(err)
	}
	rel := evidenceByID(parityCase)[metronome.EvidenceRelatedItems].Summary
	for _, want := range []string{
		"Sibling I_ALL_DROPPED: All slices dropped sibling [ref: acme/old#1] (status: slices_dropped; links: after:acme/new#1)",
		"Sibling I_PR50: Owns PR 50 on github.com [ref: acme/app#500] (status: ready; links: shared_pr:acme/app#50)",
		"Sibling I_MIXED: Mixed terminal slices [ref: acme/app#10] (status: slices_terminal;",
		"Sibling I_REOPENED_REL: Release reopened sibling [ref: acme/app#11] (status: in_review;",
		"Gaps:\n- ",
		"omitted 65 additional gap notice(s)",
	} {
		if !strings.Contains(rel, want) {
			t.Fatalf("expected related-items summary to contain %q, got:\n%s", want, rel)
		}
	}
	for _, unwanted := range []string{
		"DIFFERENT_HOST_SIBLING",
		"I_OTHER_HOST",
		"dependency some-source-id",
		"dependency acme/new#1",
		"status: slices_merged",
		"Sibling I_REOPENED_REL: Release reopened sibling [ref: acme/app#11] (status: done",
	} {
		if strings.Contains(rel, unwanted) {
			t.Fatalf("unexpected %q in related-items summary:\n%s", unwanted, rel)
		}
	}

	pendInvBytes, err := os.ReadFile(filepath.Join(pendDir, "cases", "plan-I_INVERSE-seq-26.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	resInvBytes, err := os.ReadFile(filepath.Join(resDir, "cases", "plan-I_INVERSE-seq-26.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pendInvBytes, resInvBytes) {
		t.Fatal("pending and resolved case bytes differed for I_INVERSE")
	}
	invCase, err := format.ParseCase(resInvBytes)
	if err != nil {
		t.Fatal(err)
	}
	invRel := evidenceByID(invCase)[metronome.EvidenceRelatedItems].Summary
	if strings.Contains(invRel, "I_OTHER_PR50") || strings.Contains(invRel, "shared_pr:") {
		t.Fatalf("expected ambiguous bare #50 across acme/other and acme/app not to produce false shared_pr:\n%s", invRel)
	}

	for _, recoveryType := range []string{"deploy_revert", "release_fix_forward"} {
		recEvents := []metronome.Event{
			{Seq: 1, ID: "Z1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme"})},
			{Seq: 2, ID: "Z2", Type: "item_added", At: ts("2026-04-10T08:01:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_REL_SIB", "ref": "acme/app#1", "title": "Signed off then recovered", "owner": "pat@example.com"})},
			{Seq: 3, ID: "Z3", Type: "plan_proposed", At: ts("2026-04-10T08:02:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_REL_SIB", "slices": []map[string]any{{"title": "S1", "repo": "acme/app"}}})},
			{Seq: 4, ID: "Z4", Type: "plan_approved", At: ts("2026-04-10T08:03:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_REL_SIB", "revision": 3, "confirmed_tier": 1, "slice_ids": []string{"I_REL_SIB.1"}})},
			{Seq: 5, ID: "Z5", Type: "pr_merged", At: ts("2026-04-10T08:04:00Z"), Data: mustRawJSON(t, map[string]any{"slice_id": "I_REL_SIB.1", "merge_commit": "ccc"})},
			{Seq: 6, ID: "Z6", Type: "planned_release_signed_off", At: ts("2026-04-10T08:05:00Z"), Data: mustRawJSON(t, map[string]any{"release_id": "REL1", "finished": []string{"I_REL_SIB"}})},
			{Seq: 7, ID: "Z7", Type: recoveryType, At: ts("2026-04-10T08:06:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_REL_SIB", "flag_id": "F_REC"})},
			{Seq: 8, ID: "Z8", Type: "item_added", At: ts("2026-04-10T08:07:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_DEP", "ref": "acme/app#2", "title": "Downstream", "after": []string{"acme/app#1"}, "owner": "pat@example.com"})},
			{Seq: 9, ID: "Z9", Type: "flag_raised", At: ts("2026-04-10T08:08:00Z"), Data: mustRawJSON(t, map[string]any{"flag_id": "F_DEP", "subject": map[string]any{"kind": "item", "id": "I_DEP"}, "ask": "answer", "question": "Proceed?", "owner": "pat@example.com"})},
		}
		recDir := t.TempDir()
		if _, err := metronome.ExportPendingEvents(recEvents, metronome.PendingOptions{
			Options: metronome.Options{Workstream: "acme", RelatedItems: true},
		}, filepath.Join(recDir, "cases"), ""); err != nil {
			t.Fatalf("%s export failed: %v", recoveryType, err)
		}
		recCase, err := format.ReadCaseFile(filepath.Join(recDir, "cases", "ask-F_DEP-seq-9.case.json"))
		if err != nil {
			t.Fatal(err)
		}
		recSummary := evidenceByID(recCase)[metronome.EvidenceRelatedItems].Summary
		if strings.Contains(recSummary, "status: done") {
			t.Fatalf("expected %s after planned_release_signed_off to clear done status:\n%s", recoveryType, recSummary)
		}
	}
}

func TestRelatedItemsDigestStabilityAndAmendReplacements(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")

	digestEvents := []metronome.Event{
		{Seq: 1, ID: "D1", Type: "workstream_created", At: ts("2026-04-11T08:00:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme"})},
		{Seq: 2, ID: "D2", Type: "item_added", At: ts("2026-04-11T08:01:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I1", "ref": "acme/tool#5", "title": "Upstream tool item", "labels": []string{"area:cli"}, "owner": "pat@example.com"})},
		{Seq: 3, ID: "D3", Type: "item_added", At: ts("2026-04-11T08:02:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I2", "ref": "acme/tool#6", "title": "Downstream dependent item", "after": []string{"acme/tool#5"}, "labels": []string{"area:cli"}, "owner": "pat@example.com"})},
		{Seq: 4, ID: "D4", Type: "plan_proposed", At: ts("2026-04-11T08:03:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I2",
			"slices":  []map[string]any{{"title": "Wire downstream call", "repo": "acme/tool"}},
		})},
		{Seq: 5, ID: "D5", Type: "flow_wait_annotated", At: ts("2026-04-11T08:04:00Z"), Data: mustRawJSON(t, map[string]any{
			"subject": map[string]any{"kind": "item", "id": "I1"},
			"wait":    map[string]any{"at": "2026-04-11T08:04:00Z", "revisit_at": "2026-04-12T08:04:00Z"},
		})},
		{Seq: 6, ID: "D6", Type: "item_owner_changed", At: ts("2026-04-11T08:05:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I1",
			"owner":   "alex@example.com",
		})},
		{Seq: 7, ID: "D7", Type: "item_rollout_updated", At: ts("2026-04-11T08:06:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I1",
			"rollout": map[string]any{"flag": "tool_v2"},
		})},
		{Seq: 8, ID: "D8", Type: "stage_skipped", At: ts("2026-04-11T08:07:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I1",
			"stage":   "deploy",
			"reason":  "library only",
		})},
		{Seq: 9, ID: "D9", Type: "item_updated", At: ts("2026-04-11T08:08:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id":  "I1",
			"title":    "Upstream tool item",
			"details":  "Expanded internal notes not rendered in related-items",
			"criteria": []string{"New criterion"},
			"labels":   []string{"area:cli"},
		})},
		{Seq: 10, ID: "D10", Type: "flow_wait_cleared", At: ts("2026-04-11T08:09:00Z"), Data: mustRawJSON(t, map[string]any{
			"subject": map[string]any{"kind": "item", "id": "I1"},
		})},
		{Seq: 11, ID: "D11", Type: "plan_proposed", At: ts("2026-04-11T08:10:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I1",
			"slices":  []map[string]any{{"title": "Ship upstream API", "repo": "acme/tool"}},
		})},
	}

	for _, redact := range []bool{false, true} {
		var baseline []byte
		for _, cutoff := range []int{4, 5, 6, 7, 8, 9, 10} {
			dir := t.TempDir()
			if _, err := metronome.ExportPendingEvents(digestEvents[:cutoff], metronome.PendingOptions{
				Options: metronome.Options{
					Workstream:   "acme",
					RelatedItems: true,
					Redact:       redact,
					Key:          key,
				},
			}, filepath.Join(dir, "cases"), ""); err != nil {
				t.Fatalf("redact=%v cutoff=%d export failed: %v", redact, cutoff, err)
			}
			entries, err := os.ReadDir(filepath.Join(dir, "cases"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("expected 1 pending case at cutoff %d, got %d", cutoff, len(entries))
			}
			raw, err := os.ReadFile(filepath.Join(dir, "cases", entries[0].Name()))
			if err != nil {
				t.Fatal(err)
			}
			if !redact {
				parsed, err := format.ParseCase(raw)
				if err != nil {
					t.Fatal(err)
				}
				if gotRef := evidenceByID(parsed)[metronome.EvidenceRelatedItems].Ref; gotRef != "urn:metronome:event:4" {
					t.Fatalf("expected related-items ref pinned to ask seq 4 at cutoff %d, got %q", cutoff, gotRef)
				}
			}
			if baseline == nil {
				baseline = raw
			} else if !bytes.Equal(baseline, raw) {
				t.Fatalf("redact=%v cutoff=%d case bytes changed on non-material sibling event:\nbaseline=%s\ngot=%s", redact, cutoff, string(baseline), string(raw))
			}
		}

		matDir := t.TempDir()
		if _, err := metronome.ExportPendingEvents(digestEvents[:11], metronome.PendingOptions{
			Options: metronome.Options{
				Workstream:   "acme",
				RelatedItems: true,
				Redact:       redact,
				Key:          key,
			},
		}, filepath.Join(matDir, "cases"), ""); err != nil {
			t.Fatal(err)
		}
		var i2Raw []byte
		entries, err := os.ReadDir(filepath.Join(matDir, "cases"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			raw, err := os.ReadFile(filepath.Join(matDir, "cases", e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := format.ParseCase(raw)
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Revision == "seq-4" {
				i2Raw = raw
				break
			}
		}
		if len(i2Raw) == 0 {
			t.Fatal("missing seq-4 pending case after material sibling change")
		}
		if bytes.Equal(baseline, i2Raw) {
			t.Fatalf("redact=%v expected material sibling proposal at seq 11 to update case bytes", redact)
		}
	}

	tiedEvents := []metronome.Event{
		{Seq: 1, ID: "T1", Type: "workstream_created", At: ts("2026-04-11T09:00:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme"})},
	}
	for i := 1; i <= 6; i++ {
		id := "I_SIB_" + string(rune('A'+i-1))
		tiedEvents = append(tiedEvents, metronome.Event{
			Seq: int64(i + 1), ID: "TS" + id, Type: "item_added", At: ts("2026-04-11T09:01:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": id, "title": "Sibling " + id, "labels": []string{"cohort"}, "owner": "pat@example.com"}),
		})
	}
	tiedEvents = append(tiedEvents,
		metronome.Event{Seq: 8, ID: "TT", Type: "item_added", At: ts("2026-04-11T09:02:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_TARGET", "title": "Target", "labels": []string{"cohort"}, "owner": "pat@example.com"})},
		metronome.Event{Seq: 9, ID: "TP", Type: "plan_proposed", At: ts("2026-04-11T09:03:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_TARGET", "slices": []map[string]any{{"title": "S1", "repo": "acme/core"}}})},
		metronome.Event{Seq: 10, ID: "TW", Type: "flow_wait_annotated", At: ts("2026-04-11T09:04:00Z"), Data: mustRawJSON(t, map[string]any{"subject": map[string]any{"kind": "item", "id": "I_SIB_A"}, "wait": map[string]any{"at": "2026-04-11T09:04:00Z", "revisit_at": "2026-04-12T09:04:00Z"}})},
		metronome.Event{Seq: 11, ID: "TO", Type: "item_owner_changed", At: ts("2026-04-11T09:05:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_SIB_A", "owner": "sam@example.com"})},
	)
	dirBefore := t.TempDir()
	if _, err := metronome.ExportPendingEvents(tiedEvents[:9], metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", RelatedItems: true, Key: key},
	}, filepath.Join(dirBefore, "cases"), ""); err != nil {
		t.Fatal(err)
	}
	dirAfter := t.TempDir()
	if _, err := metronome.ExportPendingEvents(tiedEvents, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", RelatedItems: true, Key: key},
	}, filepath.Join(dirAfter, "cases"), ""); err != nil {
		t.Fatal(err)
	}
	rawBefore, err := os.ReadFile(filepath.Join(dirBefore, "cases", "plan-I_TARGET-seq-9.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	rawAfter, err := os.ReadFile(filepath.Join(dirAfter, "cases", "plan-I_TARGET-seq-9.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rawBefore, rawAfter) {
		t.Fatalf("expected non-material events on omitted 6th tied sibling not to reorder top-5:\nbefore=%s\nafter=%s", string(rawBefore), string(rawAfter))
	}

	amendEvents := []metronome.Event{
		{Seq: 1, ID: "M1", Type: "workstream_created", At: ts("2026-04-11T10:00:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme"})},
		{Seq: 2, ID: "M2", Type: "item_added", At: ts("2026-04-11T10:01:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_OLD_DEP", "title": "Superseded dependency", "owner": "pat@example.com"})},
		{Seq: 3, ID: "M3", Type: "item_added", At: ts("2026-04-11T10:02:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_NEW_DEP", "title": "Replacement dependency", "owner": "pat@example.com"})},
		{Seq: 4, ID: "M4", Type: "item_added", At: ts("2026-04-11T10:03:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_OLD_REPO", "title": "Superseded repo sibling", "prs": []string{"acme/old-svc#11"}, "owner": "pat@example.com"})},
		{Seq: 5, ID: "M5", Type: "plan_proposed", At: ts("2026-04-11T10:04:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_OLD_REPO", "slices": []map[string]any{{"title": "Old svc slice", "repo": "acme/old-svc"}}})},
		{Seq: 6, ID: "M6", Type: "plan_approved", At: ts("2026-04-11T10:05:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_OLD_REPO", "revision": 5, "confirmed_tier": 1, "slice_ids": []string{"I_OLD_REPO.1"}})},
		{Seq: 7, ID: "M7", Type: "item_added", At: ts("2026-04-11T10:06:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_NEW_REPO", "title": "Replacement repo sibling", "prs": []string{"acme/new-svc#88"}, "owner": "pat@example.com"})},
		{Seq: 8, ID: "M8", Type: "plan_proposed", At: ts("2026-04-11T10:07:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_NEW_REPO", "slices": []map[string]any{{"title": "New svc slice", "repo": "acme/new-svc"}}})},
		{Seq: 9, ID: "M9", Type: "plan_approved", At: ts("2026-04-11T10:08:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_NEW_REPO", "revision": 8, "confirmed_tier": 1, "slice_ids": []string{"I_NEW_REPO.1"}})},
		{Seq: 10, ID: "M10", Type: "item_added", At: ts("2026-04-11T10:09:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_AMEND", "ref": "ticket-42", "title": "Amended item", "prs": []string{"#88"}, "owner": "pat@example.com"})},
		{Seq: 11, ID: "M11", Type: "plan_proposed", At: ts("2026-04-11T10:10:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_AMEND",
			"slices":  []map[string]any{{"title": "Initial old slice", "repo": "acme/old-svc", "after_items": []string{"I_OLD_DEP"}}},
		})},
		{Seq: 12, ID: "M12", Type: "plan_approved", At: ts("2026-04-11T10:11:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_AMEND", "revision": 11, "confirmed_tier": 1, "slice_ids": []string{"I_AMEND.1"}})},
		{Seq: 13, ID: "M13", Type: "pr_opened", At: ts("2026-04-11T10:12:00Z"), Data: mustRawJSON(t, map[string]any{"slice_id": "I_AMEND.1", "repo": "acme/old-svc", "number": 11, "head_sha": "aaa111"})},
		{Seq: 14, ID: "M14", Type: "amend_proposed", At: ts("2026-04-11T10:13:00Z"), Data: mustRawJSON(t, map[string]any{
			"item_id": "I_AMEND",
			"slices":  []map[string]any{{"replaces": 1, "title": "Replacement new slice", "repo": "acme/new-svc", "after_items": []string{"I_NEW_DEP"}}},
		})},
		{Seq: 15, ID: "M15", Type: "amend_declined", At: ts("2026-04-11T10:14:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_AMEND", "revision": 14, "reason": "Hold"})},
	}

	amendPendDir := t.TempDir()
	if _, err := metronome.ExportPendingEvents(amendEvents[:14], metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", RelatedItems: true, Key: key},
	}, filepath.Join(amendPendDir, "cases"), ""); err != nil {
		t.Fatal(err)
	}
	amendResDir := t.TempDir()
	if _, err := metronome.ExportEvents(amendEvents, metronome.Options{
		Workstream: "acme", RelatedItems: true, Key: key,
	}, filepath.Join(amendResDir, "cases"), filepath.Join(amendResDir, "decisions.json")); err != nil {
		t.Fatal(err)
	}
	pendAmendRaw, err := os.ReadFile(filepath.Join(amendPendDir, "cases", "amend-I_AMEND-seq-14.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	resAmendRaw, err := os.ReadFile(filepath.Join(amendResDir, "cases", "amend-I_AMEND-seq-14.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pendAmendRaw, resAmendRaw) {
		t.Fatalf("pending and resolved amend case bytes differed:\npending=%s\nresolved=%s", string(pendAmendRaw), string(resAmendRaw))
	}
	amendCase, err := format.ParseCase(resAmendRaw)
	if err != nil {
		t.Fatal(err)
	}
	amendSummary := evidenceByID(amendCase)[metronome.EvidenceRelatedItems].Summary
	for _, want := range []string{
		"Sibling I_NEW_DEP: Replacement dependency (status: ready; links: slice_after:I_NEW_DEP)",
		"Sibling I_NEW_REPO: Replacement repo sibling (status: executing; links: shared_pr:acme/new-svc#88, shared_repo:acme/new-svc)",
	} {
		if !strings.Contains(amendSummary, want) {
			t.Fatalf("expected amend related-items summary to contain %q, got:\n%s", want, amendSummary)
		}
	}
	for _, unwanted := range []string{
		"I_OLD_DEP",
		"I_OLD_REPO",
		"acme/old-svc",
	} {
		if strings.Contains(amendSummary, unwanted) {
			t.Fatalf("unexpected superseded slice link %q in amend related-items summary:\n%s", unwanted, amendSummary)
		}
	}
}
