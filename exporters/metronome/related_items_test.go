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
