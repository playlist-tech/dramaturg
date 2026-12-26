package metronome_test

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func TestDecidedSinceIncludesAlreadyOpenPilotAsksSkipsPrePilotCodeHostAndComposesWithAskedSince(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "D1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "D2", Type: "item_added", At: ts("2026-04-10T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_PRE",
				"ref":   "https://github.com/acme/service/issues/1",
				"title": "Resolved before pilot", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 3, ID: "D3", Type: "flag_raised", At: ts("2026-04-10T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_RESOLVED_PRE", "subject": map[string]any{"kind": "item", "id": "I_PRE"},
				"ask": "answer", "question": "Resolved before pilot?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 4, ID: "D4", Type: "flag_resolved", At: ts("2026-04-10T08:59:59.999999999Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_RESOLVED_PRE", "answer": "Too early", "resolution": "answered",
			}),
		},
		{
			Seq: 5, ID: "D5", Type: "item_added", At: ts("2026-04-10T08:20:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_OPEN_AT_START",
				"ref":   "https://github.com/acme/service/issues/2",
				"title": "Already open when pilot began", "owner": "pat@example.com", "predicted_tier": 2,
			}),
		},
		{
			Seq: 6, ID: "D6", Type: "plan_proposed", At: ts("2026-04-10T08:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_OPEN_AT_START",
				"slices":  []map[string]any{{"title": "First try", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 7, ID: "D7", Type: "plan_declined", At: ts("2026-04-10T08:35:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_OPEN_AT_START", "revision": 6, "reason": "PRE_PILOT_SEND_BACK_REASON",
			}),
		},
		{
			Seq: 8, ID: "D8", Type: "plan_proposed", At: ts("2026-04-10T08:50:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_OPEN_AT_START",
				"slices":  []map[string]any{{"title": "Already-open re-plan", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 9, ID: "D9", Type: "plan_approved", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_OPEN_AT_START", "revision": 8, "confirmed_tier": 2, "slice_ids": []string{"I_OPEN_AT_START.1"},
			}),
		},
		{
			Seq: 10, ID: "D10", Type: "flag_raised", At: ts("2026-04-10T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_NEW_IN_PILOT", "subject": map[string]any{"kind": "item", "id": "I_OPEN_AT_START"},
				"ask": "verify", "question": "New sign-off during pilot?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 11, ID: "D11", Type: "flag_resolved", At: ts("2026-04-10T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_NEW_IN_PILOT", "answer": "Signed off", "resolution": "answered",
			}),
		},
		{
			Seq: 12, ID: "D12", Type: "item_done", At: ts("2026-04-10T09:15:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_OPEN_AT_START"}),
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
					{"id": 21, "body": "ALREADY_OPEN_CONTEXT_COMMENT", "created_at": "2026-04-10T08:45:00Z", "updated_at": "2026-04-10T08:45:00Z"},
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
		Workstream:   "acme",
		DecidedSince: "2026-04-10T11:00:00+02:00",
		CodeHost: metronome.CodeHostOptions{
			Enabled:      true,
			BaseURL:      "https://codehost.example.com",
			Token:        "tok",
			AllowedRepos: []string{"acme/service"},
			Client:       client,
		},
	}, casesDir, decPath)
	if err != nil {
		t.Fatalf("ExportEvents with DecidedSince failed: %v", err)
	}
	if sum.CasesWritten != 2 || sum.DecisionsWritten != 2 {
		t.Fatalf("expected 2 cases (already-open plan + new in-pilot verify), got %+v", sum)
	}
	for _, p := range requestedPaths {
		if strings.Contains(p, "/issues/1/") || strings.Contains(p, "/pulls/1") {
			t.Fatalf("pre-pilot decision on issue #1 triggered unexpected code-host lookup %q", p)
		}
	}

	alreadyOpenPlan, err := format.ReadCaseFile(filepath.Join(casesDir, "plan-I_OPEN_AT_START-seq-8.case.json"))
	if err != nil {
		t.Fatalf("expected already-open plan case: %v", err)
	}
	roles := evidenceByID(alreadyOpenPlan)
	if !strings.Contains(roles[metronome.EvidenceHistory].Summary, "PRE_PILOT_SEND_BACK_REASON") {
		t.Fatalf("missing pre-pilot send-back history on already-open plan:\n%s", roles[metronome.EvidenceHistory].Summary)
	}
	if !strings.Contains(roles[metronome.EvidenceCodeHost].Summary, "ALREADY_OPEN_CONTEXT_COMMENT") {
		t.Fatalf("missing as-of code-host comment on already-open plan:\n%s", roles[metronome.EvidenceCodeHost].Summary)
	}

	decBytes, err := os.ReadFile(decPath)
	if err != nil {
		t.Fatal(err)
	}
	decSet, err := decisions.Parse(decBytes)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := decSet.Lookup(alreadyOpenPlan)
	if err != nil || dec.Outcome != "clean" {
		t.Fatalf("expected clean outcome on already-open plan, dec=%+v err=%v", dec, err)
	}

	bothDir := t.TempDir()
	bothSum, err := metronome.ExportEvents(events, metronome.Options{
		Workstream:   "acme",
		AskedSince:   "2026-04-10T09:00:00Z",
		DecidedSince: "2026-04-10T09:00:00Z",
	}, filepath.Join(bothDir, "cases"), filepath.Join(bothDir, "decisions.json"))
	if err != nil || bothSum.CasesWritten != 1 {
		t.Fatalf("expected AskedSince + DecidedSince composition to select 1 case, got sum=%+v err=%v", bothSum, err)
	}

	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		Options: metronome.Options{DecidedSince: "2026-04-10T09:00:00Z"},
	}, filepath.Join(t.TempDir(), "cases"), ""); err == nil {
		t.Fatal("expected ExportPendingEvents to reject DecidedSince")
	}
}

func TestDecidedSinceRetainsByteIdenticalCasesAndDecisionsWithStableKeyAtExactCutoff(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "P1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "P2", Type: "item_added", At: ts("2026-04-10T08:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_PRE",
				"ref": "https://github.com/acme/service/issues/10", "title": "Pre-cutoff item", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 3, ID: "P3", Type: "flag_raised", At: ts("2026-04-10T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_BEFORE", "subject": map[string]any{"kind": "item", "id": "I_PRE"},
				"ask": "answer", "question": "One nanosecond before cutoff?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 4, ID: "P4", Type: "flag_resolved", At: ts("2026-04-10T08:59:59.999999999Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_BEFORE", "answer": "Before cutoff", "resolution": "answered",
			}),
		},
		{
			Seq: 5, ID: "P5", Type: "item_added", At: ts("2026-04-10T08:20:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_CARRY",
				"ref": "https://github.com/acme/service/issues/11", "title": "Carry-in item", "owner": "pat@example.com", "predicted_tier": 2,
			}),
		},
		{
			Seq: 6, ID: "P6", Type: "plan_proposed", At: ts("2026-04-10T08:40:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_CARRY",
				"slices":  []map[string]any{{"title": "Carry-in slice", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 7, ID: "P7", Type: "plan_approved", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_CARRY", "revision": 6, "confirmed_tier": 2, "slice_ids": []string{"I_CARRY.1"},
			}),
		},
		{
			Seq: 8, ID: "P8", Type: "flag_raised", At: ts("2026-04-10T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_AFTER", "subject": map[string]any{"kind": "item", "id": "I_CARRY"},
				"ask": "verify", "question": "After cutoff?", "owner": "sam@example.com",
			}),
		},
		{
			Seq: 9, ID: "P9", Type: "flag_resolved", At: ts("2026-04-10T09:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_AFTER", "answer": "Verified", "resolution": "answered",
			}),
		},
		{
			Seq: 10, ID: "P10", Type: "item_done", At: ts("2026-04-10T09:20:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_CARRY"}),
		},
	}

	stableKey := []byte("0123456789abcdef0123456789abcdef")
	for _, redact := range []bool{false, true} {
		fullDir := t.TempDir()
		fullCases := filepath.Join(fullDir, "cases")
		fullDecPath := filepath.Join(fullDir, "decisions.json")
		fullSum, err := metronome.ExportEvents(events, metronome.Options{
			Workstream: "acme",
			Key:        stableKey,
			Redact:     redact,
		}, fullCases, fullDecPath)
		if err != nil {
			t.Fatalf("full export (redact=%v) failed: %v", redact, err)
		}
		if fullSum.CasesWritten != 3 {
			t.Fatalf("expected 3 full cases (redact=%v), got %+v", redact, fullSum)
		}

		filtDir := t.TempDir()
		filtCases := filepath.Join(filtDir, "cases")
		filtDecPath := filepath.Join(filtDir, "decisions.json")
		filtSum, err := metronome.ExportEvents(events, metronome.Options{
			Workstream:   "acme",
			Key:          stableKey,
			Redact:       redact,
			DecidedSince: "2026-04-10T11:00:00+02:00",
		}, filtCases, filtDecPath)
		if err != nil {
			t.Fatalf("filtered export (redact=%v) failed: %v", redact, err)
		}
		if filtSum.CasesWritten != 2 || filtSum.DecisionsWritten != 2 {
			t.Fatalf("expected 2 retained cases including exact cutoff (redact=%v), got %+v", redact, filtSum)
		}

		entries, err := os.ReadDir(filtCases)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 {
			t.Fatalf("expected 2 case files, got %d", len(entries))
		}

		fullDecBytes, err := os.ReadFile(fullDecPath)
		if err != nil {
			t.Fatal(err)
		}
		fullSet, err := decisions.Parse(fullDecBytes)
		if err != nil {
			t.Fatal(err)
		}
		filtDecBytes, err := os.ReadFile(filtDecPath)
		if err != nil {
			t.Fatal(err)
		}
		filtSet, err := decisions.Parse(filtDecBytes)
		if err != nil {
			t.Fatal(err)
		}

		for _, entry := range entries {
			filtCaseBytes, err := os.ReadFile(filepath.Join(filtCases, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			fullCaseBytes, err := os.ReadFile(filepath.Join(fullCases, entry.Name()))
			if err != nil {
				t.Fatalf("retained case file %s missing from full export: %v", entry.Name(), err)
			}
			if !bytes.Equal(filtCaseBytes, fullCaseBytes) {
				t.Fatalf("retained case %s bytes differed under --decided-since (redact=%v)", entry.Name(), redact)
			}
			c, err := format.ParseCase(filtCaseBytes)
			if err != nil {
				t.Fatal(err)
			}
			filtDec, err := filtSet.Lookup(c)
			if err != nil {
				t.Fatal(err)
			}
			fullDec, err := fullSet.Lookup(c)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(filtDec, fullDec) {
				t.Fatalf("decision record for %s@%s differed under --decided-since (redact=%v):\nfilt=%+v\nfull=%+v",
					c.ID, c.Revision, redact, filtDec, fullDec)
			}
		}
	}
}
