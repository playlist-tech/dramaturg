package metronome_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
	"github.com/playlist-tech/dramaturg/internal/report"
)

func sixAskGoldenBatchJSON(t *testing.T) []byte {
	t.Helper()
	longCriteria := make([]string, 40)
	for i := range longCriteria {
		longCriteria[i] = fmt.Sprintf("%s%d", strings.Repeat("the export keeps every row ", 10), i)
	}
	rawCriteria, err := json.Marshal(longCriteria)
	if err != nil {
		t.Fatal(err)
	}
	cut := 8192
	if len(rawCriteria) <= cut {
		t.Fatalf("expected rawCriteria > 8192 bytes, got %d", len(rawCriteria))
	}
	truncatedCriteriaText := string(rawCriteria[:cut])

	batch := map[string]any{
		"schema_version": 1,
		"workstream":     "default",
		"advisor":        "advice",
		"as_of":          "2026-11-26T09:00:00Z",
		"as_of_seq":      59,
		"limits": map[string]any{
			"max_reply_bytes":        1048576,
			"max_reason_runes":       2000,
			"max_answer_runes":       2000,
			"max_missing_facts":      10,
			"max_missing_fact_runes": 200,
			"max_integrity_bytes":    16384,
			"deadline_seconds":       120,
		},
		"asks": []map[string]any{
			{
				"flag_id":           "F2",
				"token":             "v1.2fe8212244473244d31308dd3c11824f",
				"delivery":          1,
				"kind":              "answer",
				"subject":           map[string]any{"kind": "item", "id": "I1"},
				"item_id":           "I1",
				"question":          "Which rollout order?",
				"choices":           []any{},
				"owner":             "o_cb4d11d56e9e3ecf10f2e3e3",
				"raised_seq":        23,
				"raised_at":         "2026-11-26T09:00:00Z",
				"criteria_revision": 0,
				"context": []map[string]any{
					{"id": "item", "label": "Item", "data": map[string]any{"id": "I1", "ref": "ACME-1", "title": "item 1", "status": "deploying", "tier": 2}},
					{"id": "details", "label": "Item details", "missing": true},
					{"id": "criteria", "label": "Acceptance criteria of the subject", "missing": true},
					{"id": "send_backs", "label": "Earlier send-backs", "missing": true},
					{"id": "wait", "label": "Recorded wait on the item", "missing": true},
				},
				"related": []any{},
				"refs": []map[string]any{
					{"kind": "item", "ref": "ACME-1"},
					{"kind": "pull_request", "repo": "acme/app", "number": 10, "head_sha": "sha-I1.1"},
					{"kind": "deploy", "state": "needs-person", "line": "Merged · waiting for a deploy watcher"},
				},
			},
			{
				"flag_id":           "F5",
				"token":             "v1.4bc222fea087bde15d6e0d155f8d62ae",
				"delivery":          1,
				"kind":              "answer",
				"subject":           map[string]any{"kind": "item", "id": "I2"},
				"item_id":           "I2",
				"question":          "Which database?",
				"choices":           []any{},
				"owner":             "o_cb4d11d56e9e3ecf10f2e3e3",
				"raised_seq":        35,
				"raised_at":         "2026-11-26T09:00:00Z",
				"criteria_revision": 0,
				"context": []map[string]any{
					{"id": "item", "label": "Item", "data": map[string]any{"id": "I2", "ref": "ACME-2", "title": "item 2", "intent": "Let people export their records.", "status": "executing", "tier": 2, "labels": []string{"export"}}},
					{"id": "details", "label": "Item details", "text": "Exports run nightly and must finish before the morning report."},
					{"id": "criteria", "label": "Acceptance criteria of the subject", "data": []string{"records are exported"}},
					{"id": "send_backs", "label": "Earlier send-backs", "data": []map[string]any{{"revision": 25, "kind": "declined", "reason": "Split the guide into its own slice.", "at": "2026-11-26T09:00:00Z"}}},
					{"id": "wait", "label": "Recorded wait on the item", "data": map[string]any{"reason": "Waiting for the export schema review", "since": "2026-11-26T09:00:00Z", "revisit_at": "2026-11-27T09:00:00Z"}},
				},
				"related": []map[string]any{{"item_id": "I1", "ref": "ACME-1", "title": "item 1", "status": "deploying", "relation": "depends_on"}},
				"refs":    []map[string]any{{"kind": "item", "ref": "ACME-2"}},
			},
			{
				"flag_id":           "F6",
				"token":             "v1.880d429145d00af3412bb89a66e6aaed",
				"delivery":          1,
				"kind":              "answer",
				"subject":           map[string]any{"kind": "slice", "id": "I2.2"},
				"item_id":           "I2",
				"slice_id":          "I2.2",
				"question":          "Which format should the guide show?",
				"choices":           []any{},
				"owner":             "o_cb4d11d56e9e3ecf10f2e3e3",
				"raised_seq":        36,
				"raised_at":         "2026-11-26T09:00:00Z",
				"criteria_revision": 0,
				"context": []map[string]any{
					{"id": "item", "label": "Item", "data": map[string]any{"id": "I2", "ref": "ACME-2", "title": "item 2", "intent": "Let people export their records.", "status": "executing", "tier": 2, "labels": []string{"export"}}},
					{"id": "details", "label": "Item details", "text": "Exports run nightly and must finish before the morning report."},
					{"id": "criteria", "label": "Acceptance criteria of the subject", "data": []string{"usage is documented"}},
					{"id": "slice", "label": "Slice", "data": map[string]any{"id": "I2.2", "title": "Guide", "repo": "acme/docs", "status": "queued", "criteria": []string{"usage is documented"}, "approvers": 0}},
					{"id": "send_backs", "label": "Earlier send-backs", "data": []map[string]any{{"revision": 25, "kind": "declined", "reason": "Split the guide into its own slice.", "at": "2026-11-26T09:00:00Z"}}},
					{"id": "wait", "label": "Recorded wait on the item", "data": map[string]any{"reason": "Waiting for the export schema review", "since": "2026-11-26T09:00:00Z", "revisit_at": "2026-11-27T09:00:00Z"}},
					{"id": "slice_wait", "label": "Recorded wait on the slice", "data": map[string]any{"reason": "Waiting for the style guide", "since": "2026-11-26T09:00:00Z", "revisit_at": "2026-11-28T09:00:00Z"}},
				},
				"related": []map[string]any{
					{"item_id": "I1", "ref": "ACME-1", "title": "item 1", "status": "deploying", "relation": "depends_on"},
					{"item_id": "I3", "ref": "ACME-3", "title": "item 3", "status": "executing", "relation": "depends_on"},
				},
				"refs": []map[string]any{{"kind": "item", "ref": "ACME-2"}},
			},
			{
				"flag_id":             "F8",
				"token":               "v1.1b434ce54771b146a84b632e50b84921",
				"delivery":            1,
				"kind":                "answer",
				"subject":             map[string]any{"kind": "item", "id": "I3"},
				"item_id":             "I3",
				"question":            "Which compression?",
				"choices":             []any{},
				"owner":               "o_cb4d11d56e9e3ecf10f2e3e3",
				"raised_seq":          43,
				"raised_at":           "2026-11-26T09:00:00Z",
				"criteria_revision":   1,
				"criteria_revised_at": "2026-11-26T09:00:00Z",
				"context": []map[string]any{
					{"id": "item", "label": "Item", "data": map[string]any{"id": "I3", "ref": "ACME-3", "title": "item 3", "status": "executing", "tier": 2}},
					{"id": "details", "label": "Item details", "missing": true},
					{"id": "criteria", "label": "Acceptance criteria of the subject", "text": truncatedCriteriaText, "truncated": true},
					{"id": "send_backs", "label": "Earlier send-backs", "missing": true},
					{"id": "wait", "label": "Recorded wait on the item", "missing": true},
				},
				"related": []any{},
				"refs":    []map[string]any{{"kind": "item", "ref": "ACME-3"}},
			},
			{
				"flag_id":           "F9",
				"token":             "v1.5d548dd974ddd52bc1a2212410141c02",
				"delivery":          1,
				"kind":              "approve",
				"subject":           map[string]any{"kind": "item", "id": "I4"},
				"item_id":           "I4",
				"question":          "Approve the plan for item 4 (1 slices) and confirm tier 2?",
				"choices":           []map[string]any{{"id": "approve", "label": "Approve the plan"}, {"id": "send-back", "label": "Send the plan back"}},
				"owner":             "o_cb4d11d56e9e3ecf10f2e3e3",
				"raised_seq":        46,
				"raised_at":         "2026-11-26T09:00:00Z",
				"criteria_revision": 0,
				"proposal_seq":      45,
				"proposal_at":       "2026-11-26T09:00:00Z",
				"proposal_kind":     "plan",
				"context": []map[string]any{
					{"id": "item", "label": "Item", "data": map[string]any{"id": "I4", "ref": "ACME-4", "title": "item 4", "status": "planning", "tier": 2}},
					{"id": "details", "label": "Item details", "missing": true},
					{"id": "criteria", "label": "Acceptance criteria of the subject", "missing": true},
					{"id": "proposal", "label": "Proposed plan", "data": []map[string]any{{"title": "slice 1", "repo": "acme/app", "criteria": []string{}, "approvers": 1}}},
					{"id": "send_backs", "label": "Earlier send-backs", "missing": true},
					{"id": "wait", "label": "Recorded wait on the item", "missing": true},
				},
				"related": []any{},
				"refs":    []map[string]any{{"kind": "item", "ref": "ACME-4"}},
			},
			{
				"flag_id":           "F11",
				"token":             "v1.15f2699ab4c988a2a04b2a5b6c5b47b6",
				"delivery":          1,
				"kind":              "approve",
				"subject":           map[string]any{"kind": "item", "id": "I5"},
				"item_id":           "I5",
				"question":          "Approve the amend for item 5 (affected positions [1])?",
				"choices":           []map[string]any{{"id": "approve", "label": "Approve the plan"}, {"id": "send-back", "label": "Send the plan back"}},
				"owner":             "o_cb4d11d56e9e3ecf10f2e3e3",
				"raised_seq":        57,
				"raised_at":         "2026-11-26T09:00:00Z",
				"criteria_revision": 0,
				"proposal_seq":      56,
				"proposal_at":       "2026-11-26T09:00:00Z",
				"proposal_kind":     "amendment",
				"context": []map[string]any{
					{"id": "item", "label": "Item", "data": map[string]any{"id": "I5", "ref": "ACME-5", "title": "item 5", "status": "executing", "tier": 2}},
					{"id": "details", "label": "Item details", "missing": true},
					{"id": "criteria", "label": "Acceptance criteria of the subject", "missing": true},
					{"id": "amendment", "label": "Proposed amendment", "data": map[string]any{
						"affected": []int{1},
						"changes":  []map[string]any{{"decision": 2, "previous": "CSV", "answer": "JSON"}},
						"patch": []map[string]any{
							{"title": "Export JSON", "repo": "acme/app", "criteria": []string{}, "approvers": 0},
							{"title": "Validate JSON", "repo": "acme/app", "criteria": []string{}, "approvers": 0},
						},
					}},
					{"id": "send_backs", "label": "Earlier send-backs", "missing": true},
					{"id": "wait", "label": "Recorded wait on the item", "missing": true},
				},
				"related": []any{},
				"refs":    []map[string]any{{"kind": "item", "ref": "ACME-5"}},
			},
			{
				"flag_id":           "F12",
				"token":             "v1.e81c05bf154b1a9ee4a45638f9644677",
				"delivery":          1,
				"kind":              "answer",
				"subject":           map[string]any{"kind": "item", "id": "I6"},
				"item_id":           "I6",
				"question":          "Which vendor?",
				"choices":           []any{},
				"owner":             "o_cb4d11d56e9e3ecf10f2e3e3",
				"raised_seq":        59,
				"raised_at":         "2026-11-26T09:00:00Z",
				"criteria_revision": 0,
				"context": []map[string]any{
					{"id": "item", "label": "Item", "data": map[string]any{"id": "I6", "ref": "ACME-6", "title": "item 6", "status": "ready", "tier": 2}},
					{"id": "details", "label": "Item details", "missing": true},
					{"id": "criteria", "label": "Acceptance criteria of the subject", "missing": true},
					{"id": "send_backs", "label": "Earlier send-backs", "missing": true},
					{"id": "wait", "label": "Recorded wait on the item", "missing": true},
				},
				"related": []map[string]any{{"ref": "ACME-404", "reason": "not in Metronome", "relation": "depends_on"}},
				"refs":    []map[string]any{{"kind": "item", "ref": "ACME-6"}},
			},
		},
	}
	encoded, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func sixAskResolvedEvents(t *testing.T) []metronome.Event {
	t.Helper()
	baseAt := ts("2026-11-26T09:00:00Z")
	decidedAt := ts("2026-11-26T09:05:00Z")
	return []metronome.Event{
		{Seq: 1, ID: "E1", Type: "workstream_created", At: baseAt, Data: mustRawJSON(t, map[string]any{"workstream": "default"})},
		{Seq: 5, ID: "E5", Type: "item_added", At: baseAt, Data: mustRawJSON(t, map[string]any{"workstream": "default", "item_id": "I1", "ref": "ACME-1", "title": "item 1", "owner": "pat", "predicted_tier": 2})},
		{Seq: 6, ID: "E6", Type: "item_added", At: baseAt, Data: mustRawJSON(t, map[string]any{"workstream": "default", "item_id": "I2", "ref": "ACME-2", "title": "item 2", "intent": "Let people export their records.", "details": "Exports run nightly and must finish before the morning report.", "criteria": []string{"records are exported"}, "after": []string{"ACME-1"}, "labels": []string{"export"}, "owner": "pat", "predicted_tier": 2})},
		{Seq: 7, ID: "E7", Type: "item_added", At: baseAt, Data: mustRawJSON(t, map[string]any{"workstream": "default", "item_id": "I3", "ref": "ACME-3", "title": "item 3", "owner": "pat", "predicted_tier": 2})},
		{Seq: 8, ID: "E8", Type: "item_added", At: baseAt, Data: mustRawJSON(t, map[string]any{"workstream": "default", "item_id": "I4", "ref": "ACME-4", "title": "item 4", "owner": "pat", "predicted_tier": 2})},
		{Seq: 9, ID: "E9", Type: "item_added", At: baseAt, Data: mustRawJSON(t, map[string]any{"workstream": "default", "item_id": "I5", "ref": "ACME-5", "title": "item 5", "owner": "pat", "predicted_tier": 2})},
		{Seq: 10, ID: "E10", Type: "item_added", At: baseAt, Data: mustRawJSON(t, map[string]any{"workstream": "default", "item_id": "I6", "ref": "ACME-6", "title": "item 6", "after": []string{"ACME-404"}, "owner": "pat", "predicted_tier": 2})},
		{Seq: 23, ID: "E23", Type: "flag_raised", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F2", "subject": map[string]any{"kind": "item", "id": "I1"}, "ask": "answer", "question": "Which rollout order?", "owner": "pat"})},
		{Seq: 29, ID: "E29", Type: "plan_proposed", At: baseAt, Data: mustRawJSON(t, map[string]any{"item_id": "I2", "approver": "pat", "source": "hand", "slices": []map[string]any{{"title": "Export", "repo": "acme/app", "criteria": []string{"records are exported"}}, {"title": "Guide", "repo": "acme/docs", "criteria": []string{"usage is documented"}}}})},
		{Seq: 30, ID: "E30", Type: "flag_raised", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F4", "subject": map[string]any{"kind": "item", "id": "I2"}, "ask": "approve", "question": "Approve plan for item 2?", "owner": "pat"})},
		{Seq: 31, ID: "E31", Type: "flag_resolved", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F4", "answer": "plan approved", "resolution": "closed_without_answer"})},
		{Seq: 32, ID: "E32", Type: "plan_approved", At: baseAt, Data: mustRawJSON(t, map[string]any{"item_id": "I2", "revision": 29, "confirmed_tier": 2, "slice_ids": []string{"I2.1", "I2.2"}})},
		{Seq: 35, ID: "E35", Type: "flag_raised", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F5", "subject": map[string]any{"kind": "item", "id": "I2"}, "ask": "answer", "question": "Which database?", "owner": "pat"})},
		{Seq: 36, ID: "E36", Type: "flag_raised", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F6", "subject": map[string]any{"kind": "slice", "id": "I2.2"}, "ask": "answer", "question": "Which format should the guide show?", "owner": "pat"})},
		{Seq: 43, ID: "E43", Type: "flag_raised", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F8", "subject": map[string]any{"kind": "item", "id": "I3"}, "ask": "answer", "question": "Which compression?", "owner": "pat"})},
		{Seq: 44, ID: "E44", Type: "plan_started", At: baseAt, Data: mustRawJSON(t, map[string]any{"item_id": "I4"})},
		{Seq: 45, ID: "E45", Type: "plan_proposed", At: baseAt, Data: mustRawJSON(t, map[string]any{"item_id": "I4", "approver": "pat", "source": "hand", "slices": []map[string]any{{"title": "slice 1", "repo": "acme/app", "criteria": []string{}}}})},
		{Seq: 46, ID: "E46", Type: "flag_raised", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F9", "subject": map[string]any{"kind": "item", "id": "I4"}, "ask": "approve", "question": "Approve plan for item 4?", "owner": "pat"})},
		{Seq: 47, ID: "E47", Type: "plan_started", At: baseAt, Data: mustRawJSON(t, map[string]any{"item_id": "I5"})},
		{Seq: 48, ID: "E48", Type: "plan_proposed", At: baseAt, Data: mustRawJSON(t, map[string]any{"item_id": "I5", "approver": "pat", "source": "hand", "slices": []map[string]any{{"title": "Export", "repo": "acme/app"}, {"title": "Guide", "repo": "acme/docs"}}})},
		{Seq: 49, ID: "E49", Type: "flag_raised", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F10", "subject": map[string]any{"kind": "item", "id": "I5"}, "ask": "approve", "question": "Approve plan for item 5?", "owner": "pat"})},
		{Seq: 50, ID: "E50", Type: "flag_resolved", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F10", "answer": "plan approved", "resolution": "closed_without_answer"})},
		{Seq: 51, ID: "E51", Type: "plan_approved", At: baseAt, Data: mustRawJSON(t, map[string]any{"item_id": "I5", "revision": 48, "confirmed_tier": 2, "slice_ids": []string{"I5.1", "I5.2"}})},
		{Seq: 52, ID: "E52", Type: "amend_queued", At: baseAt, Data: mustRawJSON(t, map[string]any{"item_id": "I5", "affected": []int{1}, "changes": []map[string]any{{"decision": 2, "previous": "CSV", "answer": "JSON"}}})},
		{Seq: 56, ID: "E56", Type: "amend_proposed", At: baseAt, Data: mustRawJSON(t, map[string]any{"item_id": "I5", "run_id": "R2", "source": "run", "approver": "pat", "slices": []map[string]any{{"replaces": 1, "title": "Export JSON", "repo": "acme/app"}, {"title": "Validate JSON", "repo": "acme/app"}}})},
		{Seq: 57, ID: "E57", Type: "flag_raised", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F11", "subject": map[string]any{"kind": "item", "id": "I5"}, "ask": "approve", "question": "Approve amend for item 5?", "owner": "pat"})},
		{Seq: 59, ID: "E59", Type: "flag_raised", At: baseAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F12", "subject": map[string]any{"kind": "item", "id": "I6"}, "ask": "answer", "question": "Which vendor?", "owner": "pat"})},
		{Seq: 60, ID: "E60", Type: "advisor_dispatched", At: baseAt, Data: mustRawJSON(t, map[string]any{"workstream": "default", "name": "advice", "asks": []map[string]any{{"flag_id": "F2", "token": "v1.2fe8212244473244d31308dd3c11824f"}}})},
		{Seq: 61, ID: "E61", Type: "advisor_finished", At: baseAt, Data: mustRawJSON(t, map[string]any{"workstream": "default", "name": "advice", "asks": []map[string]any{{"flag_id": "F2", "token": "v1.2fe8212244473244d31308dd3c11824f"}}})},
		{Seq: 62, ID: "E62", Type: "flag_resolved", At: decidedAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F2", "answer": "Canary first, then full rollout.", "resolution": "answered"})},
		{Seq: 63, ID: "E63", Type: "flag_resolved", At: decidedAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F5", "answer": "postgres", "resolution": "answered"})},
		{Seq: 64, ID: "E64", Type: "flag_resolved", At: decidedAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F6", "answer": "JSON Lines", "resolution": "answered"})},
		{Seq: 65, ID: "E65", Type: "flag_resolved", At: decidedAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F8", "answer": "zstd", "resolution": "answered"})},
		{Seq: 66, ID: "E66", Type: "flag_resolved", At: decidedAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F9", "answer": "plan approved", "resolution": "closed_without_answer"})},
		{Seq: 67, ID: "E67", Type: "plan_approved", At: decidedAt, Data: mustRawJSON(t, map[string]any{"item_id": "I4", "revision": 45, "confirmed_tier": 2, "slice_ids": []string{"I4.1"}})},
		{Seq: 68, ID: "E68", Type: "flag_resolved", At: decidedAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F11", "answer": "closed: amend declined", "resolution": "closed_without_answer"})},
		{Seq: 69, ID: "E69", Type: "amend_declined", At: decidedAt, Data: mustRawJSON(t, map[string]any{"item_id": "I5", "revision": 56, "reason": "Split validation tests."})},
		{Seq: 70, ID: "E70", Type: "flag_resolved", At: decidedAt, Data: mustRawJSON(t, map[string]any{"flag_id": "F12", "answer": "Vendor B", "resolution": "answered"})},
	}
}

func writeFakeAdvisorRunner(t *testing.T) string {
	t.Helper()
	scriptPath := filepath.Join(t.TempDir(), "fake-runner.sh")
	script := `#!/bin/sh
set -eu
input="$(cat)"
case_block="$(printf '%s\n' "$input" | awk '/^## Case$/{flag=1; next} flag{print}')"
case_id="$(printf '%s\n' "$case_block" | sed -n 's/.*"id": *"\([^"]*\)".*/\1/p' | head -n 1)"
case_rev="$(printf '%s\n' "$case_block" | sed -n 's/.*"revision": *"\([^"]*\)".*/\1/p' | head -n 1)"

case "$case_id" in
  plan-I4)
    cat <<EOF
{"schema_version":"v1","case_id":"$case_id","case_revision":"$case_rev","verdict":"recommend","recommended_option":"approve","reason":"Single slice covers the item.","confidence":"high","missing_facts":["tier-policy: inherited defaults not in batch"]}
EOF
    ;;
  amend-I5)
    cat <<EOF
{"schema_version":"v1","case_id":"$case_id","case_revision":"$case_rev","verdict":"recommend","recommended_option":"send_back","reason":"Split validation tests.","confidence":"medium"}
EOF
    ;;
  ask-F8)
    cat <<EOF
{"schema_version":"v1","case_id":"$case_id","case_revision":"$case_rev","verdict":"abstain","reason":"The criteria are cut short.","confidence":"low","missing_facts":["criteria: expected row count"]}
EOF
    ;;
  ask-F5)
    cat <<EOF
{"schema_version":"v1","case_id":"$case_id","case_revision":"$case_rev","verdict":"recommend","recommended_answer":"postgres","reason":"Nightly export needs transactional writes.","confidence":"medium"}
EOF
    ;;
  *)
    cat <<EOF
{"schema_version":"v1","case_id":"$case_id","case_revision":"$case_rev","verdict":"abstain","reason":"Needs operator context outside batch.","confidence":"low","missing_facts":["deploy: rollout window unknown"]}
EOF
    ;;
esac
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return scriptPath
}

func adviseGoldenBatch(t *testing.T, attachmentsDir, recordFile string) []metronome.AdvisorReply {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := metronome.AdviseBatch(context.Background(), bytes.NewReader(sixAskGoldenBatchJSON(t)), &stdout, metronome.AdviseConfig{
		Runner:         writeFakeAdvisorRunner(t),
		Jobs:           3,
		Timeout:        15 * time.Second,
		AttachmentsDir: attachmentsDir,
		RecordPath:     recordFile,
		RunnerLabel:    "fake-runner",
		Stderr:         &stderr,
		Now: func() time.Time {
			return ts("2026-11-26T09:01:00Z")
		},
	})
	if err != nil {
		t.Fatalf("AdviseBatch failed: %v (stderr=%s)", err, stderr.String())
	}
	var reply struct {
		Recommendations []metronome.AdvisorReply `json:"recommendations"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &reply); err != nil {
		t.Fatalf("unmarshal reply: %v\n%s", err, stdout.Bytes())
	}
	return reply.Recommendations
}

func recordedAdvice(t *testing.T, attachmentsDir string) (map[string]backtest.Recorded, map[string]format.Case) {
	t.Helper()
	attEntries, err := os.ReadDir(attachmentsDir)
	if err != nil {
		t.Fatal(err)
	}
	recordedByCase := make(map[string]backtest.Recorded)
	snapCases := make(map[string]format.Case)
	for _, entry := range attEntries {
		if !strings.HasSuffix(entry.Name(), ".attachment.json") {
			continue
		}
		att, err := attachment.Read(filepath.Join(attachmentsDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		snapPath := filepath.Join(attachmentsDir, strings.TrimSuffix(entry.Name(), ".attachment.json")+".case.json")
		snapCase, err := format.ReadCaseFile(snapPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := att.CheckCase(snapCase); err != nil {
			t.Fatalf("CheckCase(%s): %v", entry.Name(), err)
		}
		snapCases[snapCase.ID] = snapCase
		at, err := format.ParseRFC3339DateTime(att.AssessedAt)
		if err != nil {
			t.Fatal(err)
		}
		recordedByCase[att.Advice.CaseID+"@"+att.Advice.CaseRevision] = backtest.Recorded{
			Advice:         att.Advice,
			RunID:          att.RunID,
			AssessedAt:     at,
			PlaybookIDs:    att.PlaybookIDs,
			PlaybookDigest: att.PlaybookDigest,
			Recipient:      att.RecipientDigest,
		}
	}
	return recordedByCase, snapCases
}

func scoreRecordedAdvice(t *testing.T, casesDir, decisionsPath, resultsDir string, recordedByCase map[string]backtest.Recorded) []backtest.Result {
	t.Helper()
	_, err := backtest.Run(context.Background(), backtest.Config{
		CasesDir:         casesDir,
		DecisionsFile:    decisionsPath,
		OutDir:           resultsDir,
		MatchAskedPerson: true,
		Recorded: func(c format.Case) []backtest.Recorded {
			rec, ok := recordedByCase[c.ID+"@"+c.Revision]
			if !ok {
				return nil
			}
			return []backtest.Recorded{rec}
		},
		Invoke: func(ctx context.Context, c format.Case, judge bool) (format.Advice, record.Run) {
			if !judge {
				t.Fatalf("unexpected non-judge runner call during recorded scoring for %s", c.ID)
			}
			return format.Advice{
				SchemaVersion:     format.SchemaVersionV1,
				ID:                "adv-judge",
				CaseID:            c.ID,
				CaseRevision:      c.Revision,
				Verdict:           "recommend",
				RecommendedOption: "agree",
				Reason:            "Matches.",
				Confidence:        "high",
			}, record.Run{RunID: "run-judge", AdviceValid: true}
		},
	})
	if err != nil {
		t.Fatalf("backtest.Run with MatchAskedPerson failed: %v", err)
	}
	resultList, err := report.ReadResults(resultsDir)
	if err != nil {
		t.Fatalf("report.ReadResults: %v", err)
	}
	return resultList
}

func TestAdvisorEvidenceDistinguishesCappedListsFromCutText(t *testing.T) {
	var answers, related []string
	related = append(related, `{"item_id":"I1","relation":"depends_on"}`)
	for i := 0; i < 20; i++ {
		answers = append(answers, fmt.Sprintf(`{"flag_id":"F%d","answer":"kept"}`, 30-i))
		related = append(related, fmt.Sprintf(`{"item_id":"I%d","relation":"depended_on_by"}`, 10+i))
	}
	for i := 0; i < 20; i++ {
		related = append(related, fmt.Sprintf(`{"item_id":"I%d","relation":"sibling"}`, 40+i))
	}
	kept := "[" + strings.Join(answers, ",") + "]"
	summaries := func(entries []string, relatedCut bool, answerPart string) map[string]string {
		t.Helper()
		data := fmt.Sprintf(`{"schema_version":1,"workstream":"default","asks":[{
			"flag_id":"F31","token":"v1.test","owner":"pat","kind":"answer","choices":[],
			"subject":{"kind":"item","id":"I2"},"question":"When to ship?",
			"raised_seq":100,"raised_at":"2026-11-26T09:00:00Z",
			"related":[%s],"related_truncated":%t,
			"context":[{"id":"answered_asks",%s}]
		}]}`, strings.Join(entries, ","), relatedCut, answerPart)
		batch, err := metronome.ParseAdvisorBatch(strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		c, ok, skip, err := metronome.BuildAdvisorCase(batch, batch.Asks[0])
		if err != nil || !ok {
			t.Fatalf("case skipped %q, error %v", skip, err)
		}
		out := map[string]string{}
		for _, e := range c.Evidence {
			out[e.ID] = e.Summary
		}
		return out
	}

	full := summaries(related, false, `"data":`+kept)
	if full["answered_asks"] != kept || strings.Count(full["related-items"], "\n") != 40 || strings.Contains(full["related-items"], "[shortened") {
		t.Fatalf("unexpected change to uncapped evidence: %v", full)
	}
	capped := summaries(related, true, `"truncated":true,"data":`+kept)
	if got := capped["answered_asks"]; got != kept+"\n[shortened: host omitted older answers]" {
		t.Errorf("expected retained answers and list notice, got %q", got)
	}
	const relatedNotice = "[shortened: host omitted dependents or siblings]"
	if got := capped["related-items"]; got != full["related-items"]+"\n"+relatedNotice {
		t.Errorf("expected all supplied relations and omission notice, got %q", got)
	}
	cut := summaries(nil, true, `"truncated":true,"text":"[{"`)
	if got := cut["answered_asks"]; got != "[{\n[shortened: truncated at 8192 bytes by host]" {
		t.Errorf("cut JSON prefix: %q", got)
	}
	if got := cut["related-items"]; got != relatedNotice {
		t.Errorf("empty capped list: %q", got)
	}
}

func TestAdvisorEvidenceKeepsCheckResultsAndSliceContext(t *testing.T) {
	var batch map[string]any
	if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
		t.Fatal(err)
	}
	asks := map[string]map[string]any{}
	for _, raw := range batch["asks"].([]any) {
		ask := raw.(map[string]any)
		asks[ask["flag_id"].(string)] = ask
	}
	pr := map[string]any{"kind": "pull_request", "repo": "acme/shop", "number": 7, "state": "open"}
	asks["F2"]["refs"] = []any{pr}
	asks["F6"]["related"] = []any{map[string]any{
		"item_id": "I2", "status": "executing", "slice_id": "I2.1", "slice_status": "queued", "relation": "sibling",
	}}
	asks["F6"]["context"] = json.RawMessage(`[{"id":"slice","data":{
		"id":"I2.2","position":2,"title":"Guide","after_items":["ACME-3"],
		"decisions":[{"question":"Format?","assumed":"CSV","answer":"JSON","answered_at":"2026-11-26T08:30:00Z","affects":[2]}]
	}}]`)
	asks["F9"]["context"] = json.RawMessage(`[{"id":"proposal","data":[
		{"title":"File","assumed_decisions":[{"question":"Label?","options":["Save","Export"],"assumed":"Save"}]},
		{"title":"Guide","assumed_decisions":[{"question":"Format?","assumed":"CSV","affects":[2]}]}
	]}]`)
	asks["F11"]["context"] = json.RawMessage(`[{"id":"amendment","data":{"patch":[
		{"title":"Worker","assumed_decisions":[{"question":"Queue?","assumed":"FIFO"}]}
	]}}]`)

	summaries := func() map[string]string {
		t.Helper()
		data, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := metronome.ParseAdvisorBatch(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, ask := range parsed.Asks {
			c, ok, skip, err := metronome.BuildAdvisorCase(parsed, ask)
			if err != nil || !ok {
				t.Fatalf("%s skipped %q, error %v", ask.FlagID, skip, err)
			}
			for _, ev := range c.Evidence {
				out[ask.FlagID+"/"+ev.ID] = ev.Summary
			}
		}
		return out
	}
	if got := summaries()["F2/review"]; got != "PR acme/shop#7 (open)" {
		t.Errorf("old PR evidence changed: %s", got)
	}
	for _, state := range []string{"pending", "success", "failure"} {
		pr["checks"] = state
		if got := summaries()["F2/review"]; got != "PR acme/shop#7 (open) checks="+state {
			t.Errorf("checks %q: %s", state, got)
		}
	}
	got := summaries()
	for key, want := range map[string][]string{
		"F6/related-items": {"I2", "slice I2.1", "[executing]", "slice status=queued", "sibling"},
		"F6/slice":         {"Position: 2", "After items: ACME-3", "Format?", `assumed="CSV"`, `answer="JSON"`, "2026-11-26T08:30:00Z", "affects=[2]"},
		"F9/proposal":      {"1. File", "Label?", `assumed="Save"`, `options=["Save" "Export"]`, "2. Guide", "Format?", `assumed="CSV"`, "affects=[2]"},
		"F11/proposal":     {"Worker", "Queue?", `assumed="FIFO"`},
	} {
		rest := got[key]
		for _, field := range want {
			_, tail, found := strings.Cut(rest, field)
			if !found {
				t.Errorf("%s missing or misplaced %q in %q", key, field, got[key])
				break
			}
			rest = tail
		}
	}
	if strings.Contains(got["F9/proposal"], "answer=") {
		t.Errorf("assumption presented as an answer: %s", got["F9/proposal"])
	}
}

func TestAdviseBatchSixAskGoldenJoinAndEndToEndCohortScoring(t *testing.T) {
	if got := metronome.AdvisorOwnerID("default", "pat"); got != "o_cb4d11d56e9e3ecf10f2e3e3" {
		t.Fatalf("AdvisorOwnerID(default, pat) = %q, want o_cb4d11d56e9e3ecf10f2e3e3", got)
	}

	root := t.TempDir()
	attachmentsDir := filepath.Join(root, "attachments")
	recordFile := filepath.Join(root, "runs.jsonl")

	recommendations := adviseGoldenBatch(t, attachmentsDir, recordFile)
	if len(recommendations) != 7 {
		t.Fatalf("recommendations len = %d, want 7: %+v", len(recommendations), recommendations)
	}

	wantOrder := []string{"F2", "F5", "F6", "F8", "F9", "F11", "F12"}
	byFlag := make(map[string]metronome.AdvisorReply, 7)
	for i, rec := range recommendations {
		if rec.FlagID != wantOrder[i] {
			t.Fatalf("recommendation[%d].FlagID = %q, want deterministic batch order %q", i, rec.FlagID, wantOrder[i])
		}
		byFlag[rec.FlagID] = rec
		if rec.Integrity == "" || len(rec.Integrity) > 16384 {
			t.Fatalf("flag %s integrity len = %d, want 1..16384", rec.FlagID, len(rec.Integrity))
		}
	}

	if r := byFlag["F9"]; r.Choice != "approve" || r.Abstain || r.Answer != "" || len(r.MissingFacts) != 0 || !strings.Contains(r.Reason, "inherited defaults not in batch") {
		t.Fatalf("F9 plan reply = %+v; want choice=approve, no missing_facts array, noted gaps folded into reason", r)
	}
	if r := byFlag["F11"]; r.Choice != "send-back" || r.Abstain || r.Answer != "" {
		t.Fatalf("F11 amend reply = %+v; want mapped host choice=send-back", r)
	}
	if r := byFlag["F5"]; r.Answer != "postgres" || r.Choice != "" || r.Abstain {
		t.Fatalf("F5 answer reply = %+v; want answer=postgres", r)
	}
	if r := byFlag["F8"]; !r.Abstain || len(r.MissingFacts) != 1 || r.MissingFacts[0] != "criteria: expected row count" {
		t.Fatalf("F8 abstain reply = %+v; want abstain with missing_facts", r)
	}

	cohortDir := filepath.Join(root, "cohort-cases")
	decisionsPath := filepath.Join(root, "decisions.json")
	if _, err := metronome.ExportEvents(sixAskResolvedEvents(t), metronome.Options{
		Workstream:      "default",
		DecidedSince:    "2026-11-26T09:04:00Z",
		AdvisorOwnerIDs: true,
	}, cohortDir, decisionsPath); err != nil {
		t.Fatalf("ExportEvents with AdvisorOwnerIDs: %v", err)
	}

	decBytes, err := os.ReadFile(decisionsPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decisions.Parse(decBytes); err != nil {
		t.Fatal(err)
	}

	recordedByCase, snapCases := recordedAdvice(t, attachmentsDir)
	if len(recordedByCase) != 7 {
		t.Fatalf("archived attachment count = %d, want 7 (%v)", len(recordedByCase), keysOf(recordedByCase))
	}

	f6Case := snapCases["ask-F6"]
	foundSliceWait := false
	for _, ev := range f6Case.Evidence {
		if ev.ID == "slice_wait" {
			t.Fatalf("expected slice_wait folded into structured wait role, got separate slice_wait role: %+v", ev)
		}
		if ev.ID == "wait" && strings.Contains(ev.Summary, "Waiting for the style guide") && strings.Contains(ev.Summary, "Waiting for the export schema review") {
			foundSliceWait = true
		}
	}
	if !foundSliceWait {
		t.Fatalf("expected ask-F6 wait role to include both item and slice waits, got %+v", f6Case.Evidence)
	}

	f12Case := snapCases["ask-F12"]
	foundUnresolvedRel := false
	for _, ev := range f12Case.Evidence {
		if ev.ID == "related-items" && strings.Contains(ev.Summary, "ACME-404") && strings.Contains(ev.Summary, "not in Metronome") {
			foundUnresolvedRel = true
		}
	}
	if !foundUnresolvedRel {
		t.Fatalf("expected ask-F12 related-items role to include unresolved ref ACME-404 and reason, got %+v", f12Case.Evidence)
	}

	var cohortCases []format.Case
	caseEntries, err := os.ReadDir(cohortDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ce := range caseEntries {
		c, err := format.ReadCaseFile(filepath.Join(cohortDir, ce.Name()))
		if err != nil {
			t.Fatal(err)
		}
		cohortCases = append(cohortCases, c)
	}
	if len(cohortCases) != 7 {
		t.Fatalf("cohort cases = %d, want 7", len(cohortCases))
	}

	resultList := scoreRecordedAdvice(t, cohortDir, decisionsPath, filepath.Join(root, "results"), recordedByCase)
	rep := report.BuildWith(resultList, nil, report.Options{MinCases: 1})
	if !rep.RecordedAdvice || rep.Coverage == nil || rep.Coverage.Human != 7 || rep.Coverage.Recommended.Count != 3 || rep.Coverage.Abstained != 4 || rep.Coverage.Missing != 0 || rep.Coverage.Unusable != 0 {
		t.Fatalf("unexpected coverage report: RecordedAdvice=%v Coverage=%+v", rep.RecordedAdvice, rep.Coverage)
	}
}

func TestAdviseBatchOmitsUnsupportedAsksAndRejectsAmbiguousOrStaleInputs(t *testing.T) {
	t.Run("omits_non_proposal_fixed_choices_missing_choices_and_workstream_subjects", func(t *testing.T) {
		batch := map[string]any{
			"schema_version": 1,
			"workstream":     "acme",
			"advisor":        "advice",
			"as_of":          "2026-11-26T09:00:00Z",
			"as_of_seq":      20,
			"asks": []map[string]any{
				{
					"flag_id":    "F_DEPLOY_CHOICES",
					"token":      "v1.aaaa",
					"delivery":   1,
					"kind":       "decide",
					"subject":    map[string]any{"kind": "item", "id": "I1"},
					"item_id":    "I1",
					"question":   "Deploy failed; how should we proceed?",
					"choices":    []map[string]any{{"id": "fix-forward", "label": "Fix forward"}, {"id": "hold", "label": "Hold"}},
					"owner":      "o_cb4d11d56e9e3ecf10f2e3e3",
					"raised_seq": 10,
					"raised_at":  "2026-11-26T09:00:00Z",
					"context":    []map[string]any{{"id": "item", "label": "Item", "data": map[string]any{"id": "I1", "title": "Deploy", "status": "deploying", "tier": 2}}},
				},
				{
					"flag_id":    "F_MISSING_CHOICES",
					"token":      "v1.bbbb",
					"delivery":   1,
					"kind":       "answer",
					"subject":    map[string]any{"kind": "item", "id": "I1"},
					"item_id":    "I1",
					"question":   "Choices field omitted?",
					"owner":      "o_cb4d11d56e9e3ecf10f2e3e3",
					"raised_seq": 11,
					"raised_at":  "2026-11-26T09:00:00Z",
					"context":    []map[string]any{{"id": "item", "label": "Item", "data": map[string]any{"id": "I1", "title": "Deploy", "status": "deploying", "tier": 2}}},
				},
				{
					"flag_id":    "F_WS_SUBJECT",
					"token":      "v1.cccc",
					"delivery":   1,
					"kind":       "answer",
					"subject":    map[string]any{"kind": "workstream", "id": "acme"},
					"question":   "Workstream-level ask?",
					"choices":    []any{},
					"owner":      "o_cb4d11d56e9e3ecf10f2e3e3",
					"raised_seq": 12,
					"raised_at":  "2026-11-26T09:00:00Z",
					"context":    []any{},
				},
				{
					"flag_id":      "F_BACKLOG_ONE_OPT",
					"token":        "v1.dddd",
					"delivery":     1,
					"kind":         "approve",
					"subject":      map[string]any{"kind": "item", "id": "I4"},
					"item_id":      "I4",
					"question":     "Approve backlog-authored plan?",
					"choices":      []map[string]any{{"id": "approve", "label": "Approve the plan"}},
					"owner":        "o_cb4d11d56e9e3ecf10f2e3e3",
					"raised_seq":   15,
					"raised_at":    "2026-11-26T09:00:00Z",
					"proposal_seq": 14,
					"proposal_at":  "2026-11-26T09:00:00Z",
					"context": []map[string]any{
						{"id": "item", "label": "Item", "data": map[string]any{"id": "I4", "title": "Backlog plan", "status": "planning", "tier": 1}},
						{"id": "proposal", "label": "Proposed plan", "data": []map[string]any{{"title": "Slice 1", "repo": "acme/app", "criteria": []string{}}}},
					},
				},
			},
		}
		raw, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}

		canaryRecord := filepath.Join(t.TempDir(), "should-not-exist.jsonl")
		var out, errBuf bytes.Buffer
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(raw), &out, metronome.AdviseConfig{
			Runner:  writeFakeAdvisorRunner(t),
			Timeout: 10 * time.Second,
			Stderr:  &errBuf,
			LookupEnv: func(k string) (string, bool) {
				switch k {
				case "DO_NOT_TRACK":
					return "1", true
				case "DRAMATURG_RECORD_FILE":
					return canaryRecord, true
				default:
					return os.LookupEnv(k)
				}
			},
			Now: func() time.Time { return ts("2026-11-26T09:01:00Z") },
		}); err != nil {
			t.Fatalf("AdviseBatch failed: %v", err)
		}
		if _, statErr := os.Stat(canaryRecord); !os.IsNotExist(statErr) {
			t.Fatalf("expected DO_NOT_TRACK=1 to leave canary record file unwritten, stat err=%v", statErr)
		}
		var reply struct {
			Recommendations []metronome.AdvisorReply `json:"recommendations"`
		}
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		if len(reply.Recommendations) != 1 || reply.Recommendations[0].FlagID != "F_BACKLOG_ONE_OPT" || reply.Recommendations[0].Choice != "approve" {
			t.Fatalf("expected only F_BACKLOG_ONE_OPT recommended, got %+v", reply.Recommendations)
		}
	})

	t.Run("rejects_ambiguous_proposal_without_unique_part_id", func(t *testing.T) {
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		ambiguous := batch.Asks[4]
		ambiguous.ProposalKind = ""
		ambiguous.Context = []metronome.AdvisorPart{
			{ID: "item", Label: "Item", Data: mustRawJSON(t, map[string]any{"id": "I4", "title": "item 4", "status": "planning", "tier": 2})},
		}
		if _, _, _, err := metronome.BuildAdvisorCase(batch, ambiguous); err == nil {
			t.Fatal("expected error when proposal_seq > 0 lacks proposal/amendment identity")
		}

		bothParts := batch.Asks[4]
		bothParts.Context = append(bothParts.Context, metronome.AdvisorPart{
			ID: "amendment", Label: "Proposed amendment", Missing: true,
		})
		if _, _, _, err := metronome.BuildAdvisorCase(batch, bothParts); err == nil {
			t.Fatal("expected error when both proposal and amendment parts appear on one ask")
		}
	})

	t.Run("advise_batch_refuses_run_tokens_oversized_answers_and_stale_case_revisions", func(t *testing.T) {
		noTrackEnv := func(k string) (string, bool) {
			if k == "DO_NOT_TRACK" {
				return "1", true
			}
			return os.LookupEnv(k)
		}
		var planBatch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &planBatch); err != nil {
			t.Fatal(err)
		}
		planBatch.Asks = planBatch.Asks[4:5]
		rawPlanBatch, err := json.Marshal(planBatch)
		if err != nil {
			t.Fatal(err)
		}

		writeStaticRunner := func(payload string) string {
			p := filepath.Join(t.TempDir(), "runner.sh")
			script := "#!/bin/sh\ncat >/dev/null\ncat <<'EOF'\n" + payload + "\nEOF\n"
			if err := os.WriteFile(p, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			return p
		}

		staleRunner := writeStaticRunner(`{"schema_version":"v1","id":"adv-1","case_id":"plan-I4","case_revision":"seq-10","verdict":"recommend","recommended_option":"approve","reason":"Ready.","confidence":"high"}`)
		var out bytes.Buffer
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawPlanBatch), &out, metronome.AdviseConfig{
			Runner:    staleRunner,
			Timeout:   10 * time.Second,
			LookupEnv: noTrackEnv,
			Now:       func() time.Time { return ts("2026-11-26T09:01:00Z") },
		}); err == nil {
			t.Fatal("expected AdviseBatch to refuse stale case_revision from runner")
		}

		leakRunner := writeStaticRunner(`{"schema_version":"v1","id":"adv-1","case_id":"plan-I4","case_revision":"seq-45","verdict":"recommend","recommended_option":"approve","reason":"Contains mrt_runner1_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG secret","confidence":"high"}`)
		out.Reset()
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawPlanBatch), &out, metronome.AdviseConfig{
			Runner:    leakRunner,
			Timeout:   10 * time.Second,
			LookupEnv: noTrackEnv,
			Now:       func() time.Time { return ts("2026-11-26T09:01:00Z") },
		}); err == nil {
			t.Fatal("expected AdviseBatch to reject reason containing a Metronome run token")
		}

		var answerBatch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &answerBatch); err != nil {
			t.Fatal(err)
		}
		answerBatch.Asks = answerBatch.Asks[1:2]
		rawAnswerBatch, err := json.Marshal(answerBatch)
		if err != nil {
			t.Fatal(err)
		}
		longAnsRunner := writeStaticRunner(fmt.Sprintf(`{"schema_version":"v1","id":"adv-2","case_id":"ask-F5","case_revision":"seq-35","verdict":"recommend","recommended_answer":%q,"reason":"Too long.","confidence":"low"}`, strings.Repeat("x", 2001)))
		out.Reset()
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawAnswerBatch), &out, metronome.AdviseConfig{
			Runner:    longAnsRunner,
			Timeout:   10 * time.Second,
			LookupEnv: noTrackEnv,
			Now:       func() time.Time { return ts("2026-11-26T09:01:00Z") },
		}); err == nil {
			t.Fatal("expected AdviseBatch to refuse answer longer than max_answer_runes")
		}
	})

	t.Run("advisor_owner_ids_refused_with_redact_or_hmac_key", func(t *testing.T) {
		events := sixAskResolvedEvents(t)
		if _, err := metronome.ExportEvents(events, metronome.Options{
			Redact:          true,
			AdvisorOwnerIDs: true,
		}, filepath.Join(t.TempDir(), "c1"), filepath.Join(t.TempDir(), "d1.json")); err == nil {
			t.Fatal("expected ExportEvents to reject AdvisorOwnerIDs combined with Redact")
		}
		if _, err := metronome.ExportEvents(events, metronome.Options{
			Key:             []byte("secret"),
			AdvisorOwnerIDs: true,
		}, filepath.Join(t.TempDir(), "c2"), filepath.Join(t.TempDir(), "d2.json")); err == nil {
			t.Fatal("expected ExportEvents to reject AdvisorOwnerIDs combined with Key")
		}

		pendingManifest := filepath.Join(t.TempDir(), "pending.json")
		if _, err := metronome.ExportPendingEvents(events[:len(events)-9], metronome.PendingOptions{
			AsOf:    "2026-11-26T09:02:00Z",
			Options: metronome.Options{Workstream: "default", AdvisorOwnerIDs: true},
		}, filepath.Join(t.TempDir(), "pending-cases"), pendingManifest); err != nil {
			t.Fatalf("ExportPendingEvents with AdvisorOwnerIDs: %v", err)
		}
		rawPending, err := os.ReadFile(pendingManifest)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(rawPending), `"asked_person_id": "o_cb4d11d56e9e3ecf10f2e3e3"`) {
			t.Fatalf("expected o_cb4d11d56e9e3ecf10f2e3e3 in pending manifest:\n%s", rawPending)
		}
	})

	t.Run("truncated_plan_and_amendment_parts_keep_identity_and_shortened_marker", func(t *testing.T) {
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		cutPlan := batch.Asks[4]
		cutPlan.Context = []metronome.AdvisorPart{
			{ID: "item", Label: "Item", Data: mustRawJSON(t, map[string]any{"id": "I4", "title": "item 4", "status": "planning", "tier": 2})},
			{ID: "proposal", Label: "Proposed plan", Text: `[{"title":"cut plan slice`, Truncated: true},
		}
		planCase, eligible, _, err := metronome.BuildAdvisorCase(batch, cutPlan)
		if err != nil || !eligible || planCase.ID != "plan-I4" || planCase.Revision != "seq-45" {
			t.Fatalf("truncated plan BuildAdvisorCase: id=%q rev=%q eligible=%v err=%v", planCase.ID, planCase.Revision, eligible, err)
		}
		foundShortened := false
		for _, ev := range planCase.Evidence {
			if ev.ID == "proposal" && strings.Contains(ev.Summary, "[shortened: truncated at 8192 bytes by host]") {
				foundShortened = true
			}
		}
		if !foundShortened {
			t.Fatalf("expected shortened marker on truncated proposal role: %+v", planCase.Evidence)
		}

		cutAmend := batch.Asks[5]
		cutAmend.Context = []metronome.AdvisorPart{
			{ID: "item", Label: "Item", Data: mustRawJSON(t, map[string]any{"id": "I5", "title": "item 5", "status": "executing", "tier": 2})},
			{ID: "amendment", Label: "Proposed amendment", Text: `{"affected":[1],"patch":[{"title":"cut amend`, Truncated: true},
		}
		amendCase, eligible, _, err := metronome.BuildAdvisorCase(batch, cutAmend)
		if err != nil || !eligible || amendCase.ID != "amend-I5" || amendCase.Revision != "seq-56" {
			t.Fatalf("truncated amend BuildAdvisorCase: id=%q rev=%q eligible=%v err=%v", amendCase.ID, amendCase.Revision, eligible, err)
		}
	})

	t.Run("playbook_applied_to_attachment_and_integrity_and_failed_batch_leaves_no_partial_archives", func(t *testing.T) {
		bookPath := filepath.Join(t.TempDir(), "playbook.json")
		bookJSON := `{
  "schema_version": "v1",
  "entries": [
    {
      "id": "rule-plan-v1",
      "scope": "default",
      "status": "approved",
      "approved_at": "2026-11-01T00:00:00Z",
      "decision_kinds": ["plan_approval"],
      "rule": "Approve single-slice tier 2 plans when repository and approvers are named."
    }
  ]
}`
		if err := os.WriteFile(bookPath, []byte(bookJSON), 0o600); err != nil {
			t.Fatal(err)
		}

		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Asks = batch.Asks[4:5]
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}

		attDir := filepath.Join(t.TempDir(), "att")
		var out bytes.Buffer
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &out, metronome.AdviseConfig{
			Runner:         writeFakeAdvisorRunner(t),
			PlaybookPath:   bookPath,
			AttachmentsDir: attDir,
			Timeout:        10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" {
					return "1", true
				}
				return os.LookupEnv(k)
			},
			Now: func() time.Time { return ts("2026-11-26T09:01:00Z") },
		}); err != nil {
			t.Fatalf("AdviseBatch with playbook failed: %v", err)
		}
		if strings.Contains(out.String(), `rule-plan-v1`) {
			t.Fatalf("expected raw playbook_ids omitted from reply integrity:\n%s", out.String())
		}
		if !strings.Contains(out.String(), `playbook_digest`) {
			t.Fatalf("expected playbook_digest in reply integrity:\n%s", out.String())
		}

		failRunner := filepath.Join(t.TempDir(), "fail-second.sh")
		failScript := `#!/bin/sh
set -eu
input="$(cat)"
if printf '%s' "$input" | grep -q '"id": *"amend-I5"'; then
  exit 1
fi
cat <<'EOF'
{"schema_version":"v1","case_id":"plan-I4","case_revision":"seq-45","verdict":"recommend","recommended_option":"approve","reason":"Ready.","confidence":"high"}
EOF
`
		if err := os.WriteFile(failRunner, []byte(failScript), 0o700); err != nil {
			t.Fatal(err)
		}
		var batchTwo metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batchTwo); err != nil {
			t.Fatal(err)
		}
		batchTwo.Asks = batchTwo.Asks[4:6]
		rawTwo, err := json.Marshal(batchTwo)
		if err != nil {
			t.Fatal(err)
		}
		failedAttDir := filepath.Join(t.TempDir(), "failed-att")
		var failedStdout bytes.Buffer
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawTwo), &failedStdout, metronome.AdviseConfig{
			Runner:         failRunner,
			Jobs:           1,
			AttachmentsDir: failedAttDir,
			Timeout:        10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" {
					return "1", true
				}
				return os.LookupEnv(k)
			},
			Now: func() time.Time { return ts("2026-11-26T09:01:00Z") },
		}); err == nil {
			t.Fatal("expected AdviseBatch to fail when second ask runner exits 1")
		}
		if failedStdout.Len() != 0 {
			t.Fatalf("expected empty stdout on failed batch, got %q", failedStdout.String())
		}
		if _, statErr := os.Stat(failedAttDir); !os.IsNotExist(statErr) {
			entries, _ := os.ReadDir(failedAttDir)
			if len(entries) > 0 {
				t.Fatalf("expected zero archived attachments when batch fails, got %v", entries)
			}
		}
	})

	t.Run("batch_deadline_stops_slow_runner_and_leaves_stdout_empty", func(t *testing.T) {
		slowRunner := filepath.Join(t.TempDir(), "slow-runner.sh")
		if err := os.WriteFile(slowRunner, []byte("#!/bin/sh\nsleep 3\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Limits.DeadlineSeconds = 1
		batch.Asks = batch.Asks[4:5]
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		var stdout bytes.Buffer
		err = metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &stdout, metronome.AdviseConfig{
			Runner:  slowRunner,
			Timeout: 10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" {
					return "1", true
				}
				return os.LookupEnv(k)
			},
			Now: func() time.Time { return ts("2026-11-26T09:01:00Z") },
		})
		if err == nil {
			t.Fatal("expected AdviseBatch to fail when batch deadline_seconds expires")
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout on deadline timeout, got %q", stdout.String())
		}
	})

	t.Run("context_cancellation_between_asks_fails_batch_and_leaves_no_partial_outputs", func(t *testing.T) {
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Asks = batch.Asks[4:6]
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		var nowCalls int
		attDir := filepath.Join(t.TempDir(), "att")
		var stdout bytes.Buffer
		err = metronome.AdviseBatch(ctx, bytes.NewReader(rawBatch), &stdout, metronome.AdviseConfig{
			Runner:         writeFakeAdvisorRunner(t),
			Jobs:           1,
			AttachmentsDir: attDir,
			Timeout:        10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" {
					return "1", true
				}
				return os.LookupEnv(k)
			},
			Now: func() time.Time {
				nowCalls++
				if nowCalls == 2 {
					cancel(context.DeadlineExceeded)
				}
				return ts("2026-11-26T09:01:00Z")
			},
		})
		if err == nil {
			t.Fatalf("expected AdviseBatch to fail when context cancels between asks, got stdout %q", stdout.String())
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout on cancelled batch, got %q", stdout.String())
		}
		if entries, readErr := os.ReadDir(attDir); readErr == nil && len(entries) > 0 {
			t.Fatalf("expected no partial archived files on cancelled batch, got %v", entries)
		}
	})

	t.Run("non_clean_slug_workstream_and_ids_join_between_advise_and_advisor_owner_ids_exports", func(t *testing.T) {
		ws := "acme..test"
		rawEvents, err := json.Marshal(sixAskResolvedEvents(t))
		if err != nil {
			t.Fatal(err)
		}
		replaced := strings.ReplaceAll(string(rawEvents), `"default"`, `"`+ws+`"`)
		var wsEvents []metronome.Event
		if err := json.Unmarshal([]byte(replaced), &wsEvents); err != nil {
			t.Fatal(err)
		}

		ownerDigest := metronome.AdvisorOwnerID(ws, "pat")
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Workstream = ws
		batch.Asks = batch.Asks[0:1]
		batch.Asks[0].Owner = ownerDigest
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}

		attDir := filepath.Join(t.TempDir(), "att")
		var advOut bytes.Buffer
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &advOut, metronome.AdviseConfig{
			Runner:         writeFakeAdvisorRunner(t),
			AttachmentsDir: attDir,
			Timeout:        10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" {
					return "1", true
				}
				return os.LookupEnv(k)
			},
			Now: func() time.Time { return ts("2026-11-26T09:01:00Z") },
		}); err != nil {
			t.Fatalf("AdviseBatch on %s failed: %v", ws, err)
		}

		p1 := filepath.Join(t.TempDir(), "p1.json")
		p2 := filepath.Join(t.TempDir(), "p2.json")
		for i, p := range []string{p1, p2} {
			if _, err := metronome.ExportPendingEvents(wsEvents[:len(wsEvents)-9], metronome.PendingOptions{
				AsOf:    "2026-11-26T09:02:00Z",
				Options: metronome.Options{Workstream: ws, AdvisorOwnerIDs: true},
			}, filepath.Join(t.TempDir(), fmt.Sprintf("pc-%d", i)), p); err != nil {
				t.Fatalf("ExportPendingEvents %d: %v", i, err)
			}
		}
		b1, _ := os.ReadFile(p1)
		b2, _ := os.ReadFile(p2)
		if !bytes.Equal(b1, b2) {
			t.Fatalf("expected deterministic pending export for non-clean slug workstream:\n%s\nvs\n%s", b1, b2)
		}

		attFiles, err := filepath.Glob(filepath.Join(attDir, "*.attachment.json"))
		if err != nil || len(attFiles) != 1 {
			t.Fatalf("expected 1 attachment file, got %v (err=%v)", attFiles, err)
		}
		att, err := attachment.Read(attFiles[0])
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b1), `"scope": "`+att.Scope+`"`) {
			t.Fatalf("expected pending manifest scope to match advisor scope %q:\n%s", att.Scope, b1)
		}
	})

	t.Run("stdout_or_mid_archive_failure_rolls_back_archived_pairs", func(t *testing.T) {
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Asks = batch.Asks[4:6]
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		attDir := filepath.Join(t.TempDir(), "att")
		err = metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), failingAdviseWriter{}, metronome.AdviseConfig{
			Runner:         writeFakeAdvisorRunner(t),
			AttachmentsDir: attDir,
			Timeout:        10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" {
					return "1", true
				}
				return os.LookupEnv(k)
			},
			Now: func() time.Time { return ts("2026-11-26T09:01:00Z") },
		})
		if err == nil {
			t.Fatal("expected AdviseBatch to return stdout write error")
		}
		entries, readErr := os.ReadDir(attDir)
		if readErr == nil && len(entries) != 0 {
			t.Fatalf("expected archived pairs rolled back on stdout write failure, got %d entries", len(entries))
		}
	})

	t.Run("integrity_omits_raw_playbook_ids_and_opaques_runner_advice_id", func(t *testing.T) {
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Asks = batch.Asks[4:5]
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		secretIDRunner := filepath.Join(t.TempDir(), "secret-id.sh")
		script := `#!/bin/sh
cat >/dev/null
cat <<'EOF'
{"schema_version":"v1","id":"confidential sentence for review","case_id":"plan-I4","case_revision":"seq-45","verdict":"recommend","recommended_option":"approve","reason":"Ready.","confidence":"high"}
EOF
`
		if err := os.WriteFile(secretIDRunner, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &out, metronome.AdviseConfig{
			Runner:  secretIDRunner,
			Timeout: 10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" {
					return "1", true
				}
				return os.LookupEnv(k)
			},
			Now: func() time.Time { return ts("2026-11-26T09:01:00Z") },
		}); err != nil {
			t.Fatalf("AdviseBatch failed: %v", err)
		}
		if strings.Contains(out.String(), "confidential sentence for review") {
			t.Fatalf("raw runner advice.id leaked into integrity:\n%s", out.String())
		}
	})

	t.Run("record_path_and_env_refused_when_colliding_with_playbook_or_attachments_dir_including_hardlink", func(t *testing.T) {
		dir := t.TempDir()
		bookPath := filepath.Join(dir, "book.json")
		bookPayload := `{"schema_version":"v1","entries":[]}`
		if err := os.WriteFile(bookPath, []byte(bookPayload), 0o600); err != nil {
			t.Fatal(err)
		}
		hardlinkBook := filepath.Join(dir, "book-link.json")
		if err := os.Link(bookPath, hardlinkBook); err != nil {
			t.Fatal(err)
		}

		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Asks = batch.Asks[4:5]
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		runner := writeFakeAdvisorRunner(t)

		var out bytes.Buffer
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &out, metronome.AdviseConfig{
			Runner:       runner,
			PlaybookPath: bookPath,
			RecordPath:   bookPath,
			Timeout:      10 * time.Second,
			LookupEnv:    func(string) (string, bool) { return "", false },
		}); err == nil {
			t.Fatal("expected error when RecordPath equals PlaybookPath")
		}

		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &out, metronome.AdviseConfig{
			Runner:       runner,
			PlaybookPath: bookPath,
			Timeout:      10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DRAMATURG_RECORD_FILE" {
					return hardlinkBook, true
				}
				return "", false
			},
		}); err == nil {
			t.Fatal("expected error when DRAMATURG_RECORD_FILE points to same inode as PlaybookPath")
		}

		afterBook, err := os.ReadFile(bookPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(afterBook) != bookPayload {
			t.Fatalf("playbook file was modified: %q", string(afterBook))
		}

		attDir := filepath.Join(dir, "attachments")
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &out, metronome.AdviseConfig{
			Runner:         runner,
			AttachmentsDir: attDir,
			Timeout:        10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DRAMATURG_RECORD_FILE" {
					return filepath.Join(attDir, "runs.jsonl"), true
				}
				return "", false
			},
		}); err == nil {
			t.Fatal("expected error when DRAMATURG_RECORD_FILE sits inside AttachmentsDir")
		}
	})

	t.Run("empty_and_omitted_batches_still_enforce_max_reply_bytes", func(t *testing.T) {
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Limits.MaxReplyBytes = 8
		batch.Asks = batch.Asks[0:1]
		fixed := []metronome.AdvisorChoice{{ID: "hold", Label: "Hold"}}
		batch.Asks[0].Choices = &fixed
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &out, metronome.AdviseConfig{
			Runner:  writeFakeAdvisorRunner(t),
			Timeout: 10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" {
					return "1", true
				}
				return os.LookupEnv(k)
			},
		}); err == nil || out.Len() != 0 {
			t.Fatalf("expected error and empty stdout when omitted-batch reply exceeds max_reply_bytes=8, got err=%v out=%q", err, out.String())
		}
	})

	t.Run("runner_workdir_captures_usage_tokens_zero_cost_and_cleans_up_temp_dir", func(t *testing.T) {
		cwd := t.TempDir()
		t.Chdir(cwd)
		workDirLog := filepath.Join(cwd, "workdirs.txt")
		runnerScript := fmt.Sprintf(`#!/bin/sh
set -eu
cat >/dev/null
if [ -z "${DRAMATURG_USAGE_FILE:-}" ] || [ -z "${DRAMATURG_ADVICE_FILE:-}" ] || [ -z "${DRAMATURG_CASE_FILE:-}" ]; then
  echo "missing workdir env vars" >&2
  exit 1
fi
dirname "$DRAMATURG_USAGE_FILE" >> %q
printf '{"input_tokens":5,"output_tokens":3,"cost_usd":0}\n' > "$DRAMATURG_USAGE_FILE"
if [ "${FAIL_AFTER_USAGE:-0}" = "1" ]; then
  exit 1
fi
printf '{"schema_version":"v1","case_id":"plan-I4","case_revision":"seq-45","verdict":"recommend","recommended_option":"approve","reason":"Ready.","confidence":"high"}\n' > "$DRAMATURG_ADVICE_FILE"
`, workDirLog)
		if err := os.WriteFile(filepath.Join(cwd, "rel-runner.sh"), []byte(runnerScript), 0o700); err != nil {
			t.Fatal(err)
		}

		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Asks = batch.Asks[4:5]
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}

		recordPath := filepath.Join(cwd, "runs.jsonl")
		var out bytes.Buffer
		err = metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &out, metronome.AdviseConfig{
			Runner:     "./rel-runner.sh",
			RecordPath: recordPath,
			Timeout:    10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" || k == "DRAMATURG_TELEMETRY" {
					return "", false
				}
				return os.LookupEnv(k)
			},
			Now: func() time.Time { return ts("2026-11-26T09:01:00Z") },
		})
		if err != nil {
			t.Fatalf("AdviseBatch with relative workdir runner failed: %v", err)
		}

		err = metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), &out, metronome.AdviseConfig{
			Runner:     "./rel-runner.sh",
			RecordPath: recordPath,
			PassEnv:    []string{"FAIL_AFTER_USAGE"},
			Timeout:    10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				switch k {
				case "FAIL_AFTER_USAGE":
					return "1", true
				case "DO_NOT_TRACK", "DRAMATURG_TELEMETRY":
					return "", false
				default:
					return os.LookupEnv(k)
				}
			},
			Now: func() time.Time { return ts("2026-11-26T09:02:00Z") },
		})
		if err == nil {
			t.Fatal("expected failing runner attempt to return error")
		}

		runs, err := record.Read(recordPath)
		if err != nil {
			t.Fatalf("record.Read: %v", err)
		}
		if len(runs) != 2 {
			t.Fatalf("expected 2 run records (success + failed), got %d", len(runs))
		}
		for i, r := range runs {
			if r.InputTokens == nil || *r.InputTokens != 5 || r.OutputTokens == nil || *r.OutputTokens != 3 || r.CostUSD == nil || *r.CostUSD != 0 {
				t.Fatalf("run[%d] usage = (%v, %v, %v), want (5, 3, 0)", i, r.InputTokens, r.OutputTokens, r.CostUSD)
			}
		}

		loggedDirs, err := os.ReadFile(workDirLog)
		if err != nil {
			t.Fatalf("read workdir log: %v", err)
		}
		dirs := strings.Split(strings.TrimSpace(string(loggedDirs)), "\n")
		if len(dirs) != 2 || dirs[0] == dirs[1] {
			t.Fatalf("expected 2 unique per-attempt temp workdirs, got %v", dirs)
		}
		for _, d := range dirs {
			if _, statErr := os.Stat(d); !os.IsNotExist(statErr) {
				t.Fatalf("expected temp workdir %s cleaned up, stat err=%v", d, statErr)
			}
		}
	})

	t.Run("undelivered_sibling_or_stdout_failure_records_output_failed_not_advice", func(t *testing.T) {
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		batch.Asks = batch.Asks[4:6]
		rawBatch, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}

		recordPath := filepath.Join(t.TempDir(), "runs.jsonl")
		err = metronome.AdviseBatch(context.Background(), bytes.NewReader(rawBatch), failingAdviseWriter{}, metronome.AdviseConfig{
			Runner:     writeFakeAdvisorRunner(t),
			RecordPath: recordPath,
			Jobs:       1,
			Timeout:    10 * time.Second,
			LookupEnv: func(k string) (string, bool) {
				if k == "DO_NOT_TRACK" || k == "DRAMATURG_TELEMETRY" {
					return "", false
				}
				return os.LookupEnv(k)
			},
			Now: func() time.Time { return ts("2026-11-26T09:01:00Z") },
		})
		if err == nil {
			t.Fatal("expected stdout write error")
		}
		runs, err := record.Read(recordPath)
		if err != nil {
			t.Fatalf("record.Read: %v", err)
		}
		if len(runs) != 2 {
			t.Fatalf("expected 2 run records, got %d", len(runs))
		}
		for i, r := range runs {
			if r.Outcome != record.OutcomeOutputFailed {
				t.Fatalf("runs[%d].Outcome = %q, want %q when batch output was not delivered", i, r.Outcome, record.OutcomeOutputFailed)
			}
		}
	})

	t.Run("extra_context_parts_with_colliding_ids_do_not_fail_case_validation", func(t *testing.T) {
		var batch metronome.AdvisorBatch
		if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
			t.Fatal(err)
		}
		ask := batch.Asks[0]
		ask.Context = append(slices.Clone(ask.Context),
			metronome.AdvisorPart{ID: "review", Label: "Host review note", Text: "First extra review part."},
			metronome.AdvisorPart{ID: "review", Label: "Second review note", Text: "Duplicate extra review part."},
		)
		c, eligible, _, err := metronome.BuildAdvisorCase(batch, ask)
		if err != nil || !eligible {
			t.Fatalf("BuildAdvisorCase with colliding extra part IDs failed: eligible=%v err=%v", eligible, err)
		}
		seen := map[string]bool{}
		for _, ev := range c.Evidence {
			if seen[ev.ID] {
				t.Fatalf("duplicate evidence ID %q in built case", ev.ID)
			}
			seen[ev.ID] = true
		}
	})
}

type failingAdviseWriter struct{}

func (failingAdviseWriter) Write([]byte) (int, error) {
	return 0, errors.New("broken stdout pipe")
}
