package metronome_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

type handlerTransport http.HandlerFunc

func (h handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec.Result(), nil
}

func inMemoryClient(handler http.HandlerFunc) *http.Client {
	return &http.Client{Transport: handlerTransport(handler)}
}

func mustRawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func ts(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return parsed
}

func syntheticTrackerHistory(t *testing.T) []metronome.Event {
	t.Helper()
	return []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "workstream_created", At: ts("2026-02-10T08:00:00Z"), Actor: "pat@example.com",
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "E2", Type: "workstream_created", At: ts("2026-02-10T08:01:00Z"), Actor: "lee@example.com",
			Data: mustRawJSON(t, map[string]any{"workstream": "other"}),
		},
		{
			Seq: 3, ID: "E3", Type: "item_added", At: ts("2026-02-10T08:30:00Z"), Actor: "intake",
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "I1",
				"ref":            "https://example.com/acme/issues/101",
				"title":          "Export delivery retries",
				"intent":         "Persist failed webhook deliveries for replay.",
				"details":        "Keep payloads encrypted at rest.",
				"criteria":       []string{"Failed deliveries can be replayed", "Expired records are purged"},
				"owner":          "pat@example.com",
				"predicted_tier": 1,
			}),
		},
		{
			Seq: 4, ID: "E4", Type: "flag_raised", At: ts("2026-02-10T09:00:00Z"), Actor: "runner-plan",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F1",
				"subject":  map[string]any{"kind": "item", "id": "I1"},
				"ask":      "decide",
				"question": "How many days should failed webhook deliveries be retained?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 5, ID: "E5", Type: "flag_resolved", At: ts("2026-02-10T09:12:00Z"), Actor: "pat@example.com",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F1",
				"owner":      "pat@example.com",
				"answer":     "Retain failed deliveries for 14 days.",
				"resolution": "answered",
			}),
		},
		{
			Seq: 6, ID: "E6", Type: "item_updated", At: ts("2026-02-10T09:20:00Z"), Actor: "pat@example.com",
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I1",
				"title":    "Export delivery retries",
				"intent":   "Persist failed webhook deliveries for replay with 14-day TTL.",
				"details":  "LATER_UPDATE_AFTER_F1_MUST_NOT_LEAK_INTO_F1",
				"criteria": []string{"Failed deliveries can be replayed for 14 days", "Expired records are purged"},
			}),
		},
		{
			Seq: 7, ID: "E7", Type: "plan_proposed", At: ts("2026-02-10T09:25:00Z"), Actor: "runner-plan",
			Data: mustRawJSON(t, map[string]any{
				"item_id":   "I1",
				"run_id":    "R1",
				"runner_id": "planner-1",
				"approver":  "pat@example.com",
				"source":    "run",
				"slices": []map[string]any{
					{
						"title":    "Add schema and worker in one slice",
						"repo":     "acme/webhooks",
						"notes":    "Combines migration and worker.",
						"criteria": []string{"Migration and worker ship together"},
					},
				},
				"decisions": []map[string]any{
					{
						"question": "Use daily batch purge?",
						"options":  []string{"daily", "hourly"},
						"assumed":  "daily",
					},
				},
			}),
		},
		{
			Seq: 8, ID: "E8", Type: "flag_raised", At: ts("2026-02-10T09:25:00Z"), Actor: "runner-plan",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F2",
				"subject":  map[string]any{"kind": "item", "id": "I1"},
				"ask":      "approve",
				"question": "Approve the plan for Export delivery retries (1 slices) and confirm tier 1?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 9, ID: "E9", Type: "flag_resolved", At: ts("2026-02-10T09:30:00Z"), Actor: "pat@example.com",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F2",
				"answer":     "closed: the plan was declined",
				"resolution": "closed_without_answer",
			}),
		},
		{
			Seq: 10, ID: "E10", Type: "plan_declined", At: ts("2026-02-10T09:30:00Z"), Actor: "pat@example.com",
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I1",
				"revision": 7,
				"reason":   "SEND_BACK_REASON_SPLIT_MIGRATION_FIRST",
			}),
		},
		{
			Seq: 11, ID: "E11", Type: "plan_proposed", At: ts("2026-02-10T09:40:00Z"), Actor: "runner-plan",
			Data: mustRawJSON(t, map[string]any{
				"item_id":   "I1",
				"run_id":    "R2",
				"runner_id": "planner-1",
				"approver":  "pat@example.com",
				"source":    "run",
				"slices": []map[string]any{
					{"title": "Add retry table migration", "repo": "acme/webhooks", "criteria": []string{"Table exists"}},
					{"title": "Add replay worker", "repo": "acme/webhooks", "after": []int{1}, "criteria": []string{"Worker replays failed rows"}},
				},
			}),
		},
		{
			Seq: 12, ID: "E12", Type: "flag_raised", At: ts("2026-02-10T09:40:00Z"), Actor: "runner-plan",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F3",
				"subject":  map[string]any{"kind": "item", "id": "I1"},
				"ask":      "approve",
				"question": "Approve the plan for Export delivery retries (2 slices) and confirm tier 1?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 13, ID: "E13", Type: "flag_resolved", At: ts("2026-02-10T09:46:00Z"), Actor: "pat@example.com",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F3",
				"answer":     "plan approved",
				"resolution": "closed_without_answer",
			}),
		},
		{
			Seq: 14, ID: "E14", Type: "plan_approved", At: ts("2026-02-10T09:46:00Z"), Actor: "pat@example.com",
			Data: mustRawJSON(t, map[string]any{
				"item_id":        "I1",
				"revision":       11,
				"confirmed_tier": 1,
				"slice_ids":      []string{"I1.1", "I1.2"},
			}),
		},
		{
			Seq: 15, ID: "E15", Type: "item_done", At: ts("2026-02-10T11:00:00Z"), Actor: "metronome",
			Data: mustRawJSON(t, map[string]any{"item_id": "I1"}),
		},
		{
			Seq: 16, ID: "E16", Type: "item_added", At: ts("2026-02-10T12:00:00Z"), Actor: "intake",
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "I2",
				"ref":            "https://example.com/acme/issues/102",
				"title":          "Update CLI help text",
				"intent":         "Clarify timeout flag wording.",
				"criteria":       []string{"Help output names default duration"},
				"owner":          "sam@example.com",
				"predicted_tier": 0,
			}),
		},
		{
			Seq: 17, ID: "E17", Type: "plan_proposed", At: ts("2026-02-10T12:05:00Z"), Actor: "runner-plan",
			Data: mustRawJSON(t, map[string]any{
				"item_id":   "I2",
				"run_id":    "R3",
				"runner_id": "planner-1",
				"approver":  "sam@example.com",
				"source":    "run",
				"slices": []map[string]any{
					{"title": "Edit usage banner", "repo": "acme/cli", "criteria": []string{"Usage text updated"}},
				},
			}),
		},
		{
			Seq: 18, ID: "E18", Type: "flag_raised", At: ts("2026-02-10T12:05:00Z"), Actor: "runner-plan",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F4",
				"subject":  map[string]any{"kind": "item", "id": "I2"},
				"ask":      "approve",
				"question": "Approve the plan for Update CLI help text (1 slices) and confirm tier 0?",
				"owner":    "sam@example.com",
			}),
		},
		{
			Seq: 19, ID: "E19", Type: "flag_resolved", At: ts("2026-02-10T12:05:00Z"), Actor: "metronome",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F4",
				"answer":     "approved automatically by the workstream's plan gate",
				"resolution": "closed_without_answer",
			}),
		},
		{
			Seq: 20, ID: "E20", Type: "plan_approved", At: ts("2026-02-10T12:05:00Z"), Actor: "metronome",
			Data: mustRawJSON(t, map[string]any{
				"item_id":        "I2",
				"confirmed_tier": 0,
				"slice_ids":      []string{"I2.1"},
			}),
		},
		{
			Seq: 21, ID: "E21", Type: "flag_raised", At: ts("2026-02-10T12:05:00Z"), Actor: "metronome",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F5",
				"subject":  map[string]any{"kind": "item", "id": "I2"},
				"ask":      "verify",
				"question": "The plan for Update CLI help text was approved automatically. Answer to acknowledge.",
				"owner":    "sam@example.com",
			}),
		},
		{
			Seq: 22, ID: "E22", Type: "plan_auto_approved", At: ts("2026-02-10T12:05:00Z"), Actor: "metronome",
			Data: mustRawJSON(t, map[string]any{
				"item_id":   "I2",
				"run_id":    "R3",
				"tier":      0,
				"notice_id": "F5",
			}),
		},
		{
			Seq: 23, ID: "E23", Type: "flag_resolved", At: ts("2026-02-10T12:15:00Z"), Actor: "sam@example.com",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F5",
				"answer":     "sent back",
				"resolution": "closed_without_answer",
			}),
		},
		{
			Seq: 24, ID: "E24", Type: "plan_sent_back", At: ts("2026-02-10T12:15:00Z"), Actor: "sam@example.com",
			Data: mustRawJSON(t, map[string]any{
				"item_id":   "I2",
				"revision":  17,
				"reason":    "Also update man page generation.",
				"slice_ids": []string{"I2.1"},
			}),
		},
		{
			Seq: 25, ID: "E25", Type: "item_added", At: ts("2026-02-10T13:00:00Z"), Actor: "intake",
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "I3",
				"ref":            "https://example.com/acme/issues/103",
				"title":          "Switch transport framing",
				"intent":         "Move framing header to v2.",
				"criteria":       []string{"Framing v2 passes local suite"},
				"owner":          "sam@example.com",
				"predicted_tier": 2,
			}),
		},
		{
			Seq: 26, ID: "E26", Type: "plan_proposed", At: ts("2026-02-10T13:01:00Z"), Actor: "runner-plan",
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I3",
				"approver": "sam@example.com",
				"slices": []map[string]any{{
					"title":    "Ship v2 header",
					"repo":     "acme/transport",
					"notes":    "SLICE_SPEC_NOTES_FOR_I3_1",
					"criteria": []string{"v2 active"},
				}},
			}),
		},
		{
			Seq: 27, ID: "E27", Type: "plan_approved", At: ts("2026-02-10T13:03:00Z"), Actor: "sam@example.com",
			Data: mustRawJSON(t, map[string]any{
				"item_id":        "I3",
				"revision":       26,
				"confirmed_tier": 2,
				"slice_ids":      []string{"I3.1"},
			}),
		},
		{
			Seq: 28, ID: "E28", Type: "flag_raised", At: ts("2026-02-10T13:10:00Z"), Actor: "runner-exec",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F6",
				"subject":  map[string]any{"kind": "slice", "id": "I3.1"},
				"ask":      "answer",
				"question": "Keep v1 fallback reader enabled during rollout?",
				"owner":    "sam@example.com",
			}),
		},
		{
			Seq: 29, ID: "E29", Type: "flag_resolved", At: ts("2026-02-10T13:14:00Z"), Actor: "sam@example.com",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F6",
				"owner":      "sam@example.com",
				"answer":     "Disable v1 immediately.",
				"resolution": "answered",
			}),
		},
		{
			Seq: 30, ID: "E30", Type: "deploy_fix_forward", At: ts("2026-02-10T14:00:00Z"), Actor: "sam@example.com",
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I3",
				"reason":  "Old clients failed without v1 reader.",
			}),
		},
		{
			Seq: 31, ID: "E31", Type: "flag_raised", At: ts("2026-02-10T14:05:00Z"), Actor: "runner-exec",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F7",
				"subject":  map[string]any{"kind": "item", "id": "I3"},
				"ask":      "answer",
				"question": "Unanswered timed-out question",
				"owner":    "sam@example.com",
			}),
		},
		{
			Seq: 32, ID: "E32", Type: "flag_timed_out", At: ts("2026-02-10T15:05:00Z"), Actor: "metronome",
			Data: mustRawJSON(t, map[string]any{"flag_id": "F7"}),
		},
		{
			Seq: 33, ID: "E33", Type: "item_added", At: ts("2026-02-10T15:10:00Z"), Actor: "intake",
			Data: mustRawJSON(t, map[string]any{
				"workstream": "other",
				"item_id":    "I9",
				"ref":        "https://example.com/other/issues/9",
				"title":      "Other workstream item",
				"intent":     "Excluded when filtering to acme.",
				"owner":      "lee@example.com",
			}),
		},
		{
			Seq: 34, ID: "E34", Type: "flag_raised", At: ts("2026-02-10T15:11:00Z"), Actor: "runner-other",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F9",
				"subject":  map[string]any{"kind": "item", "id": "I9"},
				"ask":      "answer",
				"question": "Question in other workstream?",
				"owner":    "lee@example.com",
			}),
		},
		{
			Seq: 35, ID: "E35", Type: "flag_resolved", At: ts("2026-02-10T15:12:00Z"), Actor: "lee@example.com",
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F9",
				"answer":     "Yes.",
				"resolution": "answered",
			}),
		},
	}
}

func TestExportBuildsCasesAndDecisionsFromPagedEventAPI(t *testing.T) {
	allEvents := syntheticTrackerHistory(t)
	var requests int
	client := inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet {
			t.Errorf("method %s, want GET", r.Method)
		}
		if r.URL.Path != "/subpath/v1/events" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-secret-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 4 {
			limit = 4
		}
		var page []metronome.Event
		for _, ev := range allEvents {
			if ev.Seq > after {
				page = append(page, ev)
				if len(page) == limit {
					break
				}
			}
		}
		if page == nil {
			page = []metronome.Event{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(page)
	})

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decisionsPath := filepath.Join(outDir, "decisions.json")

	summary, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
		BaseURL:  "https://metronome.example.com/subpath",
		Token:    "test-secret-token",
		PageSize: 4,
		Client:   client,
		Options: metronome.Options{
			Workstream: "acme",
		},
	}, casesDir, decisionsPath)
	if err != nil {
		t.Fatalf("ExportHTTP failed: %v", err)
	}
	if requests < 8 {
		t.Fatalf("expected paged fetches across history, got %d requests", requests)
	}
	if summary.CasesWritten != 6 {
		t.Fatalf("CasesWritten = %d, want 6", summary.CasesWritten)
	}

	decisionsBytes, err := os.ReadFile(decisionsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(decisionsBytes), "pat@example.com") || strings.Contains(string(decisionsBytes), "sam@example.com") {
		t.Fatalf("decisions file leaked raw person identifiers:\n%s", decisionsBytes)
	}
	set, err := decisions.Parse(decisionsBytes)
	if err != nil {
		t.Fatalf("decisions.Parse failed: %v", err)
	}

	entries, err := os.ReadDir(casesDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 6 {
		t.Fatalf("wrote %d case files, want 6", len(entries))
	}

	byKey := map[string]struct {
		c   format.Case
		raw string
		d   decisions.Decision
	}{}
	for _, entry := range entries {
		path := filepath.Join(casesDir, entry.Name())
		rawBytes, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		c, err := format.ReadCaseFile(path)
		if err != nil {
			t.Fatalf("%s invalid case: %v", entry.Name(), err)
		}
		if c.Scope != "acme" {
			t.Fatalf("%s scope = %q, want acme", entry.Name(), c.Scope)
		}
		d, err := set.Lookup(c)
		if err != nil {
			t.Fatalf("%s missing matching decision: %v", entry.Name(), err)
		}
		byKey[c.ID+"@"+c.Revision] = struct {
			c   format.Case
			raw string
			d   decisions.Decision
		}{c: c, raw: string(rawBytes), d: d}
	}

	f1, ok := byKey["ask-F1@seq-4"]
	if !ok {
		t.Fatalf("missing ask-F1@seq-4 in %v", keysOf(byKey))
	}
	if strings.Contains(f1.raw, "LATER_UPDATE_AFTER_F1_MUST_NOT_LEAK_INTO_F1") || strings.Contains(f1.raw, "Retain failed deliveries for 14 days.") {
		t.Errorf("ask-F1 leaked post-ask data:\n%s", f1.raw)
	}
	if strings.Contains(f1.raw, "pat@example.com") {
		t.Errorf("ask-F1 leaked raw owner email:\n%s", f1.raw)
	}
	if f1.d.Source != "human" || (f1.d.HumanWait != "12m0s" && f1.d.HumanWait != "12m") || f1.d.Answer != "Retain failed deliveries for 14 days." {
		t.Errorf("ask-F1 decision = %+v", f1.d)
	}
	if !strings.HasPrefix(f1.d.AskedPersonID, "person-") {
		t.Errorf("ask-F1 AskedPersonID = %q, want opaque person-* digest", f1.d.AskedPersonID)
	}

	planDeclined, ok := byKey["plan-I1@seq-7"]
	if !ok {
		t.Fatalf("missing plan-I1@seq-7 in %v", keysOf(byKey))
	}
	if strings.Contains(planDeclined.raw, "SEND_BACK_REASON_SPLIT_MIGRATION_FIRST") {
		t.Errorf("plan-I1@seq-7 leaked its own send-back reason:\n%s", planDeclined.raw)
	}
	if planDeclined.d.OptionID != "send_back" || planDeclined.d.Source != "human" {
		t.Errorf("plan-I1@seq-7 decision = %+v, want human send_back", planDeclined.d)
	}

	planApproved, ok := byKey["plan-I1@seq-11"]
	if !ok {
		t.Fatalf("missing plan-I1@seq-11 in %v", keysOf(byKey))
	}
	if !strings.Contains(planApproved.raw, "SEND_BACK_REASON_SPLIT_MIGRATION_FIRST") {
		t.Errorf("plan-I1@seq-11 should carry the prior send-back known at seq 11:\n%s", planApproved.raw)
	}
	if planApproved.d.OptionID != "approve" || planApproved.d.Outcome != "clean" {
		t.Errorf("plan-I1@seq-11 decision = %+v, want approve with clean outcome", planApproved.d)
	}

	autoPlan, ok := byKey["plan-I2@seq-17"]
	if !ok {
		t.Fatalf("missing plan-I2@seq-17 in %v", keysOf(byKey))
	}
	if autoPlan.d.Source != "automatic" || autoPlan.d.OptionID != "approve" || autoPlan.d.AskedPersonID != "" || autoPlan.d.HumanWait != "" || autoPlan.d.Outcome != "reopened" {
		t.Errorf("plan-I2@seq-17 automatic decision = %+v, want automatic approve with empty wait/person and reopened outcome", autoPlan.d)
	}

	sliceAsk, ok := byKey["ask-F6@seq-28"]
	if !ok {
		t.Fatalf("missing ask-F6@seq-28 in %v", keysOf(byKey))
	}
	if !strings.Contains(sliceAsk.raw, "SLICE_SPEC_NOTES_FOR_I3_1") {
		t.Errorf("ask-F6@seq-28 missing slice context from approved plan:\n%s", sliceAsk.raw)
	}
	if sliceAsk.d.Outcome != "reopened" {
		t.Errorf("ask-F6@seq-28 outcome = %q, want reopened after deploy_fix_forward", sliceAsk.d.Outcome)
	}
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestExportRedactsAllFreeTextAndIdentifiersWhenRequested(t *testing.T) {
	canaries := []string{
		"CANARY_WORKSTREAM",
		"CANARY_ITEM_ID",
		"https://internal.example.com/secret-ticket/77",
		"CANARY_TITLE_TEXT",
		"CANARY_INTENT_TEXT",
		"CANARY_DETAILS_TEXT",
		"CANARY_CRITERION_ONE",
		"CANARY_SLICE_TITLE",
		"canary-org/canary-repo",
		"CANARY_SLICE_NOTES",
		"CANARY_ASSUMED_DECISION",
		"CANARY_ASK_QUESTION",
		"CANARY_HUMAN_ANSWER",
		"CANARY_SEND_BACK_REASON",
		"canary.person@example.com",
	}
	events := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "workstream_created", At: ts("2026-02-11T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "CANARY_WORKSTREAM"}),
		},
		{
			Seq: 2, ID: "E2", Type: "item_added", At: ts("2026-02-11T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "CANARY_WORKSTREAM",
				"item_id":        "CANARY_ITEM_ID",
				"ref":            "https://internal.example.com/secret-ticket/77",
				"title":          "CANARY_TITLE_TEXT",
				"intent":         "CANARY_INTENT_TEXT",
				"details":        "CANARY_DETAILS_TEXT",
				"criteria":       []string{"CANARY_CRITERION_ONE", "\ufeff"},
				"owner":          "canary.person@example.com",
				"predicted_tier": 1,
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "flag_raised", At: ts("2026-02-11T08:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F_CANARY",
				"subject":  map[string]any{"kind": "item", "id": "CANARY_ITEM_ID"},
				"ask":      "answer",
				"question": "CANARY_ASK_QUESTION",
				"owner":    "canary.person@example.com",
			}),
		},
		{
			Seq: 4, ID: "E4", Type: "flag_resolved", At: ts("2026-02-11T08:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F_CANARY",
				"answer":     "CANARY_HUMAN_ANSWER",
				"resolution": "answered",
			}),
		},
		{
			Seq: 5, ID: "E5", Type: "plan_proposed", At: ts("2026-02-11T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "CANARY_ITEM_ID",
				"approver": "canary.person@example.com",
				"slices": []map[string]any{
					{
						"title":    "CANARY_SLICE_TITLE",
						"repo":     "canary-org/canary-repo",
						"notes":    "CANARY_SLICE_NOTES",
						"criteria": []string{"CANARY_CRITERION_ONE"},
					},
				},
				"decisions": []map[string]any{
					{"question": "CANARY_ASSUMED_DECISION", "assumed": "CANARY_ASSUMED_DECISION"},
				},
			}),
		},
		{
			Seq: 6, ID: "E6", Type: "plan_declined", At: ts("2026-02-11T08:12:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "CANARY_ITEM_ID",
				"revision": 5,
				"reason":   "CANARY_SEND_BACK_REASON",
			}),
		},
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decisionsPath := filepath.Join(outDir, "decisions.json")

	res, err := metronome.ExportEvents(events, metronome.Options{
		Workstream: "CANARY_WORKSTREAM",
		Redact:     true,
	}, casesDir, decisionsPath)
	if err != nil {
		t.Fatalf("ExportEvents failed: %v", err)
	}
	if res.CasesWritten != 2 {
		t.Fatalf("CasesWritten = %d, want 2", res.CasesWritten)
	}

	decBytes, err := os.ReadFile(decisionsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, canary := range canaries {
		if strings.Contains(string(decBytes), canary) {
			t.Errorf("redacted decisions.json leaked %q:\n%s", canary, decBytes)
		}
	}
	set, err := decisions.Parse(decBytes)
	if err != nil {
		t.Fatalf("redacted decisions invalid: %v", err)
	}

	entries, err := os.ReadDir(casesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		for _, canary := range canaries {
			if strings.Contains(entry.Name(), canary) {
				t.Errorf("redacted filename %q leaked %q", entry.Name(), canary)
			}
		}
		path := filepath.Join(casesDir, entry.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, canary := range canaries {
			if strings.Contains(string(raw), canary) {
				t.Errorf("redacted case %s leaked %q:\n%s", entry.Name(), canary, raw)
			}
		}
		c, err := format.ReadCaseFile(path)
		if err != nil {
			t.Fatalf("redacted case %s invalid: %v", entry.Name(), err)
		}
		if _, err := set.Lookup(c); err != nil {
			t.Fatalf("redacted lookup %s failed: %v", entry.Name(), err)
		}
	}
}

func TestExportRefusesCleartextRemoteTokenRedirectsAndStuckPagination(t *testing.T) {
	outDir := t.TempDir()
	_, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
		BaseURL: "http://example.com",
		Token:   "super-secret-bearer-value",
	}, filepath.Join(outDir, "cases"), filepath.Join(outDir, "decisions.json"))
	if err == nil {
		t.Fatal("expected cleartext remote HTTP with bearer token to be rejected")
	}
	if strings.Contains(err.Error(), "super-secret-bearer-value") {
		t.Fatalf("error leaked secret token: %v", err)
	}

	redirectClient := inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://other.example.com/v1/events", http.StatusFound)
	})
	_, err = metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
		BaseURL: "https://metronome.example.com",
		Token:   "super-secret-bearer-value",
		Client:  redirectClient,
	}, filepath.Join(outDir, "cases2"), filepath.Join(outDir, "decisions2.json"))
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("expected HTTP redirect on event API to be refused, got %v", err)
	}
	if strings.Contains(err.Error(), "super-secret-bearer-value") {
		t.Fatalf("redirect error leaked secret token: %v", err)
	}

	stuckClient := inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"seq":1,"id":"E1","type":"workstream_created","at":"2026-02-10T08:00:00Z","data":{"workstream":"acme"}}]`))
	})
	_, err = metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
		BaseURL:  "http://127.0.0.1:8080",
		Token:    "local-token",
		PageSize: 1,
		Client:   stuckClient,
	}, filepath.Join(outDir, "cases3"), filepath.Join(outDir, "decisions3.json"))
	if err == nil || !strings.Contains(err.Error(), "advance") {
		t.Fatalf("expected non-advancing pagination error, got %v", err)
	}
}

func TestReadEventsFileAcceptsTailEnvelopeAndSanitizesPathTraversal(t *testing.T) {
	envelope := map[string]any{
		"context": []map[string]any{
			{
				"seq": 1, "id": "E1", "type": "workstream_created", "at": "2026-02-12T08:00:00Z",
				"data": map[string]any{"workstream": "acme"},
			},
			{
				"seq": 2, "id": "E2", "type": "item_added", "at": "2026-02-12T08:01:00Z",
				"data": map[string]any{
					"workstream": "acme",
					"item_id":    "../../outside-item",
					"ref":        "\ufeff",
					"title":      "Check path safety",
					"intent":     "Ensure untrusted IDs cannot escape casesDir.",
					"owner":      "pat@example.com",
				},
			},
		},
		"events": []map[string]any{
			{
				"seq": 3, "id": "E3", "type": "flag_raised", "at": "2026-02-12T08:02:00Z",
				"data": map[string]any{
					"flag_id":  "../../outside-flag",
					"subject":  map[string]any{"kind": "item", "id": "../../outside-item"},
					"ask":      "answer",
					"question": "Does this stay inside casesDir?",
					"owner":    "pat@example.com",
				},
			},
			{
				"seq": 4, "id": "E4", "type": "item_owner_changed", "at": "2026-02-12T08:02:30Z",
				"data": map[string]any{
					"item_id": "../../outside-item",
					"owner":   "sam@example.com",
					"flags":   []string{"../../outside-flag"},
				},
			},
			{
				"seq": 5, "id": "E5", "type": "flag_resolved", "at": "2026-02-12T08:03:00Z",
				"data": map[string]any{
					"flag_id":    "../../outside-flag",
					"answer":     "Yes.",
					"resolution": "answered",
				},
			},
		},
	}

	root := t.TempDir()
	eventsPath := filepath.Join(root, "tail.json")
	rawEnv, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, rawEnv, 0o600); err != nil {
		t.Fatal(err)
	}

	events, err := metronome.ReadEventsFile(eventsPath)
	if err != nil {
		t.Fatalf("ReadEventsFile failed: %v", err)
	}

	casesDir := filepath.Join(root, "nested", "cases")
	decisionsPath := filepath.Join(root, "nested", "decisions.json")

	res, err := metronome.ExportEvents(events, metronome.Options{}, casesDir, decisionsPath)
	if err != nil {
		t.Fatalf("ExportEvents failed: %v", err)
	}
	if res.CasesWritten != 1 {
		t.Fatalf("CasesWritten = %d, want 1", res.CasesWritten)
	}
	entries, err := os.ReadDir(casesDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, err = %v", entries, err)
	}
	c, err := format.ReadCaseFile(filepath.Join(casesDir, entries[0].Name()))
	if err != nil {
		t.Fatalf("exported case invalid: %v", err)
	}
	if strings.Contains(c.ID, "..") || strings.Contains(c.ID, "/") {
		t.Fatalf("unsafe case ID %q", c.ID)
	}
}

func TestOpaquePersonIDsAndRedactedPlaceholdersUsePerExportHMACKeyByDefault(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "item_added", At: ts("2026-02-14T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I1", "ref": "https://example.com/1",
				"title": "First", "intent": "Check HMAC", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 2, ID: "E2", Type: "flag_raised", At: ts("2026-02-14T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
				"ask": "answer", "question": "Proceed?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "flag_resolved", At: ts("2026-02-14T08:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F1", "answer": "Yes", "resolution": "answered",
			}),
		},
	}

	dir1, dir2 := t.TempDir(), t.TempDir()
	dec1 := filepath.Join(dir1, "decisions.json")
	dec2 := filepath.Join(dir2, "decisions.json")
	if _, err := metronome.ExportEvents(events, metronome.Options{Redact: true}, filepath.Join(dir1, "cases"), dec1); err != nil {
		t.Fatal(err)
	}
	if _, err := metronome.ExportEvents(events, metronome.Options{Redact: true}, filepath.Join(dir2, "cases"), dec2); err != nil {
		t.Fatal(err)
	}
	raw1, err := os.ReadFile(dec1)
	if err != nil {
		t.Fatal(err)
	}
	raw2, err := os.ReadFile(dec2)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw1) == string(raw2) {
		t.Fatalf("expected distinct per-export HMAC digests across unkeyed runs, got identical:\n%s", raw1)
	}
}

func TestExportedDatasetRunsDirectlyThroughBacktest(t *testing.T) {
	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decisionsPath := filepath.Join(outDir, "decisions.json")
	resultsDir := filepath.Join(outDir, "results")

	expSummary, err := metronome.ExportEvents(syntheticTrackerHistory(t), metronome.Options{Workstream: "acme"}, casesDir, decisionsPath)
	if err != nil {
		t.Fatalf("ExportEvents: %v", err)
	}
	if expSummary.CasesWritten != 6 {
		t.Fatalf("CasesWritten = %d, want 6", expSummary.CasesWritten)
	}

	btSummary, err := backtest.Run(context.Background(), backtest.Config{
		CasesDir:      casesDir,
		DecisionsFile: decisionsPath,
		OutDir:        resultsDir,
		Invoke: func(_ context.Context, c format.Case, judge bool) (format.Advice, record.Run) {
			adv := format.Advice{
				SchemaVersion: format.SchemaVersionV1,
				CaseID:        c.ID,
				CaseRevision:  c.Revision,
				Verdict:       format.VerdictRecommend,
				Reason:        "Supported by case evidence.",
				Confidence:    format.ConfidenceHigh,
			}
			if judge {
				adv.RecommendedOption = "agree"
			} else if len(c.Options) > 0 {
				adv.RecommendedOption = c.Options[0].ID
			} else {
				adv.RecommendedAnswer = "Retain failed deliveries for 14 days."
			}
			return adv, record.Run{
				RunID:       record.NewRunID(),
				Outcome:     record.OutcomeAdvice,
				AdviceValid: true,
				Verdict:     adv.Verdict,
				Confidence:  adv.Confidence,
				DurationMS:  15,
			}
		},
	})
	if err != nil {
		t.Fatalf("backtest.Run over exported dataset failed: %v", err)
	}
	if btSummary.Completed != 6 || btSummary.Failed != 0 {
		t.Fatalf("backtest summary = %+v, want Completed=6 Failed=0", btSummary)
	}
}

func TestFetchEventsContinuesWhenServerClampsPageSizeBelowRequestedLimit(t *testing.T) {
	allEvents := syntheticTrackerHistory(t)
	var requests int
	serverClampedClient := inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
		requests++
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		var page []metronome.Event
		for _, ev := range allEvents {
			if ev.Seq > after {
				page = append(page, ev)
				if len(page) == 3 {
					break
				}
			}
		}
		if page == nil {
			page = []metronome.Event{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(page)
	})

	events, err := metronome.FetchEvents(context.Background(), metronome.HTTPRequest{
		BaseURL:  "https://metronome.example.com",
		Token:    "test-token",
		PageSize: 500,
		Client:   serverClampedClient,
	})
	if err != nil {
		t.Fatalf("FetchEvents failed: %v", err)
	}
	if len(events) != len(allEvents) {
		t.Fatalf("fetched %d events when server clamped limit to 3 (requested 500), want all %d", len(events), len(allEvents))
	}
	if requests < 12 {
		t.Fatalf("requests = %d, want paged reads until empty page", requests)
	}
}

func TestExportHandlesAutomaticDeployRetryAndPreservesRevertedPriorDecisions(t *testing.T) {
	basePlan := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "item_added", At: ts("2026-03-08T12:01:00Z"), Actor: "owner",
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I1", "workstream": "acme", "title": "Synthetic title",
				"ref": "https://example.com/work/1", "owner": "owner@example.com",
			}),
		},
		{
			Seq: 2, ID: "E2", Type: "plan_proposed", At: ts("2026-03-08T12:02:00Z"), Actor: "planner",
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I1", "approver": "owner@example.com",
				"slices": []map[string]any{{"title": "Synthetic slice", "repo": "acme/adapter", "criteria": []string{"Check output"}}},
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "plan_approved", At: ts("2026-03-08T12:03:00Z"), Actor: "owner",
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I1", "revision": 2, "confirmed_tier": 1, "slice_ids": []string{"I1.1"},
			}),
		},
	}

	for _, redact := range []bool{false, true} {
		autoEvents := append(append([]metronome.Event{}, basePlan...),
			metronome.Event{
				Seq: 4, ID: "E4", Type: "flag_raised", At: ts("2026-03-08T12:04:00Z"), Actor: "deployer",
				Data: mustRawJSON(t, map[string]any{
					"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
					"ask": "decide", "owner": "owner@example.com", "question": "Synthetic deploy question",
				}),
			},
			metronome.Event{
				Seq: 5, ID: "E5", Type: "flag_resolved", At: ts("2026-03-08T12:04:00Z"), Actor: "metronome",
				Data: mustRawJSON(t, map[string]any{
					"flag_id":    "F1",
					"answer":     "run-again: accepted automatically on the recommendation of deploy run R1: input check",
					"resolution": "answered",
				}),
			},
			metronome.Event{
				Seq: 6, ID: "E6", Type: "deploy_run_again_accepted", At: ts("2026-03-08T12:04:00Z"), Actor: "metronome",
				Data: mustRawJSON(t, map[string]any{
					"item_id": "I1", "flag_id": "F1", "run_id": "R1", "reason": "input check",
				}),
			},
		)

		autoDir := t.TempDir()
		autoDecPath := filepath.Join(autoDir, "decisions.json")
		if _, err := metronome.ExportEvents(autoEvents, metronome.Options{Workstream: "acme", Redact: redact}, filepath.Join(autoDir, "cases"), autoDecPath); err != nil {
			t.Fatalf("auto ExportEvents(redact=%v): %v", redact, err)
		}
		var autoFile decisions.File
		rawAuto, err := os.ReadFile(autoDecPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(rawAuto, &autoFile); err != nil {
			t.Fatal(err)
		}
		if len(autoFile.Decisions) != 2 {
			t.Fatalf("auto decisions len = %d, want 2", len(autoFile.Decisions))
		}
		retryDec := autoFile.Decisions[1]
		if retryDec.Source != "automatic" || retryDec.AskedPersonID != "" || retryDec.HumanWait != "" {
			t.Fatalf("redact=%v: expected automatic deploy retry without person or wait, got %+v", redact, retryDec)
		}

		revertEvents := append(append([]metronome.Event{}, basePlan...),
			metronome.Event{
				Seq: 4, ID: "E4", Type: "flag_raised", At: ts("2026-03-08T12:04:00Z"), Actor: "deployer",
				Data: mustRawJSON(t, map[string]any{
					"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
					"ask": "decide", "owner": "owner@example.com", "question": "Synthetic deploy question",
				}),
			},
			metronome.Event{
				Seq: 5, ID: "E5", Type: "flag_resolved", At: ts("2026-03-08T12:05:00Z"), Actor: "owner",
				Data: mustRawJSON(t, map[string]any{
					"flag_id": "F1", "answer": "revert: restore version", "resolution": "answered",
				}),
			},
			metronome.Event{
				Seq: 6, ID: "E6", Type: "deploy_revert", At: ts("2026-03-08T12:06:00Z"), Actor: "owner",
				Data: mustRawJSON(t, map[string]any{
					"item_id": "I1", "flag_id": "F1", "by": "owner", "reason": "restore version", "reverts": []string{"adapter#1"},
				}),
			},
			metronome.Event{
				Seq: 7, ID: "E7", Type: "item_done", At: ts("2026-03-08T12:07:00Z"), Actor: "metronome",
				Data: mustRawJSON(t, map[string]any{"item_id": "I1"}),
			},
		)

		revDir := t.TempDir()
		revDecPath := filepath.Join(revDir, "decisions.json")
		if _, err := metronome.ExportEvents(revertEvents, metronome.Options{Workstream: "acme", Redact: redact}, filepath.Join(revDir, "cases"), revDecPath); err != nil {
			t.Fatalf("revert ExportEvents(redact=%v): %v", redact, err)
		}
		var revFile decisions.File
		rawRev, err := os.ReadFile(revDecPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(rawRev, &revFile); err != nil {
			t.Fatal(err)
		}
		if len(revFile.Decisions) != 2 {
			t.Fatalf("revert decisions len = %d, want 2", len(revFile.Decisions))
		}
		if revFile.Decisions[0].Outcome != "reverted" {
			t.Fatalf("redact=%v: original plan outcome = %q, want reverted", redact, revFile.Decisions[0].Outcome)
		}
		if revFile.Decisions[1].Outcome != "clean" {
			t.Fatalf("redact=%v: revert decision outcome = %q, want clean", redact, revFile.Decisions[1].Outcome)
		}
	}
}

func TestDecodeRejectsNonArrayHTTPPagesAndInvalidFileEnvelopes(t *testing.T) {
	for name, body := range map[string]string{
		"empty object":      `{}`,
		"error object":      `{"error":"upstream unavailable"}`,
		"tail envelope":     `{"events":[],"context":[],"truncated":false}`,
		"null payload":      `null`,
		"trailing document": `[][]`,
	} {
		t.Run("http_"+name, func(t *testing.T) {
			client := inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			})
			_, err := metronome.FetchEvents(context.Background(), metronome.HTTPRequest{
				BaseURL: "https://metronome.example.com",
				Token:   "test-token",
				Client:  client,
			})
			if err == nil {
				t.Fatalf("expected FetchEvents to reject HTTP 200 body %s", body)
			}
		})
	}

	dir := t.TempDir()
	for name, body := range map[string]string{
		"empty object":  `{}`,
		"error object":  `{"error":"bad"}`,
		"null events":   `{"events":null}`,
		"unknown field": `{"events":[],"unexpected":1}`,
		"null top":      `null`,
	} {
		t.Run("file_"+name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := metronome.ReadEventsFile(path); err == nil {
				t.Fatalf("expected ReadEventsFile to reject %s", body)
			}
		})
	}
}

func TestRejectsTruncatedTailSnapshotsAndUnresolvedItemWorkstreams(t *testing.T) {
	dir := t.TempDir()
	truncatedPath := filepath.Join(dir, "truncated-tail.json")
	truncatedBody := `{"truncated":true,"context":[{"seq":2,"id":"E2","type":"flag_raised","at":"2026-03-08T12:02:00Z","data":{"flag_id":"F1","subject":{"kind":"item","id":"I1"},"ask":"decide","question":"Q?"}}],"events":[{"seq":3,"id":"E3","type":"flag_resolved","at":"2026-03-08T12:03:00Z","data":{"flag_id":"F1","resolution":"answered","answer":"A"}}]}`
	if err := os.WriteFile(truncatedPath, []byte(truncatedBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := metronome.ReadEventsFile(truncatedPath); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("expected ReadEventsFile to reject truncated tail envelope, got %v", err)
	}

	partialEvents := []metronome.Event{
		{
			Seq: 2, ID: "E2", Type: "flag_raised", At: ts("2026-03-08T12:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
				"ask": "decide", "question": "Q?", "owner": "owner@example.com",
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "flag_resolved", At: ts("2026-03-08T12:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F1", "resolution": "answered", "answer": "A",
			}),
		},
	}
	_, err := metronome.ExportEvents(partialEvents, metronome.Options{Workstream: "default"}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	if err == nil {
		t.Fatal("expected ExportEvents to reject ask on unresolved item without item_added context rather than defaulting to default workstream")
	}
}

func evidenceByID(c format.Case) map[string]format.Evidence {
	m := make(map[string]format.Evidence, len(c.Evidence))
	for _, ev := range c.Evidence {
		m[ev.ID] = ev
	}
	return m
}

func TestExportPopulatesAsOfEvidenceRolesWithoutLeakingFutureEventsOrIdentities(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "workstream_created", At: ts("2026-04-01T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "E2", Type: "workstream_stages_set", At: ts("2026-04-01T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":  "acme",
				"stages":      []string{"refine", "plan", "execute", "review", "release"},
				"stage_skips": []map[string]any{{"stage": "refine", "max_tier": 0}},
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "workstream_plan_gate_set", At: ts("2026-04-01T08:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme",
				"gate":       map[string]any{"approval": "human_from_tier", "human_from_tier": 2},
			}),
		},
		{
			Seq: 4, ID: "E4", Type: "item_added", At: ts("2026-04-01T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "I10",
				"ref":            "https://example.com/acme/issues/10",
				"title":          "Add rate-limit headers",
				"intent":         "Expose quota remaining headers on public endpoints.",
				"labels":         []string{"api", "quotas"},
				"after":          []string{"I9"},
				"rollout":        map[string]any{"flag": "quota_headers", "audiences": []string{"beta"}, "rollback": "disable flag"},
				"owner":          "owner.secret@example.com",
				"predicted_tier": 2,
				"tier_defaulted": true,
			}),
		},
		{
			Seq: 5, ID: "E5", Type: "refine_claimed", At: ts("2026-04-01T08:11:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R1", "item_id": "I10"}),
		},
		{
			Seq: 6, ID: "E6", Type: "heartbeat", At: ts("2026-04-01T08:12:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R1", "note": "Checked existing middleware ordering"}),
		},
		{
			Seq: 7, ID: "E7", Type: "refine_decided", At: ts("2026-04-01T08:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id":  "R1",
				"item_id": "I10",
				"flag_id": "F10",
				"decision": map[string]any{
					"outcome":  "go",
					"reason":   "REFINE_V1_REASON_NEEDS_RATE_BUCKET",
					"owner":    "owner.secret@example.com",
					"tier":     2,
					"criteria": []string{"Headers appear on 200 and 429 responses"},
					"evidence": []string{"https://example.com/acme/docs/quotas"},
				},
			}),
		},
		{
			Seq: 8, ID: "E8", Type: "flag_raised", At: ts("2026-04-01T08:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F10",
				"subject":  map[string]any{"kind": "item", "id": "I10"},
				"ask":      "verify",
				"question": "Refine decided go for I10 at tier 2. Accept or send back?",
				"owner":    "owner.secret@example.com",
			}),
		},
		{
			Seq: 9, ID: "E9", Type: "flag_resolved", At: ts("2026-04-01T08:18:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F10",
				"answer":     "sent back by owner.secret@example.com: REFINE_SEND_BACK_INCLUDE_RETRY_AFTER",
				"resolution": "closed_without_answer",
			}),
		},
		{
			Seq: 10, ID: "E10", Type: "refine_sent_back", At: ts("2026-04-01T08:18:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I10",
				"reason":  "REFINE_SEND_BACK_INCLUDE_RETRY_AFTER",
			}),
		},
		{
			Seq: 11, ID: "E11", Type: "refine_decided", At: ts("2026-04-01T08:22:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id":  "R2",
				"item_id": "I10",
				"flag_id": "F11",
				"decision": map[string]any{
					"outcome":  "go",
					"reason":   "REFINE_V2_WITH_RETRY_AFTER",
					"owner":    "owner.secret@example.com",
					"tier":     2,
					"criteria": []string{"Headers appear on 200 and 429", "429 includes Retry-After"},
					"evidence": []string{"https://example.com/acme/docs/quotas"},
				},
			}),
		},
		{
			Seq: 12, ID: "E12", Type: "flag_raised", At: ts("2026-04-01T08:22:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F11",
				"subject":  map[string]any{"kind": "item", "id": "I10"},
				"ask":      "verify",
				"question": "Refine decided go for I10 at tier 2 (v2). Accept?",
				"owner":    "owner.secret@example.com",
			}),
		},
		{
			Seq: 13, ID: "E13", Type: "flag_resolved", At: ts("2026-04-01T08:24:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F11",
				"answer":     "accepted by owner.secret@example.com",
				"resolution": "closed_without_answer",
			}),
		},
		{
			Seq: 14, ID: "E14", Type: "refine_accepted", At: ts("2026-04-01T08:24:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I10",
				"by":      "owner.secret@example.com",
				"outcome": "go",
			}),
		},
		{
			Seq: 15, ID: "E15", Type: "plan_proposed", At: ts("2026-04-01T08:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I10",
				"approver": "approver.secret@example.com",
				"slices": []map[string]any{
					{
						"title":    "Emit quota and retry headers",
						"repo":     "acme/gateway",
						"notes":    "PLAN_SLICE_1_NOTES",
						"criteria": []string{"Headers emitted"},
					},
				},
				"decisions": []map[string]any{
					{
						"question": "Header prefix format?",
						"options":  []string{"RateLimit-*", "X-RateLimit-*"},
						"assumed":  "X-RateLimit-*",
						"affects":  []int{1},
					},
				},
			}),
		},
		{
			Seq: 16, ID: "E16", Type: "plan_approved", At: ts("2026-04-01T08:35:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":        "I10",
				"revision":       15,
				"confirmed_tier": 2,
				"slice_ids":      []string{"I10.1"},
				"overrides":      []map[string]any{{"decision": 1, "answer": "RateLimit-*"}},
			}),
		},
		{
			Seq: 17, ID: "E17", Type: "workstream_merge_set", At: ts("2026-04-01T08:36:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme",
				"settings":   map[string]any{"auto_tiers": []int{0, 1}},
			}),
		},
		{
			Seq: 18, ID: "E18", Type: "workstream_release_set", At: ts("2026-04-01T08:36:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme",
				"settings":   map[string]any{"claim_tiers": "all", "deploy": true, "deploy_retry_limit": 3},
			}),
		},
		{
			Seq: 19, ID: "E19", Type: "slice_claimed", At: ts("2026-04-01T08:40:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R3", "slice_id": "I10.1"}),
		},
		{
			Seq: 20, ID: "E20", Type: "run_closed", At: ts("2026-04-01T08:45:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id": "R3", "reason": "submitted", "branch": "feat/rate-headers", "note": "Opened PR 42",
			}),
		},
		{
			Seq: 21, ID: "E21", Type: "pr_opened", At: ts("2026-04-01T08:46:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I10.1", "repo": "acme/gateway", "number": 42, "head_sha": "abcdef1234567890",
			}),
		},
		{
			Seq: 22, ID: "E22", Type: "checks_completed", At: ts("2026-04-01T08:50:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I10.1",
				"head_sha": "abcdef1234567890",
				"success":  false,
				"detail":   "1 required check failed",
				"failing":  map[string]any{"checks": []string{"integration-quota"}, "signature": "sig-quota-429"},
			}),
		},
		{
			Seq: 23, ID: "E23", Type: "pr_changes_requested", At: ts("2026-04-01T08:52:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I10.1",
				"by":       "reviewer.login.secret",
				"comments": []map[string]any{{
					"kind":   "thread",
					"author": "reviewer.login.secret",
					"path":   "middleware/quota.go",
					"line":   77,
					"text":   "REVIEW_COMMENT_NEGATIVE_REMAINING_CLAMP",
				}},
				"runner_notes": []map[string]any{{
					"kind":   "summary",
					"author": "bot.reviewer.secret",
					"text":   "REVIEW_SUMMARY_MEDIUM_BLAST_RADIUS",
				}},
			}),
		},
		{
			Seq: 24, ID: "E24", Type: "flag_raised", At: ts("2026-04-01T08:55:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F12",
				"subject":  map[string]any{"kind": "slice", "id": "I10.1"},
				"ask":      "answer",
				"question": "Clamp negative remaining quota to 0 or omit header?",
				"owner":    "owner.secret@example.com",
			}),
		},
		{
			Seq: 25, ID: "E25", Type: "flag_resolved", At: ts("2026-04-01T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F12",
				"answer":     "Clamp to 0.",
				"resolution": "answered",
			}),
		},
		{
			Seq: 26, ID: "E26", Type: "checks_completed", At: ts("2026-04-01T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I10.1", "head_sha": "fedcba0987654321", "success": true, "ready": true,
			}),
		},
		{
			Seq: 27, ID: "E27", Type: "pr_approved", At: ts("2026-04-01T09:12:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I10.1", "head_sha": "fedcba0987654321", "by": "approver.login.secret", "approved_kind": "human",
			}),
		},
		{
			Seq: 28, ID: "E28", Type: "pr_merged", At: ts("2026-04-01T09:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I10.1", "merge_commit": "998877665544",
			}),
		},
		{
			Seq: 29, ID: "E29", Type: "deploy_started", At: ts("2026-04-01T09:16:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I10"}),
		},
		{
			Seq: 30, ID: "E30", Type: "deploy_reported", At: ts("2026-04-01T09:25:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"items": []string{"I10"},
				"result": map[string]any{
					"verdict":    "failed",
					"summary":    "DEPLOY_ERROR_SPIKE_429_LATENCY",
					"build":      "build-2026.04.01-9",
					"link":       "https://example.com/deploys/9",
					"evidence":   []string{"https://example.com/metrics/9"},
					"ask":        "Confirm whether upstream cache saturation is expected",
					"follow_ups": []map[string]any{{"title": "Tune rate-bucket cache TTL"}},
				},
				"failed_repeats": map[string]int{"I10": 2},
			}),
		},
		{
			Seq: 31, ID: "E31", Type: "release_reported", At: ts("2026-04-01T09:26:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I10",
				"outcome":  "failed",
				"reason":   "RELEASE_SOAK_ABORTED_ON_DEPLOY_ALERT",
				"evidence": "https://example.com/releases/10",
			}),
		},
		{
			Seq: 32, ID: "E32", Type: "flag_raised", At: ts("2026-04-01T09:27:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F13",
				"subject":  map[string]any{"kind": "item", "id": "I10"},
				"ask":      "decide",
				"question": "Deploy of I10 failed twice. Choose how to continue.",
				"owner":    "owner.secret@example.com",
			}),
		},
		{
			Seq: 33, ID: "E33", Type: "flag_resolved", At: ts("2026-04-01T09:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F13",
				"answer":     "deploy-done: cache warmed cleanly",
				"resolution": "answered",
			}),
		},
		{
			Seq: 34, ID: "E34", Type: "deploy_recorded", At: ts("2026-04-01T09:30:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I10", "by": "owner.secret@example.com"}),
		},
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decisionsPath := filepath.Join(outDir, "decisions.json")

	summary, err := metronome.ExportEvents(events, metronome.Options{Workstream: "acme"}, casesDir, decisionsPath)
	if err != nil {
		t.Fatalf("ExportEvents failed: %v", err)
	}
	if summary.CasesWritten != 5 {
		t.Fatalf("CasesWritten = %d, want 5 (F10, F11, plan-I10, F12, F13)", summary.CasesWritten)
	}

	forbiddenIdentities := []string{
		"owner.secret@example.com",
		"approver.secret@example.com",
		"reviewer.login.secret",
		"bot.reviewer.secret",
		"approver.login.secret",
	}

	entries, err := os.ReadDir(casesDir)
	if err != nil {
		t.Fatal(err)
	}
	casesByKey := map[string]format.Case{}
	rawByKey := map[string]string{}
	for _, entry := range entries {
		p := filepath.Join(casesDir, entry.Name())
		rawBytes, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		raw := string(rawBytes)
		for _, id := range forbiddenIdentities {
			if strings.Contains(raw, id) {
				t.Errorf("case %s leaked raw identity %q:\n%s", entry.Name(), id, raw)
			}
		}
		c, err := format.ReadCaseFile(p)
		if err != nil {
			t.Fatalf("%s invalid case: %v", entry.Name(), err)
		}
		for _, ev := range c.Evidence {
			if strings.TrimSpace(ev.Summary) == "" {
				t.Errorf("%s role %q has empty Summary", entry.Name(), ev.ID)
			}
		}
		key := c.ID + "@" + c.Revision
		casesByKey[key] = c
		rawByKey[key] = raw
	}

	f10 := casesByKey["ask-F10@seq-8"]
	f10Roles := evidenceByID(f10)
	if !strings.Contains(f10Roles[metronome.EvidenceRefinement].Summary, "REFINE_V1_REASON_NEEDS_RATE_BUCKET") {
		t.Errorf("F10 missing v1 refinement summary: %+v", f10Roles[metronome.EvidenceRefinement])
	}
	if !strings.Contains(f10Roles[metronome.EvidenceTierPolicy].Summary, "human-from-tier:2") || strings.Contains(f10Roles[metronome.EvidenceTierPolicy].Summary, "Auto-merge tiers: 0, 1") {
		t.Errorf("F10 tier-policy either missed seq-3 plan gate or leaked seq-17 merge settings:\n%s", f10Roles[metronome.EvidenceTierPolicy].Summary)
	}
	for _, futureToken := range []string{
		"REFINE_SEND_BACK_INCLUDE_RETRY_AFTER",
		"REFINE_V2_WITH_RETRY_AFTER",
		"PLAN_SLICE_1_NOTES",
		"REVIEW_COMMENT_NEGATIVE_REMAINING_CLAMP",
		"DEPLOY_ERROR_SPIKE_429_LATENCY",
		"RELEASE_SOAK_ABORTED_ON_DEPLOY_ALERT",
	} {
		if strings.Contains(rawByKey["ask-F10@seq-8"], futureToken) {
			t.Errorf("F10 leaked post-seq-8 token %q", futureToken)
		}
	}

	planCase := casesByKey["plan-I10@seq-15"]
	planRoles := evidenceByID(planCase)
	for _, reqRole := range []string{metronome.EvidenceItem, metronome.EvidenceTierPolicy, metronome.EvidenceRefinement, metronome.EvidenceProposal, metronome.EvidenceHistory} {
		if _, ok := planRoles[reqRole]; !ok {
			t.Errorf("plan-I10@seq-15 missing required evidence role %q", reqRole)
		}
	}
	if !strings.Contains(planRoles[metronome.EvidenceRefinement].Summary, "REFINE_V2_WITH_RETRY_AFTER") {
		t.Errorf("plan-I10 missing accepted v2 refinement:\n%s", planRoles[metronome.EvidenceRefinement].Summary)
	}
	if !strings.Contains(planRoles[metronome.EvidenceHistory].Summary, "REFINE_SEND_BACK_INCLUDE_RETRY_AFTER") {
		t.Errorf("plan-I10 missing prior refine send-back in history:\n%s", planRoles[metronome.EvidenceHistory].Summary)
	}
	if _, hasPlan := planRoles[metronome.EvidencePlan]; hasPlan {
		t.Errorf("plan-I10@seq-15 must not carry approved plan role before seq 16")
	}
	for _, ev := range planCase.Evidence {
		if strings.Contains(ev.Summary, "overridden from") ||
			strings.Contains(ev.Summary, "-> RateLimit-*") ||
			strings.Contains(ev.Summary, "confirmed tier:") ||
			strings.Contains(ev.Summary, "REVIEW_COMMENT_NEGATIVE_REMAINING_CLAMP") {
			t.Errorf("plan-I10@seq-15 role %s leaked post-seq-15 approval, override or review data:\n%s", ev.ID, ev.Summary)
		}
	}

	f12 := casesByKey["ask-F12@seq-24"]
	f12Roles := evidenceByID(f12)
	for _, reqRole := range []string{metronome.EvidenceItem, metronome.EvidenceTierPolicy, metronome.EvidenceRefinement, metronome.EvidencePlan, metronome.EvidenceSlice, metronome.EvidenceReview, metronome.EvidenceHistory} {
		if _, ok := f12Roles[reqRole]; !ok {
			t.Errorf("ask-F12@seq-24 missing required evidence role %q", reqRole)
		}
	}
	if !strings.Contains(f12Roles[metronome.EvidencePlan].Summary, "overridden from \"X-RateLimit-*\"") {
		t.Errorf("ask-F12 plan role missing decision override from seq 16:\n%s", f12Roles[metronome.EvidencePlan].Summary)
	}
	if !strings.Contains(f12Roles[metronome.EvidenceReview].Summary, "integration-quota") ||
		!strings.Contains(f12Roles[metronome.EvidenceReview].Summary, "REVIEW_COMMENT_NEGATIVE_REMAINING_CLAMP") ||
		!strings.Contains(f12Roles[metronome.EvidenceReview].Summary, "REVIEW_SUMMARY_MEDIUM_BLAST_RADIUS") {
		t.Errorf("ask-F12 review role missing failing checks or review comments:\n%s", f12Roles[metronome.EvidenceReview].Summary)
	}
	if strings.Contains(f12Roles[metronome.EvidenceReview].Summary, "approved_head=") || strings.Contains(rawByKey["ask-F12@seq-24"], "DEPLOY_ERROR_SPIKE_429_LATENCY") {
		t.Errorf("ask-F12 leaked post-seq-24 PR approval or deploy report")
	}

	f13 := casesByKey["ask-F13@seq-32"]
	f13Roles := evidenceByID(f13)
	for _, reqRole := range []string{metronome.EvidenceItem, metronome.EvidenceTierPolicy, metronome.EvidenceRefinement, metronome.EvidencePlan, metronome.EvidenceReview, metronome.EvidenceDeploy, metronome.EvidenceRelease, metronome.EvidenceHistory} {
		if _, ok := f13Roles[reqRole]; !ok {
			t.Errorf("ask-F13@seq-32 missing required evidence role %q", reqRole)
		}
	}
	if !strings.Contains(f13Roles[metronome.EvidenceDeploy].Summary, "DEPLOY_ERROR_SPIKE_429_LATENCY") ||
		!strings.Contains(f13Roles[metronome.EvidenceDeploy].Summary, "consecutive identical failures: 2") {
		t.Errorf("ask-F13 deploy role missing failure details:\n%s", f13Roles[metronome.EvidenceDeploy].Summary)
	}
	if !strings.Contains(f13Roles[metronome.EvidenceRelease].Summary, "RELEASE_SOAK_ABORTED_ON_DEPLOY_ALERT") {
		t.Errorf("ask-F13 release role missing failure reason:\n%s", f13Roles[metronome.EvidenceRelease].Summary)
	}

	outRedacted := t.TempDir()
	canaries := []string{
		"Add rate-limit headers",
		"quota_headers",
		"Checked existing middleware ordering",
		"REFINE_V1_REASON_NEEDS_RATE_BUCKET",
		"REFINE_SEND_BACK_INCLUDE_RETRY_AFTER",
		"REFINE_V2_WITH_RETRY_AFTER",
		"https://example.com/acme/docs/quotas",
		"PLAN_SLICE_1_NOTES",
		"acme/gateway",
		"feat/rate-headers",
		"integration-quota",
		"sig-quota-429",
		"middleware/quota.go",
		"REVIEW_COMMENT_NEGATIVE_REMAINING_CLAMP",
		"REVIEW_SUMMARY_MEDIUM_BLAST_RADIUS",
		"DEPLOY_ERROR_SPIKE_429_LATENCY",
		"build-2026.04.01-9",
		"https://example.com/deploys/9",
		"https://example.com/metrics/9",
		"Tune rate-bucket cache TTL",
		"RELEASE_SOAK_ABORTED_ON_DEPLOY_ALERT",
		"https://example.com/releases/10",
	}
	redCases := filepath.Join(outRedacted, "cases")
	redDec := filepath.Join(outRedacted, "decisions.json")
	if _, err := metronome.ExportEvents(events, metronome.Options{Workstream: "acme", Redact: true}, redCases, redDec); err != nil {
		t.Fatalf("redacted ExportEvents failed: %v", err)
	}
	redEntries, err := os.ReadDir(redCases)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range redEntries {
		raw, err := os.ReadFile(filepath.Join(redCases, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, canary := range canaries {
			if strings.Contains(string(raw), canary) {
				t.Errorf("redacted case %s leaked %q:\n%s", entry.Name(), canary, raw)
			}
		}
	}
}

func TestExportCoversRefinePathsInheritedSettingsShorteningAndRapidHumanWaits(t *testing.T) {
	oversizedDetails := strings.Repeat("UTF8-detail-line-αβγ-", 3400)
	events := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "workstream_created", At: ts("2026-04-02T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "E2", Type: "item_added", At: ts("2026-04-02T10:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "IAUTO",
				"title":          "Auto-refined item",
				"intent":         "Validate auto refine emits zero ask decisions.",
				"details":        oversizedDetails,
				"owner":          "pat@example.com",
				"predicted_tier": 0,
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "refine_decided", At: ts("2026-04-02T10:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id":  "RAUTO",
				"item_id": "IAUTO",
				"decision": map[string]any{
					"outcome":  "go",
					"reason":   "AUTO_REFINE_SMALL_CHANGE",
					"owner":    "pat@example.com",
					"tier":     0,
					"criteria": []string{"Auto criterion"},
				},
			}),
		},
		{
			Seq: 4, ID: "E4", Type: "refine_accepted", At: ts("2026-04-02T10:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "IAUTO",
				"by":      "auto",
				"outcome": "go",
			}),
		},
		{
			Seq: 5, ID: "E5", Type: "plan_proposed", At: ts("2026-04-02T10:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "IAUTO",
				"approver": "pat@example.com",
				"slices": []map[string]any{{
					"title":    "Ship auto-refined change",
					"repo":     "acme/cli",
					"criteria": []string{"Auto criterion"},
				}},
			}),
		},
		{
			Seq: 6, ID: "E6", Type: "plan_approved", At: ts("2026-04-02T10:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":        "IAUTO",
				"revision":       5,
				"confirmed_tier": 0,
				"slice_ids":      []string{"IAUTO.1"},
			}),
		},
		{
			Seq: 7, ID: "E7", Type: "workstream_plan_gate_set", At: ts("2026-04-02T10:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"own":        []string{"plan_gate.approval"},
				"workstream": "acme",
				"gate":       map[string]any{"approval": "never"},
			}),
		},
		{
			Seq: 8, ID: "E8", Type: "workstream_settings_inherited", At: ts("2026-04-02T10:07:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme",
				"fields":     []string{"plan_gate.approval"},
			}),
		},
		{
			Seq: 9, ID: "E9", Type: "item_added", At: ts("2026-04-02T10:08:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "ITYPED",
				"title":          "Typed Agreed refine item",
				"intent":         "Validate typed Agreed via flag_resolved + refine_accepted emits exactly one decision.",
				"owner":          "pat@example.com",
				"predicted_tier": 2,
			}),
		},
		{
			Seq: 10, ID: "E10", Type: "refine_decided", At: ts("2026-04-02T10:09:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id":  "RTYPED",
				"item_id": "ITYPED",
				"flag_id": "FTYPED",
				"decision": map[string]any{
					"outcome":  "go",
					"reason":   "TYPED_REFINE_REASON",
					"owner":    "pat@example.com",
					"tier":     2,
					"criteria": []string{"Typed criterion"},
				},
			}),
		},
		{
			Seq: 11, ID: "E11", Type: "flag_raised", At: ts("2026-04-02T10:09:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "FTYPED",
				"subject":  map[string]any{"kind": "item", "id": "ITYPED"},
				"ask":      "verify",
				"question": "Refine decided go for ITYPED at tier 2. Answer Agreed to accept.",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 12, ID: "E12", Type: "flag_resolved", At: time.Date(2026, 4, 2, 10, 9, 0, 250_000_000, time.UTC),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "FTYPED",
				"answer":     "Agreed",
				"resolution": "answered",
			}),
		},
		{
			Seq: 13, ID: "E13", Type: "refine_accepted", At: time.Date(2026, 4, 2, 10, 9, 0, 250_000_000, time.UTC),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "ITYPED",
				"by":      "pat@example.com",
				"outcome": "go",
			}),
		},
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decisionsPath := filepath.Join(outDir, "decisions.json")

	summary, err := metronome.ExportEvents(events, metronome.Options{Workstream: "acme"}, casesDir, decisionsPath)
	if err != nil {
		t.Fatalf("ExportEvents failed: %v", err)
	}
	if summary.CasesWritten != 2 {
		t.Fatalf("CasesWritten = %d, want 2 (plan-IAUTO and ask-FTYPED, no auto refine ask and no duplicate typed Agreed)", summary.CasesWritten)
	}

	decBytes, err := os.ReadFile(decisionsPath)
	if err != nil {
		t.Fatal(err)
	}
	set, err := decisions.Parse(decBytes)
	if err != nil {
		t.Fatalf("decisions.Parse: %v", err)
	}

	planAuto, err := format.ReadCaseFile(filepath.Join(casesDir, "plan-IAUTO-seq-5.case.json"))
	if err != nil {
		t.Fatalf("read plan-IAUTO: %v", err)
	}
	planRoles := evidenceByID(planAuto)
	if _, hasReview := planRoles[metronome.EvidenceReview]; hasReview {
		t.Errorf("initial plan-IAUTO should not carry PR review role")
	}
	if !strings.HasSuffix(planRoles[metronome.EvidenceItem].Summary, "[shortened: exceeded 65536-byte evidence summary limit]") {
		t.Errorf("expected explicit shortening suffix on oversized item summary, got tail %q", planRoles[metronome.EvidenceItem].Summary[len(planRoles[metronome.EvidenceItem].Summary)-80:])
	}
	if !strings.Contains(planRoles[metronome.EvidenceRefinement].Summary, "status: auto") {
		t.Errorf("expected auto refinement status on plan-IAUTO, got:\n%s", planRoles[metronome.EvidenceRefinement].Summary)
	}
	if !strings.Contains(planRoles[metronome.EvidenceTierPolicy].Summary, "Plan gate: unknown (inherited from instance defaults)") {
		t.Errorf("expected inherited plan_gate marked unknown before workstream_plan_gate_set, got:\n%s", planRoles[metronome.EvidenceTierPolicy].Summary)
	}
	planDec, err := set.Lookup(planAuto)
	if err != nil {
		t.Fatal(err)
	}
	if planDec.Source != "human" || planDec.HumanWait != "0s" {
		t.Errorf("same-step human plan approval = %+v, want Source=human HumanWait=0s", planDec)
	}

	typedAsk, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-FTYPED-seq-11.case.json"))
	if err != nil {
		t.Fatalf("read ask-FTYPED: %v", err)
	}
	typedRoles := evidenceByID(typedAsk)
	if _, hasHistory := typedRoles[metronome.EvidenceHistory]; hasHistory {
		t.Errorf("ask-FTYPED must exclude its own answer from history, got:\n%s", typedRoles[metronome.EvidenceHistory].Summary)
	}
	if !strings.Contains(typedRoles[metronome.EvidenceTierPolicy].Summary, "Plan gate: unknown (inherited from instance defaults)") {
		t.Errorf("expected plan_gate reset to unknown after workstream_settings_inherited, got:\n%s", typedRoles[metronome.EvidenceTierPolicy].Summary)
	}
	typedDec, err := set.Lookup(typedAsk)
	if err != nil {
		t.Fatal(err)
	}
	if typedDec.Source != "human" || typedDec.HumanWait != "250ms" || typedDec.Answer != "Agreed" {
		t.Errorf("sub-second typed Agreed decision = %+v, want Source=human HumanWait=250ms Answer=Agreed", typedDec)
	}
}

func TestExportAppliesLoweredRefineTiersAndResetsReplacedWithdrawnOrReworkedPRState(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "workstream_created", At: ts("2026-04-03T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "E2", Type: "item_added", At: ts("2026-04-03T10:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "I20",
				"title":          "Lowered tier and PR lifecycle item",
				"intent":         "Verify refine tier lowering and PR state transitions.",
				"owner":          "pat@example.com",
				"predicted_tier": 3,
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "refine_decided", At: ts("2026-04-03T10:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id":  "R20",
				"item_id": "I20",
				"flag_id": "F20",
				"decision": map[string]any{
					"outcome":  "go",
					"reason":   "Scoped down to single non-breaking flag",
					"owner":    "pat@example.com",
					"tier":     1,
					"criteria": []string{"Flag defaults off"},
				},
			}),
		},
		{
			Seq: 4, ID: "E4", Type: "flag_raised", At: ts("2026-04-03T10:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F20",
				"subject":  map[string]any{"kind": "item", "id": "I20"},
				"ask":      "verify",
				"question": "Refine lowered I20 tier from 3 to 1. Accept?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 5, ID: "E5", Type: "flag_resolved", At: ts("2026-04-03T10:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F20",
				"answer":     "accepted by pat@example.com",
				"resolution": "closed_without_answer",
			}),
		},
		{
			Seq: 6, ID: "E6", Type: "refine_accepted", At: ts("2026-04-03T10:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I20",
				"by":      "pat@example.com",
				"outcome": "go",
			}),
		},
		{
			Seq: 7, ID: "E7", Type: "plan_proposed", At: ts("2026-04-03T10:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I20",
				"approver": "pat@example.com",
				"slices": []map[string]any{{
					"title":    "Add flag default",
					"repo":     "acme/app",
					"criteria": []string{"Flag defaults off"},
				}},
			}),
		},
		{
			Seq: 8, ID: "E8", Type: "plan_approved", At: ts("2026-04-03T10:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":        "I20",
				"revision":       7,
				"confirmed_tier": 1,
				"slice_ids":      []string{"I20.1"},
			}),
		},
		{
			Seq: 9, ID: "E9", Type: "pr_opened", At: ts("2026-04-03T10:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I20.1", "repo": "acme/app", "number": 100, "head_sha": "aaaa1111",
			}),
		},
		{
			Seq: 10, ID: "E10", Type: "checks_completed", At: ts("2026-04-03T10:11:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I20.1", "head_sha": "aaaa1111", "success": true, "ready": true,
			}),
		},
		{
			Seq: 11, ID: "E11", Type: "pr_approvals_recorded", At: ts("2026-04-03T10:12:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I20.1", "approvals": []string{"rev1"}, "review_decision": "APPROVED",
			}),
		},
		{
			Seq: 12, ID: "E12", Type: "pr_approved", At: ts("2026-04-03T10:12:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I20.1", "head_sha": "aaaa1111", "approved_kind": "human", "keeps_review": true,
			}),
		},
		{
			Seq: 13, ID: "E13", Type: "flag_raised", At: ts("2026-04-03T10:13:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F21",
				"subject":  map[string]any{"kind": "slice", "id": "I20.1"},
				"ask":      "answer",
				"question": "Check keeps_review=true approval state?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 14, ID: "E14", Type: "flag_resolved", At: ts("2026-04-03T10:13:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F21", "answer": "Proceed", "resolution": "answered",
			}),
		},
		{
			Seq: 15, ID: "E15", Type: "approval_withdrawn", At: ts("2026-04-03T10:14:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I20.1", "clear_approved": true, "head_sha": "aaaa1111",
			}),
		},
		{
			Seq: 16, ID: "E16", Type: "flag_raised", At: ts("2026-04-03T10:14:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F22",
				"subject":  map[string]any{"kind": "slice", "id": "I20.1"},
				"ask":      "answer",
				"question": "Check withdrawn approval state?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 17, ID: "E17", Type: "flag_resolved", At: ts("2026-04-03T10:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F22", "answer": "Re-review", "resolution": "answered",
			}),
		},
		{
			Seq: 18, ID: "E18", Type: "pr_changes_requested", At: ts("2026-04-03T10:16:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id":     "I20.1",
				"comments":     []map[string]any{{"path": "flag.go", "line": 12, "text": "STALE_COMMENT_BEFORE_REWORK_FIXED"}},
				"runner_notes": []map[string]any{{"text": "STALE_RUNNER_NOTE_BEFORE_REWORK_FIXED"}},
			}),
		},
		{
			Seq: 19, ID: "E19", Type: "rework_fixed", At: ts("2026-04-03T10:18:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I20.1", "head_sha": "aaaa2222",
			}),
		},
		{
			Seq: 20, ID: "E20", Type: "flag_raised", At: ts("2026-04-03T10:18:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F23",
				"subject":  map[string]any{"kind": "slice", "id": "I20.1"},
				"ask":      "answer",
				"question": "Check cleared rework comments after rework_fixed?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 21, ID: "E21", Type: "flag_resolved", At: ts("2026-04-03T10:19:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F23", "answer": "Clean", "resolution": "answered",
			}),
		},
		{
			Seq: 22, ID: "E22", Type: "pr_approved", At: ts("2026-04-03T10:20:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I20.1", "head_sha": "aaaa2222", "approved_kind": "human",
			}),
		},
		{
			Seq: 23, ID: "E23", Type: "pr_opened", At: ts("2026-04-03T10:22:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I20.1", "repo": "acme/app", "number": 101, "head_sha": "bbbb1111",
			}),
		},
		{
			Seq: 24, ID: "E24", Type: "flag_raised", At: ts("2026-04-03T10:23:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F24",
				"subject":  map[string]any{"kind": "slice", "id": "I20.1"},
				"ask":      "answer",
				"question": "Check fresh PR 101 carries no green checks or approval from PR 100?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 25, ID: "E25", Type: "flag_resolved", At: ts("2026-04-03T10:24:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F24", "answer": "Verified", "resolution": "answered",
			}),
		},
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decisionsPath := filepath.Join(outDir, "decisions.json")

	if _, err := metronome.ExportEvents(events, metronome.Options{Workstream: "acme"}, casesDir, decisionsPath); err != nil {
		t.Fatalf("ExportEvents failed: %v", err)
	}

	planCase, err := format.ReadCaseFile(filepath.Join(casesDir, "plan-I20-seq-7.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	planRoles := evidenceByID(planCase)
	if !strings.Contains(planRoles[metronome.EvidenceProposal].Summary, "Predicted tier: 1") {
		t.Errorf("expected lowered predicted tier 1 in proposal summary, got:\n%s", planRoles[metronome.EvidenceProposal].Summary)
	}
	if !strings.Contains(planRoles[metronome.EvidenceTierPolicy].Summary, "Item predicted tier: 1") {
		t.Errorf("expected lowered predicted tier 1 in tier-policy summary, got:\n%s", planRoles[metronome.EvidenceTierPolicy].Summary)
	}

	f21, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F21-seq-13.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	f21Roles := evidenceByID(f21)
	if !strings.Contains(f21Roles[metronome.EvidenceSlice].Summary, "Status: approved") {
		t.Errorf("keeps_review=true should still mark slice approved, got:\n%s", f21Roles[metronome.EvidenceSlice].Summary)
	}

	f22, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F22-seq-16.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	f22Roles := evidenceByID(f22)
	if !strings.Contains(f22Roles[metronome.EvidenceSlice].Summary, "Status: pr_open") {
		t.Errorf("approval_withdrawn should return slice status to pr_open, got:\n%s", f22Roles[metronome.EvidenceSlice].Summary)
	}
	if strings.Contains(f22Roles[metronome.EvidenceReview].Summary, "APPROVED") ||
		strings.Contains(f22Roles[metronome.EvidenceReview].Summary, "(status: approved)") ||
		!strings.Contains(f22Roles[metronome.EvidenceReview].Summary, "(status: withdrawn)") ||
		!strings.Contains(f22Roles[metronome.EvidenceReview].Summary, "prior_approval_withdrawn=true") {
		t.Errorf("approval_withdrawn should render withdrawn and clear APPROVED, got:\n%s", f22Roles[metronome.EvidenceReview].Summary)
	}

	f23, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F23-seq-20.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	f23Roles := evidenceByID(f23)
	if strings.Contains(f23Roles[metronome.EvidenceReview].Summary, "STALE_COMMENT_BEFORE_REWORK_FIXED") ||
		strings.Contains(f23Roles[metronome.EvidenceReview].Summary, "STALE_RUNNER_NOTE_BEFORE_REWORK_FIXED") ||
		strings.Contains(f23Roles[metronome.EvidenceReview].Summary, "Checks: green") ||
		strings.Contains(f23Roles[metronome.EvidenceReview].Summary, "approved_head=") ||
		strings.Contains(f23Roles[metronome.EvidenceReview].Summary, "APPROVED") {
		t.Errorf("rework_fixed should clear prior head checks, approval, comments and runner notes, got:\n%s", f23Roles[metronome.EvidenceReview].Summary)
	}

	f24, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F24-seq-24.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	f24Roles := evidenceByID(f24)
	rev24 := f24Roles[metronome.EvidenceReview].Summary
	if !strings.Contains(rev24, "acme/app#101 (status: open) head=bbbb1111") ||
		strings.Contains(rev24, "Checks: green") ||
		strings.Contains(rev24, "approved_head=") ||
		strings.Contains(rev24, "APPROVED") {
		t.Errorf("replacement PR 101 carried stale checks or approval from PR 100:\n%s", rev24)
	}

	adoptAndAmend := []metronome.Event{
		{
			Seq: 1, ID: "A1", Type: "workstream_created", At: ts("2026-04-04T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "A2", Type: "pr_adopted", At: ts("2026-04-04T09:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":  "acme",
				"item_id":     "IADOPT",
				"title":       "Adopted PR item",
				"intent":      "Verify adopted PR slices never claim confirmed tier 0.",
				"owner":       "pat@example.com",
				"slice_id":    "IADOPT.1",
				"slice_title": "Original adopted slice",
				"repo":        "acme/app",
				"number":      55,
				"head_sha":    "1111aaaa",
			}),
		},
		{
			Seq: 3, ID: "A3", Type: "flag_raised", At: ts("2026-04-04T09:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "FADOPT",
				"subject":  map[string]any{"kind": "item", "id": "IADOPT"},
				"ask":      "answer",
				"question": "Check adopted item plan tier wording?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 4, ID: "A4", Type: "flag_resolved", At: ts("2026-04-04T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "FADOPT", "answer": "Unconfirmed", "resolution": "answered",
			}),
		},
		{
			Seq: 5, ID: "A5", Type: "amend_proposed", At: ts("2026-04-04T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "IADOPT",
				"approver": "pat@example.com",
				"slices": []map[string]any{{
					"replaces": 1,
					"title":    "Replaced slice via amend",
					"repo":     "acme/app",
					"criteria": []string{"Fresh replacement slice"},
				}},
			}),
		},
		{
			Seq: 6, ID: "A6", Type: "amend_approved", At: ts("2026-04-04T09:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":   "IADOPT",
				"revision":  5,
				"slice_ids": []string{"IADOPT.1"},
			}),
		},
		{
			Seq: 7, ID: "A7", Type: "flag_raised", At: ts("2026-04-04T09:07:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "FAMEND",
				"subject":  map[string]any{"kind": "slice", "id": "IADOPT.1"},
				"ask":      "answer",
				"question": "Check replaced slice cleared old adopted PR 55?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 8, ID: "A8", Type: "flag_resolved", At: ts("2026-04-04T09:08:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "FAMEND", "answer": "Cleared", "resolution": "answered",
			}),
		},
	}

	adoptDir := t.TempDir()
	adoptCases := filepath.Join(adoptDir, "cases")
	adoptDec := filepath.Join(adoptDir, "decisions.json")
	if _, err := metronome.ExportEvents(adoptAndAmend, metronome.Options{Workstream: "acme"}, adoptCases, adoptDec); err != nil {
		t.Fatalf("adoptAndAmend ExportEvents failed: %v", err)
	}

	fAdopt, err := format.ReadCaseFile(filepath.Join(adoptCases, "ask-FADOPT-seq-3.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	fAdoptRoles := evidenceByID(fAdopt)
	if strings.Contains(fAdoptRoles[metronome.EvidencePlan].Summary, "Confirmed tier:") ||
		!strings.Contains(fAdoptRoles[metronome.EvidencePlan].Summary, "Tier: unconfirmed") {
		t.Errorf("adopted item must not report Confirmed tier, got:\n%s", fAdoptRoles[metronome.EvidencePlan].Summary)
	}

	fAmend, err := format.ReadCaseFile(filepath.Join(adoptCases, "ask-FAMEND-seq-7.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	fAmendRoles := evidenceByID(fAmend)
	if _, hasReview := fAmendRoles[metronome.EvidenceReview]; hasReview {
		t.Errorf("amend-replaced slice IADOPT.1 retained stale PR review state:\n%s", fAmendRoles[metronome.EvidenceReview].Summary)
	}
	if !strings.Contains(fAmendRoles[metronome.EvidenceSlice].Summary, "Status: queued") {
		t.Errorf("amend-replaced slice should reset to queued, got:\n%s", fAmendRoles[metronome.EvidenceSlice].Summary)
	}

	extraReplay := []metronome.Event{
		{
			Seq: 1, ID: "X1", Type: "workstream_created", At: ts("2026-04-05T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "X2", Type: "item_added", At: ts("2026-04-05T09:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "I30",
				"title":          "Metadata clear, appended amend slice and planned release",
				"intent":         "Verify cleared metadata, appended amend slice IDs and planned release membership.",
				"labels":         []string{"CLEARED_LABEL_V1"},
				"after":          []string{"CLEARED_AFTER_V1"},
				"prs":            []string{"acme/app#1"},
				"owner":          "pat@example.com",
				"predicted_tier": 2,
			}),
		},
		{
			Seq: 3, ID: "X3", Type: "item_updated", At: ts("2026-04-05T09:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I30",
				"title":   "Metadata clear, appended amend slice and planned release",
				"intent":  "Verify cleared metadata, appended amend slice IDs and planned release membership.",
				"after":   []string{"PRESERVED_DURING_PLANNING_REFRESH"},
			}),
		},
		{
			Seq: 4, ID: "X4", Type: "plan_started", At: ts("2026-04-05T09:02:20Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I30", "workstream": "acme"}),
		},
		{
			Seq: 5, ID: "X5", Type: "item_updated", At: ts("2026-04-05T09:02:40Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I30",
				"title":   "Metadata clear, appended amend slice and planned release",
				"intent":  "Verify cleared metadata, appended amend slice IDs and planned release membership.",
			}),
		},
		{
			Seq: 6, ID: "X6", Type: "plan_proposed", At: ts("2026-04-05T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I30",
				"approver": "pat@example.com",
				"slices":   []map[string]any{{"title": "Base slice", "repo": "acme/app", "criteria": []string{"Base"}}},
			}),
		},
		{
			Seq: 7, ID: "X7", Type: "plan_approved", At: ts("2026-04-05T09:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":        "I30",
				"revision":       6,
				"confirmed_tier": 2,
				"slice_ids":      []string{"I30.1"},
			}),
		},
		{
			Seq: 8, ID: "X8", Type: "amend_proposed", At: ts("2026-04-05T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I30",
				"approver": "pat@example.com",
				"slices": []map[string]any{
					{"replaces": 1, "title": "Base slice patched", "repo": "acme/app", "criteria": []string{"Base v2"}},
					{"title": "Appended slice two", "repo": "acme/app", "criteria": []string{"Second slice"}},
				},
			}),
		},
		{
			Seq: 9, ID: "X9", Type: "amend_approved", At: ts("2026-04-05T09:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I30",
				"revision": 8,
			}),
		},
		{
			Seq: 10, ID: "X10", Type: "planned_release_created", At: ts("2026-04-05T09:07:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"release_id": "REL1",
				"workstream": "acme",
				"name":       "Q2 quota wave",
				"members":    []map[string]any{{"item_id": "I30"}},
			}),
		},
		{
			Seq: 11, ID: "X11", Type: "planned_release_started", At: ts("2026-04-05T09:08:00Z"),
			Data: mustRawJSON(t, map[string]any{"release_id": "REL1"}),
		},
		{
			Seq: 12, ID: "X12", Type: "flag_raised", At: ts("2026-04-05T09:09:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F30",
				"subject":  map[string]any{"kind": "slice", "id": "I30.2"},
				"ask":      "answer",
				"question": "Check appended slice I30.2, cleared item metadata and planned release status?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 13, ID: "X13", Type: "flag_resolved", At: ts("2026-04-05T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F30", "answer": "All present", "resolution": "answered",
			}),
		},
	}

	extraDir := t.TempDir()
	extraCases := filepath.Join(extraDir, "cases")
	extraDec := filepath.Join(extraDir, "decisions.json")
	if _, err := metronome.ExportEvents(extraReplay, metronome.Options{Workstream: "acme"}, extraCases, extraDec); err != nil {
		t.Fatalf("extraReplay ExportEvents failed: %v", err)
	}

	f30, err := format.ReadCaseFile(filepath.Join(extraCases, "ask-F30-seq-12.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	f30Roles := evidenceByID(f30)
	for _, cleared := range []string{"CLEARED_LABEL_V1", "CLEARED_AFTER_V1", "acme/app#1"} {
		if strings.Contains(f30Roles[metronome.EvidenceItem].Summary, cleared) {
			t.Errorf("cleared metadata %q persisted in item role:\n%s", cleared, f30Roles[metronome.EvidenceItem].Summary)
		}
	}
	if !strings.Contains(f30Roles[metronome.EvidenceItem].Summary, "PRESERVED_DURING_PLANNING_REFRESH") {
		t.Errorf("planningRefresh item_updated cleared after dependency:\n%s", f30Roles[metronome.EvidenceItem].Summary)
	}
	if !strings.Contains(f30Roles[metronome.EvidencePlan].Summary, "Slice 2 (I30.2): Appended slice two") {
		t.Errorf("appended amend slice I30.2 missing from plan role:\n%s", f30Roles[metronome.EvidencePlan].Summary)
	}
	if !strings.Contains(f30Roles[metronome.EvidenceSlice].Summary, "Appended slice two") {
		t.Errorf("appended amend slice I30.2 missing from slice role:\n%s", f30Roles[metronome.EvidenceSlice].Summary)
	}
	if !strings.Contains(f30Roles[metronome.EvidenceRelease].Summary, "Planned release: Q2 quota wave (started)") {
		t.Errorf("planned release membership missing from release role:\n%s", f30Roles[metronome.EvidenceRelease].Summary)
	}
}

func TestExportAppliesAmendDecisionChangesGuardsStaleRefineAsksAndClearsFinishedRefineStatus(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "workstream_created", At: ts("2026-04-06T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "E2", Type: "item_added", At: ts("2026-04-06T09:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "I40",
				"title":          "Refine close guard and amend decision change",
				"intent":         "Ensure stale closed_without_answer refine asks never mispair and amend_approved applies decision changes.",
				"after":          []string{"STALE_AFTER_BEFORE_POST_REFINE_EDIT"},
				"owner":          "pat@example.com",
				"predicted_tier": 2,
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "refine_started", At: ts("2026-04-06T09:02:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I40", "workstream": "acme"}),
		},
		{
			Seq: 4, ID: "E4", Type: "refine_decided", At: ts("2026-04-06T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id":  "R40",
				"item_id": "I40",
				"flag_id": "F40",
				"decision": map[string]any{
					"outcome":  "go",
					"reason":   "First refine",
					"owner":    "pat@example.com",
					"tier":     2,
					"criteria": []string{"Criterion 1"},
				},
			}),
		},
		{
			Seq: 5, ID: "E5", Type: "flag_raised", At: ts("2026-04-06T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F40",
				"subject":  map[string]any{"kind": "item", "id": "I40"},
				"ask":      "verify",
				"question": "Accept first refine?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 6, ID: "E6", Type: "flag_resolved", At: ts("2026-04-06T09:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F40",
				"answer":     "superseded without accept",
				"resolution": "closed_without_answer",
			}),
		},
		{
			Seq: 7, ID: "E7", Type: "heartbeat", At: ts("2026-04-06T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R40", "note": "intervening event"}),
		},
		{
			Seq: 8, ID: "E8", Type: "refine_accepted", At: ts("2026-04-06T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I40",
				"by":      "pat@example.com",
				"outcome": "go",
			}),
		},
		{
			Seq: 9, ID: "E9", Type: "item_updated", At: ts("2026-04-06T09:11:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I40",
				"title":   "Refine close guard and amend decision change",
				"intent":  "Ensure stale closed_without_answer refine asks never mispair and amend_approved applies decision changes.",
			}),
		},
		{
			Seq: 10, ID: "E10", Type: "plan_proposed", At: ts("2026-04-06T09:12:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I40",
				"approver": "pat@example.com",
				"slices":   []map[string]any{{"title": "Slice 1", "repo": "acme/app", "criteria": []string{"Criterion 1"}}},
				"decisions": []map[string]any{{
					"question": "Storage backend?",
					"options":  []string{"sqlite", "postgres"},
					"assumed":  "sqlite",
					"affects":  []int{1},
				}},
			}),
		},
		{
			Seq: 11, ID: "E11", Type: "plan_approved", At: ts("2026-04-06T09:13:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":        "I40",
				"revision":       10,
				"confirmed_tier": 2,
				"slice_ids":      []string{"I40.1"},
			}),
		},
		{
			Seq: 12, ID: "E12", Type: "amend_queued", At: ts("2026-04-06T09:14:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I40",
				"affected": []int{1},
				"changes":  []map[string]any{{"decision": 1, "previous": "sqlite", "answer": "postgres"}},
			}),
		},
		{
			Seq: 13, ID: "E13", Type: "amend_proposed", At: ts("2026-04-06T09:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I40",
				"approver": "pat@example.com",
				"slices":   []map[string]any{{"replaces": 1, "title": "Slice 1 postgres", "repo": "acme/app", "criteria": []string{"Criterion 1"}}},
			}),
		},
		{
			Seq: 14, ID: "E14", Type: "amend_approved", At: ts("2026-04-06T09:16:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I40",
				"revision": 13,
			}),
		},
		{
			Seq: 15, ID: "E15", Type: "flag_raised", At: ts("2026-04-06T09:17:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F41",
				"subject":  map[string]any{"kind": "item", "id": "I40"},
				"ask":      "answer",
				"question": "Verify post-amend decision answer and post-refine cleared after?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 16, ID: "E16", Type: "flag_resolved", At: ts("2026-04-06T09:18:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F41", "answer": "Confirmed", "resolution": "answered",
			}),
		},
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decisionsPath := filepath.Join(outDir, "decisions.json")

	res, err := metronome.ExportEvents(events, metronome.Options{Workstream: "acme"}, casesDir, decisionsPath)
	if err != nil {
		t.Fatalf("ExportEvents failed: %v", err)
	}
	if res.CasesWritten != 3 {
		t.Fatalf("CasesWritten = %d, want 3 (plan-I40, amend-I40, ask-F41; stale F40 must not mispair)", res.CasesWritten)
	}

	f41, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F41-seq-15.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	f41Roles := evidenceByID(f41)
	if strings.Contains(f41Roles[metronome.EvidenceItem].Summary, "STALE_AFTER_BEFORE_POST_REFINE_EDIT") {
		t.Errorf("post-refine item_updated failed to clear stale after dependency:\n%s", f41Roles[metronome.EvidenceItem].Summary)
	}
	if !strings.Contains(f41Roles[metronome.EvidencePlan].Summary, "Storage backend? -> postgres (overridden from \"sqlite\")") {
		t.Errorf("amend_approved failed to apply queuedAmendChanges to approvedDecisions:\n%s", f41Roles[metronome.EvidencePlan].Summary)
	}

	sendBackRefresh := []metronome.Event{
		{
			Seq: 1, ID: "S1", Type: "workstream_created", At: ts("2026-04-07T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "S2", Type: "item_added", At: ts("2026-04-07T09:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream":     "acme",
				"item_id":        "I50",
				"title":          "Send-back refresh item",
				"intent":         "Preserve after and prs across in-flight refresh following refine_sent_back.",
				"after":          []string{"KEEP_DEP_AFTER_SEND_BACK"},
				"prs":            []string{"acme/app#77"},
				"owner":          "pat@example.com",
				"predicted_tier": 2,
			}),
		},
		{
			Seq: 3, ID: "S3", Type: "refine_started", At: ts("2026-04-07T09:02:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I50", "workstream": "acme"}),
		},
		{
			Seq: 4, ID: "S4", Type: "refine_claimed", At: ts("2026-04-07T09:02:10Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R50", "item_id": "I50"}),
		},
		{
			Seq: 5, ID: "S5", Type: "refine_decided", At: ts("2026-04-07T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id":  "R50",
				"item_id": "I50",
				"flag_id": "F50",
				"decision": map[string]any{
					"outcome":  "go",
					"reason":   "Initial refine",
					"owner":    "pat@example.com",
					"tier":     2,
					"criteria": []string{"C1"},
				},
			}),
		},
		{
			Seq: 6, ID: "S6", Type: "run_closed", At: ts("2026-04-07T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R50", "reason": "reported"}),
		},
		{
			Seq: 7, ID: "S7", Type: "flag_raised", At: ts("2026-04-07T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F50",
				"subject":  map[string]any{"kind": "item", "id": "I50"},
				"ask":      "verify",
				"question": "Accept initial refine?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 8, ID: "S8", Type: "flag_resolved", At: ts("2026-04-07T09:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":    "F50",
				"answer":     "sent back",
				"resolution": "closed_without_answer",
			}),
		},
		{
			Seq: 9, ID: "S9", Type: "refine_sent_back", At: ts("2026-04-07T09:04:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I50", "reason": "Include migration check"}),
		},
		{
			Seq: 10, ID: "S10", Type: "item_updated", At: ts("2026-04-07T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I50",
				"title":   "Send-back refresh item updated",
				"intent":  "Preserve after and prs across in-flight refresh following refine_sent_back.",
				"labels":  []string{"refreshed"},
			}),
		},
		{
			Seq: 11, ID: "S11", Type: "refine_decided", At: ts("2026-04-07T09:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id":  "R51",
				"item_id": "I50",
				"flag_id": "F51",
				"decision": map[string]any{
					"outcome":  "go",
					"reason":   "Second refine",
					"owner":    "pat@example.com",
					"tier":     2,
					"criteria": []string{"C1", "C2"},
				},
			}),
		},
		{
			Seq: 12, ID: "S12", Type: "flag_raised", At: ts("2026-04-07T09:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F51",
				"subject":  map[string]any{"kind": "item", "id": "I50"},
				"ask":      "verify",
				"question": "Accept second refine?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 13, ID: "S13", Type: "flag_resolved", At: ts("2026-04-07T09:07:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F51", "answer": "Agreed", "resolution": "answered",
			}),
		},
	}

	checkRefresh := func(t *testing.T, events []metronome.Event) {
		t.Helper()
		dir := t.TempDir()
		cases := filepath.Join(dir, "cases")
		if _, err := metronome.ExportEvents(events, metronome.Options{Workstream: "acme"}, cases, filepath.Join(dir, "decisions.json")); err != nil {
			t.Fatal(err)
		}
		next, err := format.ReadCaseFile(filepath.Join(cases, "ask-F51-seq-12.case.json"))
		if err != nil {
			t.Fatal(err)
		}
		item := evidenceByID(next)[metronome.EvidenceItem].Summary
		for _, want := range []string{"Send-back refresh item updated", "Labels: refreshed", "KEEP_DEP_AFTER_SEND_BACK", "acme/app#77"} {
			if !strings.Contains(item, want) {
				t.Errorf("missing %q in refreshed evidence:\n%s", want, item)
			}
		}
		if strings.Contains(item, "IGNORED_DEP") || strings.Contains(item, "acme/app#99") {
			t.Errorf("refresh changed dependencies or PRs:\n%s", item)
		}
	}
	t.Run("refresh after send-back preserves omitted links", func(t *testing.T) {
		checkRefresh(t, sendBackRefresh)
	})
	t.Run("refresh after send-back ignores explicit link changes", func(t *testing.T) {
		events := slices.Clone(sendBackRefresh)
		i := slices.IndexFunc(events, func(e metronome.Event) bool { return e.Type == "item_updated" })
		if i < 0 {
			t.Fatal("missing refresh event")
		}
		var update map[string]any
		if err := json.Unmarshal(events[i].Data, &update); err != nil {
			t.Fatal(err)
		}
		update["after"] = []string{"IGNORED_DEP"}
		update["prs"] = []string{"acme/app#99"}
		events[i].Data = mustRawJSON(t, update)
		checkRefresh(t, events)
	})

	manualDone := []metronome.Event{
		{
			Seq: 1, ID: "M1", Type: "workstream_created", At: ts("2026-04-08T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "M2", Type: "item_added", At: ts("2026-04-08T09:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I60", "title": "Manual completion stage text",
				"intent": "Ensure manual deploy_recorded and release_done clear waiting lines.", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 3, ID: "M3", Type: "deploy_started", At: ts("2026-04-08T09:02:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I60"}),
		},
		{
			Seq: 4, ID: "M4", Type: "deploy_recorded", At: ts("2026-04-08T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I60"}),
		},
		{
			Seq: 5, ID: "M5", Type: "item_awaits_release", At: ts("2026-04-08T09:04:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I60"}),
		},
		{
			Seq: 6, ID: "M6", Type: "release_done", At: ts("2026-04-08T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I60"}),
		},
		{
			Seq: 7, ID: "M7", Type: "flag_raised", At: ts("2026-04-08T09:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F60", "subject": map[string]any{"kind": "item", "id": "I60"},
				"ask": "answer", "question": "Post-completion check?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 8, ID: "M8", Type: "flag_resolved", At: ts("2026-04-08T09:07:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F60", "answer": "Done", "resolution": "answered"}),
		},
	}
	mdDir := t.TempDir()
	mdCases := filepath.Join(mdDir, "cases")
	mdDec := filepath.Join(mdDir, "decisions.json")
	if _, err := metronome.ExportEvents(manualDone, metronome.Options{Workstream: "acme"}, mdCases, mdDec); err != nil {
		t.Fatalf("manualDone ExportEvents failed: %v", err)
	}
	f60, err := format.ReadCaseFile(filepath.Join(mdCases, "ask-F60-seq-7.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	f60Roles := evidenceByID(f60)
	if strings.Contains(f60Roles[metronome.EvidenceDeploy].Summary, "waiting for deploy report") {
		t.Errorf("completed deploy still printed waiting line:\n%s", f60Roles[metronome.EvidenceDeploy].Summary)
	}
	if strings.Contains(f60Roles[metronome.EvidenceRelease].Summary, "awaiting release verification") {
		t.Errorf("completed release still printed awaiting line:\n%s", f60Roles[metronome.EvidenceRelease].Summary)
	}
}

func TestExportTierPolicyScopesUnsetSettingsByQuestionStageAndDescribesUnrecordedApprovalKindNeutrally(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "S1", Type: "item_added", At: ts("2026-04-09T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I70", "title": "Stage-scoped policy check",
				"intent": "Verify unset settings appear only when governing", "owner": "pat@example.com",
				"predicted_tier": 2,
			}),
		},
		{
			Seq: 2, ID: "S2", Type: "refine_claimed", At: ts("2026-04-09T09:01:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R-REF", "item_id": "I70"}),
		},
		{
			Seq: 3, ID: "S3", Type: "refine_decided", At: ts("2026-04-09T09:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id": "R-REF", "item_id": "I70", "flag_id": "F-REF",
				"decision": map[string]any{"outcome": "go", "reason": "Ready to plan", "tier": 2},
			}),
		},
		{
			Seq: 4, ID: "S4", Type: "flag_raised", At: ts("2026-04-09T09:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-REF", "subject": map[string]any{"kind": "item", "id": "I70"},
				"ask": "verify", "question": "Confirm refinement?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 5, ID: "S5", Type: "flag_resolved", At: ts("2026-04-09T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-REF", "resolution": "closed_without_answer"}),
		},
		{
			Seq: 6, ID: "S6", Type: "refine_accepted", At: ts("2026-04-09T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I70", "by": "pat@example.com", "outcome": "go"}),
		},
		{
			Seq: 7, ID: "S7", Type: "plan_claimed", At: ts("2026-04-09T09:04:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R-PLAN", "item_id": "I70"}),
		},
		{
			Seq: 8, ID: "S8", Type: "plan_proposed", At: ts("2026-04-09T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I70",
				"approver": "pat@example.com",
				"slices":   []map[string]any{{"title": "Slice one", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 9, ID: "S9", Type: "run_closed", At: ts("2026-04-09T09:05:30Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R-PLAN"}),
		},
		{
			Seq: 10, ID: "S10", Type: "plan_approved", At: ts("2026-04-09T09:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I70", "revision": 8, "confirmed_tier": 2, "slice_ids": []string{"I70.1"},
			}),
		},
		{
			Seq: 11, ID: "S11", Type: "slice_claimed", At: ts("2026-04-09T09:07:00Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I70.1", "run_id": "R-EXEC", "stage": "execute"}),
		},
		{
			Seq: 12, ID: "S12", Type: "flag_raised", At: ts("2026-04-09T09:08:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-EXEC", "subject": map[string]any{"kind": "item", "id": "I70"},
				"ask": "verify", "question": "Confirm config key during implementation?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 13, ID: "S13", Type: "flag_resolved", At: ts("2026-04-09T09:09:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-EXEC", "answer": "Use RATE_LIMIT_MAX", "resolution": "answered"}),
		},
		{
			Seq: 14, ID: "S14", Type: "pr_opened", At: ts("2026-04-09T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I70.1", "repo": "acme/service", "number": 44, "head_sha": "11223344aabbccdd",
			}),
		},
		{
			Seq: 15, ID: "S15", Type: "checks_completed", At: ts("2026-04-09T09:11:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I70.1", "head_sha": "11223344aabbccdd", "success": true, "ready": true,
			}),
		},
		{
			Seq: 16, ID: "S16", Type: "pr_approved", At: ts("2026-04-09T09:12:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I70.1", "head_sha": "11223344aabbccdd", "by": "rev@example.com",
			}),
		},
		{
			Seq: 17, ID: "S17", Type: "flag_raised", At: ts("2026-04-09T09:13:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-MERGE", "subject": map[string]any{"kind": "item", "id": "I70"},
				"ask": "verify", "question": "Merge acme/service#44?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 18, ID: "S18", Type: "flag_resolved", At: ts("2026-04-09T09:14:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-MERGE", "answer": "Merge now", "resolution": "answered"}),
		},
		{
			Seq: 19, ID: "S19", Type: "pr_merged", At: ts("2026-04-09T09:15:00Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I70.1", "merge_commit": "deadbeef12345678"}),
		},
		{
			Seq: 20, ID: "S20", Type: "deploy_started", At: ts("2026-04-09T09:16:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I70"}),
		},
		{
			Seq: 21, ID: "S21", Type: "deploy_reported", At: ts("2026-04-09T09:17:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I70",
				"result":  map[string]any{"verdict": "failed", "summary": "Canary error spike", "build": "b-1"},
			}),
		},
		{
			Seq: 22, ID: "S22", Type: "flag_raised", At: ts("2026-04-09T09:18:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-DEPLOY", "subject": map[string]any{"kind": "item", "id": "I70"},
				"ask": "verify", "question": "Deploy failed; choose recovery.", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 23, ID: "S23", Type: "flag_resolved", At: ts("2026-04-09T09:19:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-DEPLOY", "answer": "fix-forward", "resolution": "answered"}),
		},
		{
			Seq: 24, ID: "S24", Type: "deploy_fix_forward", At: ts("2026-04-09T09:19:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I70", "flag_id": "F-DEPLOY"}),
		},
		{
			Seq: 25, ID: "S25", Type: "amend_proposed", At: ts("2026-04-09T09:20:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I70",
				"approver": "pat@example.com",
				"slices":   []map[string]any{{"replaces": 0, "title": "Fix canary regression", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 26, ID: "S26", Type: "amend_approved", At: ts("2026-04-09T09:21:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I70", "revision": 25}),
		},
		{
			Seq: 27, ID: "S27", Type: "flag_raised", At: ts("2026-04-09T09:22:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-REOPEN-EXEC", "subject": map[string]any{"kind": "item", "id": "I70"},
				"ask": "answer", "question": "Reopened execution question?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 28, ID: "S28", Type: "flag_resolved", At: ts("2026-04-09T09:23:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-REOPEN-EXEC", "answer": "Patch retry loop", "resolution": "answered"}),
		},
		{
			Seq: 29, ID: "S29", Type: "pr_opened", At: ts("2026-04-09T09:24:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I70.2", "repo": "acme/service", "number": 45, "head_sha": "55667788eeddccbb",
			}),
		},
		{
			Seq: 30, ID: "S30", Type: "pr_merged", At: ts("2026-04-09T09:25:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I70.2", "merge_commit": "feedface87654321",
				"auto_merge": map[string]any{"approved_by": "bot"},
			}),
		},
		{
			Seq: 31, ID: "S31", Type: "item_awaits_release", At: ts("2026-04-09T09:26:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I70"}),
		},
		{
			Seq: 32, ID: "S32", Type: "release_reported", At: ts("2026-04-09T09:27:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I70", "outcome": "released", "summary": "Deployed build b-2",
			}),
		},
		{
			Seq: 33, ID: "S33", Type: "flag_raised", At: ts("2026-04-09T09:28:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-REL", "subject": map[string]any{"kind": "item", "id": "I70"},
				"ask": "verify", "question": "Sign off release of I70?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 34, ID: "S34", Type: "flag_resolved", At: ts("2026-04-09T09:29:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-REL", "answer": "Signed off", "resolution": "answered"}),
		},
		{
			Seq: 35, ID: "S35", Type: "item_added", At: ts("2026-04-09T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I71", "title": "Reopened after clean deploy and failed release",
				"intent": "Verify closed deploy/release runs without run_closed do not shadow merge or pre-release",
				"owner":  "pat@example.com", "predicted_tier": 2,
			}),
		},
		{
			Seq: 36, ID: "S36", Type: "plan_proposed", At: ts("2026-04-09T10:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I71", "approver": "pat@example.com",
				"slices": []map[string]any{{"title": "Initial slice", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 37, ID: "S37", Type: "plan_approved", At: ts("2026-04-09T10:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I71", "revision": 36, "confirmed_tier": 2, "slice_ids": []string{"I71.1"},
			}),
		},
		{
			Seq: 38, ID: "S38", Type: "pr_opened", At: ts("2026-04-09T10:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I71.1", "repo": "acme/service", "number": 50, "head_sha": "aaaa1111bbbb2222",
			}),
		},
		{
			Seq: 39, ID: "S39", Type: "pr_merged", At: ts("2026-04-09T10:04:00Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I71.1", "merge_commit": "cccc3333dddd4444"}),
		},
		{
			Seq: 40, ID: "S40", Type: "deploy_claimed", At: ts("2026-04-09T10:05:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R-DP-NO-CLOSE", "item_id": "I71"}),
		},
		{
			Seq: 41, ID: "S41", Type: "deploy_reported", At: ts("2026-04-09T10:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I71",
				"result":  map[string]any{"verdict": "passed", "summary": "Canary clean", "build": "b-10"},
			}),
		},
		{
			Seq: 42, ID: "S42", Type: "flag_raised", At: ts("2026-04-09T10:07:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-PREREL", "subject": map[string]any{"kind": "item", "id": "I71"},
				"ask": "answer", "question": "Proceed to release soak?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 43, ID: "S43", Type: "flag_resolved", At: ts("2026-04-09T10:08:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-PREREL", "answer": "Proceed", "resolution": "answered"}),
		},
		{
			Seq: 44, ID: "S44", Type: "release_claimed", At: ts("2026-04-09T10:09:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R-REL-NO-CLOSE", "item_id": "I71"}),
		},
		{
			Seq: 45, ID: "S45", Type: "release_reported", At: ts("2026-04-09T10:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I71", "outcome": "failed", "reason": "Soak error",
			}),
		},
		{
			Seq: 46, ID: "S46", Type: "release_fix_forward", At: ts("2026-04-09T10:11:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I71"}),
		},
		{
			Seq: 47, ID: "S47", Type: "amend_proposed", At: ts("2026-04-09T10:12:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I71", "approver": "pat@example.com",
				"slices": []map[string]any{{"replaces": 0, "title": "Fix soak error", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 48, ID: "S48", Type: "amend_approved", At: ts("2026-04-09T10:13:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I71", "revision": 47}),
		},
		{
			Seq: 49, ID: "S49", Type: "pr_opened", At: ts("2026-04-09T10:14:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I71.2", "repo": "acme/service", "number": 51, "head_sha": "eeee5555ffff6666",
			}),
		},
		{
			Seq: 50, ID: "S50", Type: "flag_raised", At: ts("2026-04-09T10:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-FF-MERGE", "subject": map[string]any{"kind": "item", "id": "I71"},
				"ask": "decide", "question": "Merge fix-forward PR #51?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 51, ID: "S51", Type: "flag_resolved", At: ts("2026-04-09T10:16:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-FF-MERGE", "answer": "Merge", "resolution": "answered"}),
		},
		{
			Seq: 52, ID: "S52", Type: "item_added", At: ts("2026-04-09T11:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I72", "title": "Plan sent back with queued true after deploy",
				"intent": "Verify plan_sent_back resets deploy, release, and open run state back to plan stage",
				"owner":  "pat@example.com", "predicted_tier": 2,
			}),
		},
		{
			Seq: 53, ID: "S53", Type: "planned_release_created", At: ts("2026-04-09T11:00:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"release_id": "REL-72", "name": "v72",
				"members": []map[string]any{{"item_id": "I72"}},
			}),
		},
		{
			Seq: 54, ID: "S54", Type: "plan_proposed", At: ts("2026-04-09T11:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I72", "approver": "pat@example.com",
				"slices": []map[string]any{{"title": "First attempt", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 55, ID: "S55", Type: "plan_approved", At: ts("2026-04-09T11:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I72", "revision": 54, "confirmed_tier": 2, "slice_ids": []string{"I72.1"},
			}),
		},
		{
			Seq: 56, ID: "S56", Type: "deploy_claimed", At: ts("2026-04-09T11:03:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R-SB-DP", "item_id": "I72"}),
		},
		{
			Seq: 57, ID: "S57", Type: "deploy_reported", At: ts("2026-04-09T11:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I72",
				"result":  map[string]any{"verdict": "passed", "summary": "Canary clean", "build": "b-72"},
			}),
		},
		{
			Seq: 58, ID: "S58", Type: "plan_sent_back", At: ts("2026-04-09T11:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I72", "revision": 54, "reason": "Replan from scratch", "queued": true, "slice_ids": []string{"I72.1"},
			}),
		},
		{
			Seq: 59, ID: "S59", Type: "flag_raised", At: ts("2026-04-09T11:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-SENT-BACK-READY", "subject": map[string]any{"kind": "item", "id": "I72"},
				"ask": "verify", "question": "Confirm scope before replanning I72?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 60, ID: "S60", Type: "flag_resolved", At: ts("2026-04-09T11:07:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-SENT-BACK-READY", "answer": "Confirmed", "resolution": "answered"}),
		},
		{
			Seq: 61, ID: "S61", Type: "plan_proposed", At: ts("2026-04-09T11:08:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I72", "approver": "pat@example.com",
				"slices": []map[string]any{{"title": "Replanned slice", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 62, ID: "S62", Type: "plan_approved", At: ts("2026-04-09T11:09:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I72", "revision": 61, "confirmed_tier": 2, "slice_ids": []string{"I72.1"},
			}),
		},
		{
			Seq: 63, ID: "S63", Type: "slice_claimed", At: ts("2026-04-09T11:10:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R-SL-72", "slice_id": "I72.1"}),
		},
		{
			Seq: 64, ID: "S64", Type: "pr_opened", At: ts("2026-04-09T11:11:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I72.1", "repo": "acme/service", "number": 72, "head_sha": "7272aaaa",
			}),
		},
		{
			Seq: 65, ID: "S65", Type: "pr_ended", At: ts("2026-04-09T11:12:00Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I72.1"}),
		},
		{
			Seq: 66, ID: "S66", Type: "flag_raised", At: ts("2026-04-09T11:13:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-SLICE-CLOSED-PR", "subject": map[string]any{"kind": "slice", "id": "I72.1"},
				"ask": "answer", "question": "Reopen or open replacement PR?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 67, ID: "S67", Type: "flag_resolved", At: ts("2026-04-09T11:14:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-SLICE-CLOSED-PR", "answer": "Open replacement", "resolution": "answered"}),
		},
		{
			Seq: 68, ID: "S68", Type: "pr_opened", At: ts("2026-04-09T11:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I72.1", "repo": "acme/service", "number": 73, "head_sha": "7373bbbb",
			}),
		},
		{
			Seq: 69, ID: "S69", Type: "pr_merged", At: ts("2026-04-09T11:16:00Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I72.1", "merge_commit": "7373cccc"}),
		},
		{
			Seq: 70, ID: "S70", Type: "flag_raised", At: ts("2026-04-09T11:17:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-SLICE-POST-MERGE", "subject": map[string]any{"kind": "slice", "id": "I72.1"},
				"ask": "verify", "question": "Verify post-merge slice rollout?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 71, ID: "S71", Type: "flag_resolved", At: ts("2026-04-09T11:18:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-SLICE-POST-MERGE", "answer": "Verified", "resolution": "answered"}),
		},
		{
			Seq: 72, ID: "S72", Type: "workstream_refine_confirm_set", At: ts("2026-04-09T11:18:10Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme", "confirm_above": 2}),
		},
		{
			Seq: 73, ID: "S73", Type: "workstream_rank_confirm_set", At: ts("2026-04-09T11:18:20Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme", "confirm_above": 3}),
		},
		{
			Seq: 74, ID: "S74", Type: "planned_release_started", At: ts("2026-04-09T11:18:30Z"),
			Data: mustRawJSON(t, map[string]any{"release_id": "REL-72"}),
		},
		{
			Seq: 75, ID: "S75", Type: "flag_raised", At: ts("2026-04-09T11:19:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F-CONFIRMED-THRESHOLDS", "subject": map[string]any{"kind": "item", "id": "I72"},
				"ask": "verify", "question": "Sign off planned release REL-72 for I72?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 76, ID: "S76", Type: "flag_resolved", At: ts("2026-04-09T11:20:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F-CONFIRMED-THRESHOLDS", "answer": "Signed off", "resolution": "answered"}),
		},
	}

	dir := t.TempDir()
	casesDir := filepath.Join(dir, "cases")
	decPath := filepath.Join(dir, "decisions.json")
	if _, err := metronome.ExportEvents(events, metronome.Options{Workstream: "acme"}, casesDir, decPath); err != nil {
		t.Fatalf("ExportEvents failed: %v", err)
	}

	readCase := func(name string) map[string]format.Evidence {
		t.Helper()
		c, err := format.ReadCaseFile(filepath.Join(casesDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return evidenceByID(c)
	}

	for _, name := range []string{"ask-F-REF-seq-4.case.json", "plan-I70-seq-8.case.json", "amend-I70-seq-25.case.json"} {
		tp := readCase(name)[metronome.EvidenceTierPolicy].Summary
		if !strings.Contains(tp, "Plan gate: unknown (inherited from instance defaults)") {
			t.Errorf("%s missing governing plan gate unknown:\n%s", name, tp)
		}
		for _, forbidden := range []string{"auto-merge tiers", "Auto-merge tiers", "release claim tiers", "Release claim tiers", "deploy stage", "Deploy stage"} {
			if strings.Contains(tp, forbidden) {
				t.Errorf("%s leaked non-governing unset setting %q:\n%s", name, forbidden, tp)
			}
		}
	}

	for _, name := range []string{"ask-F-EXEC-seq-12.case.json", "ask-F-REOPEN-EXEC-seq-27.case.json"} {
		tp := readCase(name)[metronome.EvidenceTierPolicy].Summary
		if strings.Contains(tp, "unknown (inherited from instance defaults)") {
			t.Errorf("%s included unset gate unknowns during execution:\n%s", name, tp)
		}
	}

	mergeRoles := readCase("ask-F-MERGE-seq-17.case.json")
	mergeTP := mergeRoles[metronome.EvidenceTierPolicy].Summary
	if !strings.Contains(mergeTP, "Auto-merge tiers: unknown (inherited from instance defaults)") {
		t.Errorf("merge case missing governing auto-merge unknown:\n%s", mergeTP)
	}
	for _, forbidden := range []string{"Plan gate:", "release claim tiers", "deploy stage"} {
		if strings.Contains(mergeTP, forbidden) {
			t.Errorf("merge case included non-governing unset setting %q:\n%s", forbidden, mergeTP)
		}
	}
	mergeRV := mergeRoles[metronome.EvidenceReview].Summary
	if !strings.Contains(mergeRV, "approved_head=11223344aabbccdd (kind not recorded)") || strings.Contains(mergeRV, "unverified") {
		t.Errorf("merge case review role did not describe unrecorded approval kind neutrally:\n%s", mergeRV)
	}

	deployTP := readCase("ask-F-DEPLOY-seq-22.case.json")[metronome.EvidenceTierPolicy].Summary
	if !strings.Contains(deployTP, "Deploy stage: unknown (inherited from instance defaults)") {
		t.Errorf("deploy case missing governing deploy stage unknown:\n%s", deployTP)
	}
	for _, forbidden := range []string{"Plan gate:", "Auto-merge tiers", "auto-merge tiers", "release claim tiers", "Release claim tiers"} {
		if strings.Contains(deployTP, forbidden) {
			t.Errorf("deploy case included non-governing unset setting %q:\n%s", forbidden, deployTP)
		}
	}

	releaseRoles := readCase("ask-F-REL-seq-33.case.json")
	releaseTP := releaseRoles[metronome.EvidenceTierPolicy].Summary
	if !strings.Contains(releaseTP, "Release claim tiers: unknown (inherited from instance defaults); deploy stage: unknown (inherited from instance defaults)") {
		t.Errorf("release case missing governing release/deploy unknowns:\n%s", releaseTP)
	}
	for _, forbidden := range []string{"Plan gate:", "Auto-merge tiers", "auto-merge tiers"} {
		if strings.Contains(releaseTP, forbidden) {
			t.Errorf("release case included non-governing unset setting %q:\n%s", forbidden, releaseTP)
		}
	}
	releaseRV := releaseRoles[metronome.EvidenceReview].Summary
	if strings.Contains(releaseRV, "unverified") || strings.Contains(releaseRV, "approved_head=55667788eeddccbb") {
		t.Errorf("release case review role carried unverified wording or fabricated approval on unapproved auto_merge:\n%s", releaseRV)
	}

	preRelTP := readCase("ask-F-PREREL-seq-42.case.json")[metronome.EvidenceTierPolicy].Summary
	if !strings.Contains(preRelTP, "Release claim tiers: unknown (inherited from instance defaults); deploy stage: unknown (inherited from instance defaults)") {
		t.Errorf("pre-release case after passed deploy missing governing release/deploy unknowns:\n%s", preRelTP)
	}

	ffMergeTP := readCase("ask-F-FF-MERGE-seq-50.case.json")[metronome.EvidenceTierPolicy].Summary
	if !strings.Contains(ffMergeTP, "Auto-merge tiers: unknown (inherited from instance defaults)") {
		t.Errorf("fix-forward merge case missing governing auto-merge unknown:\n%s", ffMergeTP)
	}
	for _, forbidden := range []string{"Plan gate:", "release claim tiers", "Release claim tiers", "deploy stage", "Deploy stage"} {
		if strings.Contains(ffMergeTP, forbidden) {
			t.Errorf("fix-forward merge case included non-governing unset setting %q:\n%s", forbidden, ffMergeTP)
		}
	}

	sentBackRoles := readCase("ask-F-SENT-BACK-READY-seq-59.case.json")
	sentBackTP := sentBackRoles[metronome.EvidenceTierPolicy].Summary
	if !strings.Contains(sentBackTP, "Plan gate: unknown (inherited from instance defaults)") {
		t.Errorf("plan_sent_back queued=true case missing governing plan gate unknown:\n%s", sentBackTP)
	}
	for _, forbidden := range []string{"auto-merge tiers", "Auto-merge tiers", "release claim tiers", "Release claim tiers", "deploy stage", "Deploy stage"} {
		if strings.Contains(sentBackTP, forbidden) {
			t.Errorf("plan_sent_back queued=true case leaked non-governing unset setting %q:\n%s", forbidden, sentBackTP)
		}
	}
	if _, hasDeploy := sentBackRoles[metronome.EvidenceDeploy]; hasDeploy {
		t.Errorf("plan_sent_back queued=true case retained withdrawn deploy state")
	}
	if !strings.Contains(sentBackRoles[metronome.EvidenceRelease].Summary, "Planned release: v72 (planned)") {
		t.Errorf("plan_sent_back queued=true case lost planned release membership:\n%s", sentBackRoles[metronome.EvidenceRelease].Summary)
	}

	closedPRSliceTP := readCase("ask-F-SLICE-CLOSED-PR-seq-66.case.json")[metronome.EvidenceTierPolicy].Summary
	if strings.Contains(closedPRSliceTP, "unknown (inherited from instance defaults)") {
		t.Errorf("slice question after pr_ended leaked unset gate unknowns:\n%s", closedPRSliceTP)
	}

	postMergeSliceTP := readCase("ask-F-SLICE-POST-MERGE-seq-70.case.json")[metronome.EvidenceTierPolicy].Summary
	if !strings.Contains(postMergeSliceTP, "Release claim tiers: unknown (inherited from instance defaults); deploy stage: unknown (inherited from instance defaults)") {
		t.Errorf("slice question after pr_merged missing governing release/deploy unknowns:\n%s", postMergeSliceTP)
	}
	for _, forbidden := range []string{"Plan gate:", "Auto-merge tiers", "auto-merge tiers"} {
		if strings.Contains(postMergeSliceTP, forbidden) {
			t.Errorf("slice question after pr_merged leaked non-governing unset setting %q:\n%s", forbidden, postMergeSliceTP)
		}
	}

	configuredThresholdsRoles := readCase("ask-F-CONFIRMED-THRESHOLDS-seq-75.case.json")
	configuredThresholdsTP := configuredThresholdsRoles[metronome.EvidenceTierPolicy].Summary
	if !strings.Contains(configuredThresholdsTP, "Refine confirm above tier: 2; rank confirm above tier: 3") {
		t.Errorf("release case missing explicitly configured refine/rank confirm thresholds:\n%s", configuredThresholdsTP)
	}
	if !strings.Contains(configuredThresholdsRoles[metronome.EvidenceRelease].Summary, "Planned release: v72 (started)") {
		t.Errorf("replanned item lost planned release membership across plan_sent_back:\n%s", configuredThresholdsRoles[metronome.EvidenceRelease].Summary)
	}
}
