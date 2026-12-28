package metronome_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/report"
)

func TestExportPendingEventsSnapshotsOpenAsksTracksReassignmentAndJoinsLaterResolvedDecisions(t *testing.T) {
	hmacKey := []byte("pilot-stable-hmac-key-for-pending-to-resolved-join")

	baseEvents := []metronome.Event{
		{
			Seq: 1, ID: "P1", Type: "workstream_created", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "P2", Type: "item_added", At: ts("2026-04-10T09:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I1",
				"ref":   "https://github.com/acme/service/issues/10",
				"title": "Pending Tier 3 plan", "intent": "Wait for go/no-go verdict.",
				"criteria": []string{"Initial criterion"},
				"owner":    "pat@example.com", "predicted_tier": 3,
			}),
		},
		{
			Seq: 3, ID: "P3", Type: "plan_proposed", At: ts("2026-04-10T09:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I1",
				"approver": "pat@example.com",
				"slices":   []map[string]any{{"title": "Slice one", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 4, ID: "P4", Type: "flag_raised", At: ts("2026-04-10T09:02:01Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F1",
				"subject":  map[string]any{"kind": "item", "id": "I1"},
				"ask":      "approve",
				"question": "Approve plan for I1 (#10)?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 5, ID: "P5", Type: "item_added", At: ts("2026-04-10T09:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I2",
				"ref":   "https://github.com/acme/service/issues/20",
				"title": "Release sign-off item", "intent": "Verify live release ask.",
				"owner": "sam@example.com", "predicted_tier": 1,
			}),
		},
		{
			Seq: 6, ID: "P6", Type: "plan_proposed", At: ts("2026-04-10T09:03:10Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I2",
				"slices":  []map[string]any{{"title": "Ship I2", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 7, ID: "P7", Type: "plan_approved", At: ts("2026-04-10T09:03:11Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I2", "revision": 6, "confirmed_tier": 1, "slice_ids": []string{"I2.1"},
			}),
		},
		{
			Seq: 8, ID: "P8", Type: "flag_raised", At: ts("2026-04-10T09:03:12Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F_AUTO_NOTICE",
				"subject":  map[string]any{"kind": "item", "id": "I2"},
				"ask":      "verify",
				"question": "Verify auto-approved plan",
				"owner":    "sam@example.com",
			}),
		},
		{
			Seq: 9, ID: "P9", Type: "plan_auto_approved", At: ts("2026-04-10T09:03:13Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I2", "notice_id": "F_AUTO_NOTICE",
			}),
		},
		{
			Seq: 10, ID: "P10", Type: "release_reported", At: ts("2026-04-10T09:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I2", "slice_id": "I2.1", "outcome": "deployed",
				"summary": "Release healthy", "evidence": "https://example.com/releases/2",
			}),
		},
		{
			Seq: 11, ID: "P11", Type: "flag_raised", At: ts("2026-04-10T09:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F2",
				"subject":  map[string]any{"kind": "item", "id": "I2"},
				"ask":      "verify",
				"question": "Sign off release of I2?",
				"owner":    "sam@example.com",
			}),
		},
		{
			Seq: 12, ID: "P12", Type: "item_added", At: ts("2026-04-10T09:05:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I3",
				"title": "Dropped item", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 13, ID: "P13", Type: "flag_raised", At: ts("2026-04-10T09:05:40Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_DROPPED", "subject": map[string]any{"kind": "item", "id": "I3"},
				"ask": "answer", "question": "Should not export after drop", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 14, ID: "P14", Type: "item_dropped", At: ts("2026-04-10T09:05:50Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I3"}),
		},
		{
			Seq: 15, ID: "P15", Type: "flag_raised", At: ts("2026-04-10T09:05:55Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_TIMEOUT", "subject": map[string]any{"kind": "slice", "id": "I2.1"},
				"ask": "answer", "question": "Timed out question", "owner": "sam@example.com",
			}),
		},
		{
			Seq: 16, ID: "P16", Type: "flag_timed_out", At: ts("2026-04-10T09:06:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F_TIMEOUT"}),
		},
	}

	codeHostClient := &http.Client{
		Transport: recordedTransport(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/repos/acme/service/pulls/10", "/repos/acme/service/pulls/20":
				return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
			case "/repos/acme/service/issues/10/comments":
				return jsonResponse(t, http.StatusOK, []map[string]any{
					{
						"id":         9001,
						"body":       "GO_NO_GO_VERDICT_ARRIVED_AFTER_ASK",
						"created_at": "2026-04-10T09:08:00Z",
						"updated_at": "2026-04-10T09:08:00Z",
					},
				}), nil
			case "/repos/acme/service/issues/20/comments":
				return jsonResponse(t, http.StatusOK, []any{}), nil
			default:
				return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
			}
		}),
	}

	firstDir := t.TempDir()
	firstCases := filepath.Join(firstDir, "cases")
	firstManifestPath := filepath.Join(firstDir, "pending.json")
	sum1, err := metronome.ExportPendingEvents(baseEvents, metronome.PendingOptions{
		Options: metronome.Options{
			Workstream: "acme",
			Key:        hmacKey,
			CodeHost: metronome.CodeHostOptions{
				Enabled:      true,
				BaseURL:      "https://codehost.example.com",
				Token:        "tok",
				AllowedRepos: []string{"acme/service"},
				Client:       codeHostClient,
			},
		},
		AsOf: "2026-04-10T09:06:30Z",
	}, firstCases, firstManifestPath)
	if err != nil {
		t.Fatalf("first pending export failed: %v", err)
	}
	if sum1.CasesWritten != 2 || sum1.DecisionsWritten != 0 {
		t.Fatalf("unexpected pending summary: %+v", sum1)
	}

	var manifest1 metronome.PendingManifest
	rawM1, err := os.ReadFile(firstManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawM1, &manifest1); err != nil {
		t.Fatal(err)
	}
	if manifest1.SchemaVersion != metronome.PendingManifestSchemaV1 || len(manifest1.Pending) != 2 {
		t.Fatalf("unexpected manifest1: %+v", manifest1)
	}
	if manifest1.Pending[0].CaseID != "plan-I1" || manifest1.Pending[0].CaseRevision != "seq-3" || manifest1.Pending[0].ItemID != "I1" || manifest1.Pending[0].FlagID != "F1" {
		t.Fatalf("unexpected first pending entry: %+v", manifest1.Pending[0])
	}
	if manifest1.Pending[1].CaseID != "ask-F2" || manifest1.Pending[1].CaseRevision != "seq-11" || manifest1.Pending[1].ItemID != "I2" || manifest1.Pending[1].FlagID != "F2" {
		t.Fatalf("unexpected second pending entry: %+v", manifest1.Pending[1])
	}
	patDigest := manifest1.Pending[0].AskedPersonID
	samDigest := manifest1.Pending[1].AskedPersonID
	if !strings.HasPrefix(patDigest, "person-") || !strings.HasPrefix(samDigest, "person-") || patDigest == samDigest {
		t.Fatalf("unexpected opaque recipient digests: pat=%q sam=%q", patDigest, samDigest)
	}

	planBeforeVerdict, err := format.ReadCaseFile(filepath.Join(firstCases, manifest1.Pending[0].CaseFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(evidenceByID(planBeforeVerdict)[metronome.EvidenceCodeHost].Summary, "GO_NO_GO_VERDICT_ARRIVED_AFTER_ASK") {
		t.Fatal("pending export at 09:06:30Z leaked 09:08:00Z code-host comment")
	}

	mutatedEvents := append(append([]metronome.Event{}, baseEvents...),
		metronome.Event{
			Seq: 17, ID: "P17", Type: "item_owner_changed", At: ts("2026-04-10T09:07:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I1", "owner": "sam@example.com", "flags": []string{"F1"}, "approver": true,
			}),
		},
		metronome.Event{
			Seq: 18, ID: "P18", Type: "criteria_revised", At: ts("2026-04-10T09:07:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"target":   map[string]any{"kind": "item", "id": "I1"},
				"criteria": []string{"Revised live criterion before decision"},
			}),
		},
	)

	secondDir := t.TempDir()
	secondCases := filepath.Join(secondDir, "cases")
	secondManifestPath := filepath.Join(secondDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(mutatedEvents, metronome.PendingOptions{
		Options: metronome.Options{
			Workstream: "acme",
			Key:        hmacKey,
			CodeHost: metronome.CodeHostOptions{
				Enabled:      true,
				BaseURL:      "https://codehost.example.com",
				Token:        "tok",
				AllowedRepos: []string{"acme/service"},
				Client:       codeHostClient,
			},
		},
		AsOf: "2026-04-10T09:09:00Z",
	}, secondCases, secondManifestPath); err != nil {
		t.Fatalf("second pending export failed: %v", err)
	}

	var manifest2 metronome.PendingManifest
	rawM2, err := os.ReadFile(secondManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawM2, &manifest2); err != nil {
		t.Fatal(err)
	}
	if manifest2.Pending[0].AskedPersonID != samDigest {
		t.Fatalf("expected reassigned plan ask recipient %q, got %q", samDigest, manifest2.Pending[0].AskedPersonID)
	}
	planAfterVerdict, err := format.ReadCaseFile(filepath.Join(secondCases, manifest2.Pending[0].CaseFile))
	if err != nil {
		t.Fatal(err)
	}
	if planAfterVerdict.AskedAt != "2026-04-10T09:02:00Z" {
		t.Fatalf("expected original asked_at preserved, got %q", planAfterVerdict.AskedAt)
	}
	rolesAfter := evidenceByID(planAfterVerdict)
	if !strings.Contains(rolesAfter[metronome.EvidenceItem].Summary, "Revised live criterion before decision") {
		t.Fatalf("expected refreshed item criteria on open ask:\n%s", rolesAfter[metronome.EvidenceItem].Summary)
	}
	if !strings.Contains(rolesAfter[metronome.EvidenceCodeHost].Summary, "GO_NO_GO_VERDICT_ARRIVED_AFTER_ASK") {
		t.Fatalf("expected post-ask go/no-go comment included as of 09:09:00Z:\n%s", rolesAfter[metronome.EvidenceCodeHost].Summary)
	}

	resolvedEvents := append(append([]metronome.Event{}, mutatedEvents...),
		metronome.Event{
			Seq: 19, ID: "P19", Type: "flag_resolved", At: ts("2026-04-10T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F1", "answer": "plan sent back", "resolution": "closed_without_answer",
			}),
		},
		metronome.Event{
			Seq: 20, ID: "P20", Type: "plan_declined", At: ts("2026-04-10T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I1", "revision": 3, "reason": "No-go verdict requested split",
			}),
		},
		metronome.Event{
			Seq: 21, ID: "P21", Type: "flag_resolved", At: ts("2026-04-10T09:11:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F2", "owner": "sam@example.com", "answer": "Signed off", "resolution": "answered",
			}),
		},
	)

	afterCloseDir := t.TempDir()
	afterCloseManifest := filepath.Join(afterCloseDir, "pending.json")
	sumClosed, err := metronome.ExportPendingEvents(resolvedEvents, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: hmacKey},
	}, filepath.Join(afterCloseDir, "cases"), afterCloseManifest)
	if err != nil {
		t.Fatalf("after-close pending export failed: %v", err)
	}
	if sumClosed.CasesWritten != 0 {
		t.Fatalf("expected 0 pending cases once all open asks resolved, got %+v", sumClosed)
	}
	rawClosedM, err := os.ReadFile(afterCloseManifest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawClosedM), `"pending": []`) {
		t.Fatalf("expected empty JSON array for pending, got:\n%s", rawClosedM)
	}

	evalDir := t.TempDir()
	evalCases := filepath.Join(evalDir, "cases")
	evalDecisions := filepath.Join(evalDir, "decisions.json")
	if _, err := metronome.ExportEvents(resolvedEvents, metronome.Options{
		Workstream: "acme",
		Key:        hmacKey,
	}, evalCases, evalDecisions); err != nil {
		t.Fatalf("resolved export failed: %v", err)
	}
	decBytes, err := os.ReadFile(evalDecisions)
	if err != nil {
		t.Fatal(err)
	}
	decSet, err := decisions.Parse(decBytes)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range manifest2.Pending {
		pendingCase, err := format.ReadCaseFile(filepath.Join(secondCases, entry.CaseFile))
		if err != nil {
			t.Fatal(err)
		}
		matchedDec, err := decSet.Lookup(pendingCase)
		if err != nil {
			t.Fatalf("pending case %s@%s failed to join resolved decisions: %v", entry.CaseID, entry.CaseRevision, err)
		}
		if matchedDec.AskedPersonID != entry.AskedPersonID {
			t.Fatalf("recipient digest mismatch for %s: pending=%q resolved=%q", entry.CaseID, entry.AskedPersonID, matchedDec.AskedPersonID)
		}
		if _, err := os.Stat(filepath.Join(evalCases, entry.CaseFile)); err != nil {
			t.Fatalf("expected identical case filename %s in resolved export: %v", entry.CaseFile, err)
		}
	}
}

func TestExportPendingRedactsIdentifiersAndRejectsAsOfPredatingEvents(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "R1", Type: "item_added", At: ts("2026-04-10T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "secret-stream", "item_id": "SECRET-ITEM-9",
				"title": "Confidential rollout", "owner": "alice@example.com",
			}),
		},
		{
			Seq: 2, ID: "R2", Type: "flag_raised", At: ts("2026-04-10T10:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "SECRET-FLAG-9", "subject": map[string]any{"kind": "item", "id": "SECRET-ITEM-9"},
				"ask": "verify", "question": "Approve secret rollout?", "owner": "alice@example.com",
			}),
		},
	}

	badDir := t.TempDir()
	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		AsOf: "2026-04-10T10:04:59Z",
	}, filepath.Join(badDir, "cases"), filepath.Join(badDir, "pending.json")); err == nil {
		t.Fatal("expected --as-of earlier than latest event timestamp to fail")
	}

	okDir := t.TempDir()
	manifestPath := filepath.Join(okDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		Options: metronome.Options{
			Redact: true,
			Key:    []byte("redact-test-key"),
		},
	}, filepath.Join(okDir, "cases"), manifestPath); err != nil {
		t.Fatalf("redacted pending export failed: %v", err)
	}
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-stream", "SECRET-ITEM-9", "SECRET-FLAG-9", "alice@example.com", "Approve secret rollout"} {
		if strings.Contains(string(rawManifest), secret) {
			t.Fatalf("redacted pending manifest leaked %q:\n%s", secret, rawManifest)
		}
	}
	var m metronome.PendingManifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Pending) != 1 || m.Pending[0].ItemID != "" || m.Pending[0].FlagID != "" {
		t.Fatalf("expected raw item_id and flag_id omitted under --redact: %+v", m.Pending)
	}
}

func TestExportPendingHTTPAndOpenAmendRefineAndSliceDropLifecycles(t *testing.T) {
	events := []map[string]any{
		{"seq": 1, "id": "H1", "type": "workstream_created", "at": "2026-04-10T10:00:00Z", "data": map[string]any{"workstream": "acme"}},
		{"seq": 2, "id": "H2", "type": "item_added", "at": "2026-04-10T10:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "title": "Amend item", "owner": "pat@example.com", "predicted_tier": 2,
		}},
		{"seq": 3, "id": "H3", "type": "plan_proposed", "at": "2026-04-10T10:01:10Z", "data": map[string]any{
			"item_id": "I1", "slices": []map[string]any{{"title": "S1", "repo": "acme/service"}},
		}},
		{"seq": 4, "id": "H4", "type": "plan_approved", "at": "2026-04-10T10:01:20Z", "data": map[string]any{
			"item_id": "I1", "revision": 3, "confirmed_tier": 2, "slice_ids": []string{"I1.1"},
		}},
		{"seq": 5, "id": "H5", "type": "flag_raised", "at": "2026-04-10T10:01:30Z", "data": map[string]any{
			"flag_id": "F_SLICE_DROP", "subject": map[string]any{"kind": "slice", "id": "I1.1"},
			"ask": "answer", "question": "Dropped slice question", "owner": "pat@example.com",
		}},
		{"seq": 6, "id": "H6", "type": "slice_dropped", "at": "2026-04-10T10:01:40Z", "data": map[string]any{
			"slice_id": "I1.1", "reason": "no longer needed",
		}},
		{"seq": 7, "id": "H7", "type": "amend_proposed", "at": "2026-04-10T10:02:00Z", "data": map[string]any{
			"item_id": "I1", "approver": "pat@example.com",
			"slices": []map[string]any{{"title": "Replacement slice", "repo": "acme/service"}},
		}},
		{"seq": 8, "id": "H8", "type": "flag_raised", "at": "2026-04-10T10:02:01Z", "data": map[string]any{
			"flag_id": "F_AMEND", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "approve", "question": "Approve amendment for I1?", "owner": "pat@example.com",
		}},
		{"seq": 9, "id": "H9", "type": "item_owner_changed", "at": "2026-04-10T10:02:05Z", "data": map[string]any{
			"item_id": "I1", "owner": "sam@example.com", "flags": []string{"F_AMEND"}, "approver": false,
		}},
		{"seq": 10, "id": "H10", "type": "item_added", "at": "2026-04-10T10:03:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I2", "title": "Refine item", "owner": "pat@example.com", "predicted_tier": 2,
		}},
		{"seq": 11, "id": "H11", "type": "refine_started", "at": "2026-04-10T10:03:05Z", "data": map[string]any{"item_id": "I2"}},
		{"seq": 12, "id": "H12", "type": "refine_decided", "at": "2026-04-10T10:03:10Z", "data": map[string]any{
			"run_id": "R1", "item_id": "I2", "flag_id": "F_REFINE",
			"decision": map[string]any{"outcome": "go", "reason": "Clear scope", "criteria": []string{"Check A"}},
		}},
		{"seq": 13, "id": "H13", "type": "flag_raised", "at": "2026-04-10T10:03:11Z", "data": map[string]any{
			"flag_id": "F_REFINE", "subject": map[string]any{"kind": "item", "id": "I2"},
			"ask": "verify", "question": "Confirm refinement for I2?", "owner": "pat@example.com",
		}},
		{"seq": 14, "id": "H14", "type": "item_added", "at": "2026-04-10T10:04:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I3", "title": "Done item", "owner": "pat@example.com",
		}},
		{"seq": 15, "id": "H15", "type": "flag_raised", "at": "2026-04-10T10:04:05Z", "data": map[string]any{
			"flag_id": "F_DONE", "subject": map[string]any{"kind": "item", "id": "I3"},
			"ask": "answer", "question": "Closed by item_done", "owner": "pat@example.com",
		}},
		{"seq": 16, "id": "H16", "type": "item_done", "at": "2026-04-10T10:04:10Z", "data": map[string]any{"item_id": "I3"}},
	}

	client := &http.Client{
		Transport: recordedTransport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "Bearer http-pending-token" {
				return jsonResponse(t, http.StatusUnauthorized, map[string]string{"error": "unauthorized"}), nil
			}
			if r.URL.Query().Get("after") != "" {
				return jsonResponse(t, http.StatusOK, []any{}), nil
			}
			return jsonResponse(t, http.StatusOK, events), nil
		}),
	}

	dir := t.TempDir()
	casesDir := filepath.Join(dir, "cases")
	manifestPath := filepath.Join(dir, "pending.json")
	sum, err := metronome.ExportPendingHTTP(t.Context(), metronome.PendingHTTPRequest{
		BaseURL: "https://metronome.example.com",
		Token:   "http-pending-token",
		Client:  client,
		Options: metronome.PendingOptions{
			Options: metronome.Options{
				Workstream: "acme",
				Key:        []byte("http-pending-key"),
			},
		},
	}, casesDir, manifestPath)
	if err != nil {
		t.Fatalf("ExportPendingHTTP failed: %v", err)
	}
	if sum.CasesWritten != 2 {
		t.Fatalf("expected 2 open pending cases (amend + refine), got %+v", sum)
	}

	rawM, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m metronome.PendingManifest
	if err := json.Unmarshal(rawM, &m); err != nil {
		t.Fatal(err)
	}
	if m.AsOf == "" || len(m.Pending) != 2 {
		t.Fatalf("unexpected HTTP pending manifest: %+v", m)
	}
	if m.Pending[0].CaseID != "amend-I1" || m.Pending[0].CaseRevision != "seq-7" || m.Pending[0].FlagID != "F_AMEND" {
		t.Fatalf("unexpected amend pending entry: %+v", m.Pending[0])
	}
	if m.Pending[1].CaseID != "ask-F_REFINE" || m.Pending[1].CaseRevision != "seq-13" || m.Pending[1].FlagID != "F_REFINE" {
		t.Fatalf("unexpected refine pending entry: %+v", m.Pending[1])
	}
	if m.Pending[0].AskedPersonID == m.Pending[1].AskedPersonID {
		t.Fatalf("expected flag-level reassignment on F_AMEND to update AskedPersonID")
	}
}

func TestPendingPreservesHistoricalPostDropAnswersAndIncludesReopenedPostDoneAsks(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "item_added", At: ts("2026-04-10T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I1", "title": "Completed then reopened", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 2, ID: "E2", Type: "plan_proposed", At: ts("2026-04-10T10:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I1", "slices": []map[string]any{{"title": "S1", "repo": "acme/service"}, {"title": "S2", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "plan_approved", At: ts("2026-04-10T10:01:10Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I1", "revision": 2, "confirmed_tier": 2, "slice_ids": []string{"I1.1", "I1.2"},
			}),
		},
		{
			Seq: 4, ID: "E4", Type: "flag_raised", At: ts("2026-04-10T10:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_SLICE_LATE_ANSWER", "subject": map[string]any{"kind": "slice", "id": "I1.2"},
				"ask": "answer", "question": "Question before slice drop?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 5, ID: "E5", Type: "slice_dropped", At: ts("2026-04-10T10:02:30Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I1.2", "reason": "deferred"}),
		},
		{
			Seq: 6, ID: "E6", Type: "flag_raised", At: ts("2026-04-10T10:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_PRE_DONE_LATE_ANSWER", "subject": map[string]any{"kind": "item", "id": "I1"},
				"ask": "answer", "question": "Question before item_done?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 7, ID: "E7", Type: "item_done", At: ts("2026-04-10T10:04:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I1"}),
		},
		{
			Seq: 8, ID: "E8", Type: "item_added", At: ts("2026-04-10T10:04:10Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I2", "title": "Dropped item with late answer", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 9, ID: "E9", Type: "flag_raised", At: ts("2026-04-10T10:04:20Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_DROPPED_LATE_ANSWER", "subject": map[string]any{"kind": "item", "id": "I2"},
				"ask": "answer", "question": "Question before item_dropped?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 10, ID: "E10", Type: "item_dropped", At: ts("2026-04-10T10:04:30Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I2"}),
		},
	}

	atTerminalDir := t.TempDir()
	sumAtTerminal, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme"},
	}, filepath.Join(atTerminalDir, "cases"), filepath.Join(atTerminalDir, "pending.json"))
	if err != nil {
		t.Fatalf("pending export at terminal state failed: %v", err)
	}
	if sumAtTerminal.CasesWritten != 0 {
		t.Fatalf("expected 0 pending asks immediately after slice_dropped/item_done/item_dropped, got %+v", sumAtTerminal)
	}

	afterLateAnswersAndReopen := append(append([]metronome.Event{}, events...),
		metronome.Event{
			Seq: 11, ID: "E11", Type: "flag_resolved", At: ts("2026-04-10T10:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_SLICE_LATE_ANSWER", "answer": "Answered after slice drop", "resolution": "answered",
			}),
		},
		metronome.Event{
			Seq: 12, ID: "E12", Type: "flag_resolved", At: ts("2026-04-10T10:05:10Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_PRE_DONE_LATE_ANSWER", "answer": "Answered after item done", "resolution": "answered",
			}),
		},
		metronome.Event{
			Seq: 13, ID: "E13", Type: "flag_resolved", At: ts("2026-04-10T10:05:20Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_DROPPED_LATE_ANSWER", "answer": "Answered after item drop", "resolution": "answered",
			}),
		},
		metronome.Event{
			Seq: 14, ID: "E14", Type: "deploy_revert", At: ts("2026-04-10T10:06:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I1"}),
		},
		metronome.Event{
			Seq: 15, ID: "E15", Type: "pr_reopened", At: ts("2026-04-10T10:06:10Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I1.1"}),
		},
		metronome.Event{
			Seq: 16, ID: "E16", Type: "flag_raised", At: ts("2026-04-10T10:06:20Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_REOPENED_DECIDE", "subject": map[string]any{"kind": "item", "id": "I1"},
				"ask": "decide", "question": "Revert or fix-forward reopened I1?", "owner": "pat@example.com",
			}),
		},
		metronome.Event{
			Seq: 17, ID: "E17", Type: "amend_proposed", At: ts("2026-04-10T10:06:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I1", "approver": "pat@example.com",
				"slices": []map[string]any{{"title": "Hotfix slice", "repo": "acme/service"}},
			}),
		},
	)

	resolvedDir := t.TempDir()
	resolvedSum, err := metronome.ExportEvents(afterLateAnswersAndReopen, metronome.Options{
		Workstream: "acme",
	}, filepath.Join(resolvedDir, "cases"), filepath.Join(resolvedDir, "decisions.json"))
	if err != nil {
		t.Fatalf("resolved export failed: %v", err)
	}
	if resolvedSum.DecisionsWritten != 4 {
		t.Fatalf("expected all 4 answered decisions (1 plan + 3 post-drop/post-done answers) preserved in --decisions-out, got %+v", resolvedSum)
	}

	reopenedPendingDir := t.TempDir()
	reopenedManifestPath := filepath.Join(reopenedPendingDir, "pending.json")
	reopenedSum, err := metronome.ExportPendingEvents(afterLateAnswersAndReopen, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme"},
	}, filepath.Join(reopenedPendingDir, "cases"), reopenedManifestPath)
	if err != nil {
		t.Fatalf("reopened pending export failed: %v", err)
	}
	if reopenedSum.CasesWritten != 2 {
		t.Fatalf("expected both reopened flag and reopened amendment exported in --pending, got %+v", reopenedSum)
	}
	rawM, err := os.ReadFile(reopenedManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m metronome.PendingManifest
	if err := json.Unmarshal(rawM, &m); err != nil {
		t.Fatal(err)
	}
	if m.Pending[0].CaseID != "ask-F_REOPENED_DECIDE" || m.Pending[1].CaseID != "amend-I1" {
		t.Fatalf("unexpected reopened pending entries: %+v", m.Pending)
	}
}

func TestExportPendingEventsPopulatesBlockerRankingFieldsWithoutAlteringCaseFiles(t *testing.T) {
	stableKey := []byte("0123456789abcdef0123456789abcdef")
	baseSHA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	events := []metronome.Event{
		{
			Seq: 1, ID: "B1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "B2", Type: "item_added", At: ts("2026-04-10T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_ROOT",
				"ref": "https://github.com/acme/old-svc/issues/1", "title": "Root plan", "owner": "pat@example.com", "predicted_tier": 2,
			}),
		},
		{
			Seq: 3, ID: "B3", Type: "repo_renamed", At: ts("2026-04-10T08:01:30Z"),
			Data: mustRawJSON(t, map[string]any{"from": "acme/old-svc", "to": "acme/new-svc"}),
		},
		{
			Seq: 4, ID: "B4", Type: "item_added", At: ts("2026-04-10T08:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_MID",
				"after": []string{"acme/new-svc#1"}, "title": "Mid item", "owner": "pat@example.com", "predicted_tier": 2,
			}),
		},
		{
			Seq: 5, ID: "B5", Type: "item_added", At: ts("2026-04-10T08:02:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_LEAF",
				"title": "Leaf item via slice_after", "owner": "pat@example.com", "predicted_tier": 2,
			}),
		},
		{
			Seq: 6, ID: "B6", Type: "plan_proposed", At: ts("2026-04-10T08:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_LEAF",
				"slices":  []map[string]any{{"title": "Leaf slice", "repo": "acme/new-svc", "after_items": []string{"I_MID"}}},
			}),
		},
		{
			Seq: 7, ID: "B7", Type: "plan_approved", At: ts("2026-04-10T08:03:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_LEAF", "revision": 6, "confirmed_tier": 2, "slice_ids": []string{"I_LEAF.1"},
			}),
		},
		{
			Seq: 8, ID: "B8", Type: "item_added", At: ts("2026-04-10T08:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_DROPPED_DEP",
				"after": []string{"I_ROOT"}, "title": "Dropped dependent", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 9, ID: "B9", Type: "item_dropped", At: ts("2026-04-10T08:04:10Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_DROPPED_DEP"}),
		},
		{
			Seq: 10, ID: "B10", Type: "plan_proposed", At: ts("2026-04-10T08:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_ROOT",
				"slices":  []map[string]any{{"title": "Root slice", "repo": "acme/new-svc"}},
			}),
		},
		{
			Seq: 11, ID: "B11", Type: "flow_wait_annotated", At: ts("2026-04-10T08:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_ROOT"},
				"wait":    map[string]any{"at": "2026-04-10T08:30:00Z", "revisit_at": "2026-04-10T11:30:00Z"},
			}),
		},
		{
			Seq: 12, ID: "B12", Type: "flow_wait_cleared", At: ts("2026-04-10T10:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_ROOT"},
			}),
		},
		{
			Seq: 13, ID: "B13", Type: "item_added", At: ts("2026-04-10T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_DEP1",
				"after": []string{"I_DEP2"}, "title": "Deploy item 1 (cyclic edge test)", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 14, ID: "B14", Type: "item_added", At: ts("2026-04-10T08:10:10Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_DEP2",
				"after": []string{"I_DEP1"}, "title": "Deploy item 2", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 15, ID: "B15", Type: "item_added", At: ts("2026-04-10T08:10:20Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_DEP_CHILD1",
				"after": []string{"I_DEP1", "I_DEP2"}, "title": "Shared child 1", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 16, ID: "B16", Type: "item_added", At: ts("2026-04-10T08:10:30Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_DEP_CHILD2",
				"after": []string{"I_DEP2"}, "title": "Child 2 of DEP2", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 17, ID: "B17", Type: "deploy_claimed", At: ts("2026-04-10T08:20:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id": "R_SECRET_DEPLOY", "item_id": "I_DEP1", "items": []string{"I_DEP1", "I_DEP2"},
			}),
		},
		{
			Seq: 18, ID: "dep-req/0", Type: "deploy_reported", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"run_id": "R_SECRET_DEPLOY", "items": []string{"I_DEP1", "I_DEP2"},
				"result": map[string]any{"verdict": "needs_person", "ask": "Canary healthy?"},
			}),
		},
		{
			Seq: 19, ID: "dep-req/1", Type: "run_closed", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"run_id": "R_SECRET_DEPLOY", "reason": "reported"}),
		},
		{
			Seq: 20, ID: "dep-req/2", Type: "flag_raised", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_DEP1", "subject": map[string]any{"kind": "item", "id": "I_DEP1"},
				"ask": "decide", "question": "Deploy of I_DEP1 needs you: Canary healthy?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 21, ID: "dep-req/3", Type: "flag_raised", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_DEP2", "subject": map[string]any{"kind": "item", "id": "I_DEP2"},
				"ask": "decide", "question": "Deploy of I_DEP2 needs you: Canary healthy?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 22, ID: "B22", Type: "pr_adopted", At: ts("2026-04-10T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_BR1", "slice_id": "I_BR1.1",
				"repo": "acme/old-svc", "number": 71, "head_sha": "1111111", "title": "PR 1", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 23, ID: "B23", Type: "pr_adopted", At: ts("2026-04-10T09:11:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_BR2", "slice_id": "I_BR2.1",
				"repo": "acme/new-svc", "number": 72, "head_sha": "2222222", "title": "PR 2", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 24, ID: "br1/0", Type: "flag_raised", At: ts("2026-04-10T09:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_BR1", "subject": map[string]any{"kind": "slice", "id": "I_BR1.1"},
				"ask": "decide", "question": "Base checks red on I_BR1.1", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 25, ID: "br1/1", Type: "base_red_raised", At: ts("2026-04-10T09:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I_BR1.1", "head_sha": "1111111", "base_sha": baseSHA, "flag_id": "F_BR1",
			}),
		},
		{
			Seq: 26, ID: "br2/0", Type: "flag_raised", At: ts("2026-04-10T09:20:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_BR2", "subject": map[string]any{"kind": "slice", "id": "I_BR2.1"},
				"ask": "decide", "question": "Base checks red on I_BR2.1", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 27, ID: "br2/1", Type: "base_red_raised", At: ts("2026-04-10T09:20:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I_BR2.1", "head_sha": "2222222", "base_sha": baseSHA, "flag_id": "F_BR2",
			}),
		},
		{
			Seq: 28, ID: "B28", Type: "item_added", At: ts("2026-04-10T09:25:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_REL1", "title": "Release member 1", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 29, ID: "B29", Type: "item_added", At: ts("2026-04-10T09:25:10Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_REL2", "title": "Release member 2", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 30, ID: "B30", Type: "planned_release_created", At: ts("2026-04-10T09:26:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"release_id": "REL_SECRET_1", "name": "April train",
				"members": []map[string]any{{"item_id": "I_REL1"}, {"item_id": "I_REL2"}},
			}),
		},
		{
			Seq: 31, ID: "B31", Type: "release_reported", At: ts("2026-04-10T09:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_REL1", "outcome": "passed", "summary": "Healthy", "evidence": "https://example.com/r1",
			}),
		},
		{
			Seq: 32, ID: "B32", Type: "flag_raised", At: ts("2026-04-10T09:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_REL1", "subject": map[string]any{"kind": "item", "id": "I_REL1"},
				"ask": "verify", "question": "Sign off I_REL1?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 33, ID: "B33", Type: "release_reported", At: ts("2026-04-10T09:31:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_REL2", "outcome": "passed", "summary": "Healthy", "evidence": "https://example.com/r2",
			}),
		},
		{
			Seq: 34, ID: "B34", Type: "flag_raised", At: ts("2026-04-10T09:31:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_REL2", "subject": map[string]any{"kind": "item", "id": "I_REL2"},
				"ask": "verify", "question": "Sign off I_REL2?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 35, ID: "B35", Type: "flag_raised", At: ts("2026-04-10T09:40:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_WS_PLAIN", "subject": map[string]any{"kind": "workstream", "id": "acme"},
				"ask": "answer", "question": "Workstream-wide question?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 36, ID: "B36", Type: "flag_raised", At: ts("2026-04-10T09:45:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_WS_KEYED", "subject": map[string]any{"kind": "workstream", "id": "acme"},
				"ask": "answer", "question": "Keyed workstream question?", "owner": "pat@example.com",
				"blocker_key": "SECRET_SANDBOX_KEY",
			}),
		},
	}

	plainDir := t.TempDir()
	plainCases := filepath.Join(plainDir, "cases")
	plainManifestPath := filepath.Join(plainDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey},
		AsOf:    "2026-04-10T12:00:00Z",
	}, plainCases, plainManifestPath); err != nil {
		t.Fatalf("plain pending export failed: %v", err)
	}

	rawPlain, err := os.ReadFile(plainManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var plainManifest metronome.PendingManifest
	if err := json.Unmarshal(rawPlain, &plainManifest); err != nil {
		t.Fatal(err)
	}
	byCase := map[string]metronome.PendingEntry{}
	for _, e := range plainManifest.Pending {
		byCase[e.CaseID] = e
		caseBytes, err := os.ReadFile(filepath.Join(plainCases, e.CaseFile))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(caseBytes), "blocked_items") || strings.Contains(string(caseBytes), `"holds"`) {
			t.Fatalf("case file %s unexpectedly gained manifest-only ranking fields:\n%s", e.CaseFile, string(caseBytes))
		}
	}

	rootEntry := byCase["plan-I_ROOT"]
	if rootEntry.BlockerKey != "" || rootEntry.BlockedItems == nil || *rootEntry.BlockedItems != 3 {
		t.Fatalf("expected plan-I_ROOT to have absent blocker_key and blocked_items=3, got %+v", rootEntry)
	}
	if len(rootEntry.Holds) != 1 || rootEntry.Holds[0].Since != "2026-04-10T08:30:00Z" || rootEntry.Holds[0].Until != "2026-04-10T10:30:00Z" {
		t.Fatalf("expected plan-I_ROOT to carry cleared hold span [08:30, 10:30], got %+v", rootEntry.Holds)
	}

	dep1, dep2 := byCase["ask-F_DEP1"], byCase["ask-F_DEP2"]
	if dep1.BlockerKey != "deploy:R_SECRET_DEPLOY" || dep2.BlockerKey != dep1.BlockerKey ||
		dep1.BlockedItems == nil || *dep1.BlockedItems != 4 || dep2.BlockedItems == nil || *dep2.BlockedItems != 4 {
		t.Fatalf("expected shared deploy blocker with deduplicated 4 blocked items, got dep1=%+v dep2=%+v", dep1, dep2)
	}

	br1, br2 := byCase["ask-F_BR1"], byCase["ask-F_BR2"]
	wantBaseKey := "base-red:acme/new-svc:" + baseSHA
	if br1.BlockerKey != wantBaseKey || br2.BlockerKey != wantBaseKey ||
		br1.BlockedItems == nil || *br1.BlockedItems != 2 || br2.BlockedItems == nil || *br2.BlockedItems != 2 {
		t.Fatalf("expected shared base-red blocker across renamed repo with 2 blocked items, got br1=%+v br2=%+v", br1, br2)
	}

	rel1, rel2 := byCase["ask-F_REL1"], byCase["ask-F_REL2"]
	if rel1.BlockerKey != "release:REL_SECRET_1" || rel2.BlockerKey != rel1.BlockerKey ||
		rel1.BlockedItems == nil || *rel1.BlockedItems != 2 || rel2.BlockedItems == nil || *rel2.BlockedItems != 2 {
		t.Fatalf("expected shared planned-release blocker with 2 blocked items, got rel1=%+v rel2=%+v", rel1, rel2)
	}

	wsPlain, wsKeyed := byCase["ask-F_WS_PLAIN"], byCase["ask-F_WS_KEYED"]
	if wsPlain.BlockerKey != "" || wsPlain.BlockedItems != nil {
		t.Fatalf("expected workstream ask without key to leave both fields absent, got %+v", wsPlain)
	}
	if wsKeyed.BlockerKey != "SECRET_SANDBOX_KEY" || wsKeyed.BlockedItems != nil {
		t.Fatalf("expected keyed workstream ask to fill blocker_key and leave blocked_items absent, got %+v", wsKeyed)
	}

	redactDir := t.TempDir()
	redactManifestPath := filepath.Join(redactDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey, Redact: true},
		AsOf:    "2026-04-10T12:00:00Z",
	}, filepath.Join(redactDir, "cases"), redactManifestPath); err != nil {
		t.Fatalf("redacted pending export failed: %v", err)
	}
	rawRedacted, err := os.ReadFile(redactManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"R_SECRET_DEPLOY", "REL_SECRET_1", "SECRET_SANDBOX_KEY", "new-svc", "old-svc", baseSHA} {
		if strings.Contains(string(rawRedacted), secret) {
			t.Fatalf("redacted pending manifest leaked %q:\n%s", secret, string(rawRedacted))
		}
	}

	withHeldDep2 := append(append([]metronome.Event(nil), events...), metronome.Event{
		Seq: 37, ID: "B37", Type: "flow_wait_annotated", At: ts("2026-04-10T10:00:00Z"),
		Data: mustRawJSON(t, map[string]any{
			"subject": map[string]any{"kind": "item", "id": "I_DEP2"},
			"wait":    map[string]any{"at": "2026-04-10T10:00:00Z", "revisit_at": "2026-04-11T00:00:00Z"},
		}),
	})
	splitEvents := make([]metronome.Event, 0, len(withHeldDep2))
	for _, ev := range withHeldDep2 {
		if ev.Seq == 13 {
			ev.Data = mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_DEP1",
				"title": "Deploy item 1 without cycle to DEP2", "owner": "pat@example.com",
			})
		} else if ev.Seq == 14 {
			ev.Data = mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_DEP2",
				"title": "Deploy item 2 without cycle to DEP1", "owner": "pat@example.com",
			})
		}
		splitEvents = append(splitEvents, ev)
	}
	splitDir := t.TempDir()
	splitManifestPath := filepath.Join(splitDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(splitEvents, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey},
		AsOf:    "2026-04-10T12:00:00Z",
	}, filepath.Join(splitDir, "cases"), splitManifestPath); err != nil {
		t.Fatalf("split held/unheld pending export failed: %v", err)
	}
	snap, err := report.ReadSnapshot(splitManifestPath)
	if err != nil {
		t.Fatalf("ReadSnapshot rejected exported pending manifest: %v", err)
	}
	built := report.BuildWith(nil, nil, report.Options{MinCases: 1, Open: &snap})
	if len(built.Open.Blockers) != 6 || len(built.Open.HeldBlockers) != 1 {
		t.Fatalf("unexpected open groups from exported manifest: unheld=%+v held=%+v", built.Open.Blockers, built.Open.HeldBlockers)
	}
	if built.Open.Blockers[0].Cases[0].CaseID != "plan-I_ROOT" || *built.Open.Blockers[0].BlockedItems != 3 ||
		*built.Open.Blockers[0].WaitOutsideHoldsSeconds != 6900 {
		t.Fatalf("expected plan-I_ROOT ranked #1 with 3 blocked items and 1h55m wait outside cleared hold, got %+v", built.Open.Blockers[0])
	}
	var unheldDeploy *report.OpenBlocker
	for i := range built.Open.Blockers {
		if built.Open.Blockers[i].BlockerKey == "deploy:R_SECRET_DEPLOY" {
			unheldDeploy = &built.Open.Blockers[i]
			break
		}
	}
	if unheldDeploy == nil || unheldDeploy.Questions != 1 || unheldDeploy.BlockedItems == nil || *unheldDeploy.BlockedItems != 2 {
		t.Fatalf("held deploy ask inflated unheld deploy group: %+v", unheldDeploy)
	}

	laterReleaseFail := append(append([]metronome.Event(nil), splitEvents...),
		metronome.Event{
			Seq: 38, ID: "B38", Type: "flag_resolved", At: ts("2026-04-10T12:01:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F_DEP1", "answer": "Proceed", "resolution": "answered"}),
		},
		metronome.Event{
			Seq: 39, ID: "B39", Type: "release_reported", At: ts("2026-04-10T12:02:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_DEP1", "outcome": "failed", "reason": "Smoke check failed"}),
		},
		metronome.Event{
			Seq: 40, ID: "B40", Type: "flag_raised", At: ts("2026-04-10T12:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_REL_FAIL_AFTER_DEPLOY", "subject": map[string]any{"kind": "item", "id": "I_DEP1"},
				"ask": "decide", "question": "Release of I_DEP1 failed", "owner": "pat@example.com",
			}),
		},
	)
	laterDir := t.TempDir()
	laterManifestPath := filepath.Join(laterDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(laterReleaseFail, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey},
		AsOf:    "2026-04-10T12:05:00Z",
	}, filepath.Join(laterDir, "cases"), laterManifestPath); err != nil {
		t.Fatalf("later release-failure pending export failed: %v", err)
	}
	rawLater, err := os.ReadFile(laterManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var laterManifest metronome.PendingManifest
	if err := json.Unmarshal(rawLater, &laterManifest); err != nil {
		t.Fatal(err)
	}
	for _, entry := range laterManifest.Pending {
		if entry.CaseID == "ask-F_REL_FAIL_AFTER_DEPLOY" && entry.BlockerKey != "" {
			t.Fatalf("later release failure ask inherited stale deploy blocker_key: %+v", entry)
		}
	}

	edgeEvents := []metronome.Event{
		{Seq: 1, ID: "X1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme"})},
		{Seq: 2, ID: "X2", Type: "item_added", At: ts("2026-04-10T08:01:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I1", "ref": "ACME-I1", "title": "Item 1", "owner": "pat@example.com"})},
		{Seq: 3, ID: "X3", Type: "item_added", At: ts("2026-04-10T08:02:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I2", "ref": "ACME-I2", "title": "Item 2", "owner": "pat@example.com"})},
		{Seq: 4, ID: "X4", Type: "item_added", At: ts("2026-04-10T08:03:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I3", "ref": "I1", "title": "Item whose ref shadows I1 ID", "owner": "pat@example.com"})},
		{Seq: 5, ID: "X5", Type: "item_added", At: ts("2026-04-10T08:04:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I4", "ref": "ACME-I4", "after": []string{"I1"}, "title": "Depends on ref I1 (item I3)", "owner": "pat@example.com"})},
		{Seq: 6, ID: "X6", Type: "item_added", At: ts("2026-04-10T08:05:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_REOPEN", "ref": "ACME-REOPEN", "title": "Done then reverted", "owner": "pat@example.com"})},
		{Seq: 7, ID: "X7", Type: "item_added", At: ts("2026-04-10T08:05:30Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_REOPEN_DEP", "after": []string{"ACME-REOPEN"}, "title": "Waits on reopened item", "owner": "pat@example.com"})},
		{Seq: 8, ID: "X8", Type: "flag_raised", At: ts("2026-04-10T08:06:00Z"), Data: mustRawJSON(t, map[string]any{"flag_id": "F_OLD_BEFORE_DONE", "subject": map[string]any{"kind": "item", "id": "I_REOPEN"}, "ask": "answer", "question": "Old pre-done flag", "owner": "pat@example.com"})},
		{Seq: 9, ID: "X9", Type: "item_done", At: ts("2026-04-10T08:07:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_REOPEN"})},
		{Seq: 10, ID: "X10", Type: "deploy_revert", At: ts("2026-04-10T08:08:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I_REOPEN"})},
		{Seq: 11, ID: "X11", Type: "flag_raised", At: ts("2026-04-10T08:09:00Z"), Data: mustRawJSON(t, map[string]any{"flag_id": "F_NEW_AFTER_REVERT", "subject": map[string]any{"kind": "item", "id": "I_REOPEN"}, "ask": "decide", "question": "Post-revert question", "owner": "pat@example.com", "blocker_key": "pat@example.com"})},
		{Seq: 12, ID: "X12", Type: "flag_raised", At: ts("2026-04-10T08:10:00Z"), Data: mustRawJSON(t, map[string]any{"flag_id": "F_I1", "subject": map[string]any{"kind": "item", "id": "I1"}, "ask": "answer", "question": "On I1", "owner": "pat@example.com"})},
		{Seq: 13, ID: "X13", Type: "flag_raised", At: ts("2026-04-10T08:11:00Z"), Data: mustRawJSON(t, map[string]any{"flag_id": "F_I3", "subject": map[string]any{"kind": "item", "id": "I3"}, "ask": "answer", "question": "On I3", "owner": "pat@example.com"})},
		{Seq: 14, ID: "X14", Type: "planned_release_created", At: ts("2026-04-10T08:12:00Z"), Data: mustRawJSON(t, map[string]any{"release_id": "L1", "members": []map[string]any{{"item_id": "I1"}, {"item_id": "I2"}}})},
		{Seq: 15, ID: "X15", Type: "release_reported", At: ts("2026-04-10T08:13:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I1", "outcome": "passed", "summary": "ok"})},
		{Seq: 16, ID: "X16", Type: "release_reported", At: ts("2026-04-10T08:14:00Z"), Data: mustRawJSON(t, map[string]any{"item_id": "I2", "outcome": "passed", "summary": "ok"})},
		{Seq: 17, ID: "X17", Type: "flag_raised", At: ts("2026-04-10T08:15:00Z"), Data: mustRawJSON(t, map[string]any{"flag_id": "F_REL_VERIFY", "subject": map[string]any{"kind": "item", "id": "I1"}, "ask": "verify", "question": "Verify I1", "owner": "pat@example.com"})},
		{Seq: 18, ID: "X18", Type: "flag_raised", At: ts("2026-04-10T08:16:00Z"), Data: mustRawJSON(t, map[string]any{"flag_id": "F_REL_UNRELATED_DECIDE", "subject": map[string]any{"kind": "item", "id": "I2"}, "ask": "decide", "question": "Unrelated decide on I2", "owner": "pat@example.com"})},
		{Seq: 19, ID: "X19", Type: "item_added", At: ts("2026-04-10T08:17:00Z"), Data: mustRawJSON(t, map[string]any{"workstream": "acme", "item_id": "I_SOLO_DEPLOY", "title": "Single deploy item", "owner": "pat@example.com"})},
		{Seq: 20, ID: "solo-dep/0", Type: "deploy_reported", At: ts("2026-04-10T08:18:00Z"), Data: mustRawJSON(t, map[string]any{"run_id": "R_SOLO", "items": []string{"I_SOLO_DEPLOY"}, "result": map[string]any{"verdict": "needs_person", "ask": "Approve solo deploy?"}})},
		{Seq: 21, ID: "solo-dep/1", Type: "flag_raised", At: ts("2026-04-10T08:18:00Z"), Data: mustRawJSON(t, map[string]any{"flag_id": "F_SOLO_DEPLOY", "subject": map[string]any{"kind": "item", "id": "I_SOLO_DEPLOY"}, "ask": "decide", "question": "Deploy of I_SOLO_DEPLOY needs you", "owner": "pat@example.com"})},
	}
	edgeDir := t.TempDir()
	edgeManifestPath := filepath.Join(edgeDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(edgeEvents, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey},
		AsOf:    "2026-04-10T09:00:00Z",
	}, filepath.Join(edgeDir, "cases"), edgeManifestPath); err != nil {
		t.Fatalf("edge pending export failed: %v", err)
	}
	rawEdge, err := os.ReadFile(edgeManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var edgeManifest metronome.PendingManifest
	if err := json.Unmarshal(rawEdge, &edgeManifest); err != nil {
		t.Fatal(err)
	}
	edgeByCase := map[string]metronome.PendingEntry{}
	for _, entry := range edgeManifest.Pending {
		edgeByCase[entry.CaseID] = entry
	}
	if _, resurrected := edgeByCase["ask-F_OLD_BEFORE_DONE"]; resurrected {
		t.Fatalf("pre-done ask resurrected after deploy_revert: %+v", edgeManifest.Pending)
	}
	reopenedAsk := edgeByCase["ask-F_NEW_AFTER_REVERT"]
	if reopenedAsk.BlockedItems == nil || *reopenedAsk.BlockedItems != 2 {
		t.Fatalf("expected reopened item ask to count itself + dependent = 2, got %+v", reopenedAsk)
	}
	if !strings.HasPrefix(reopenedAsk.BlockerKey, "blocker-") || strings.Contains(reopenedAsk.BlockerKey, "pat") {
		t.Fatalf("non-plain explicit blocker_key leaked raw prefix instead of opaque digest: %q", reopenedAsk.BlockerKey)
	}
	if *edgeByCase["ask-F_I1"].BlockedItems != 1 || *edgeByCase["ask-F_I3"].BlockedItems != 2 {
		t.Fatalf("ref shadowing item_id failed: I1=%+v I3=%+v", edgeByCase["ask-F_I1"], edgeByCase["ask-F_I3"])
	}
	if edgeByCase["ask-F_REL_VERIFY"].BlockerKey != "release:L1" || edgeByCase["ask-F_REL_UNRELATED_DECIDE"].BlockerKey != "" {
		t.Fatalf("planned release sign-off key leaked onto non-verify ask: verify=%+v decide=%+v", edgeByCase["ask-F_REL_VERIFY"], edgeByCase["ask-F_REL_UNRELATED_DECIDE"])
	}
	if edgeByCase["ask-F_SOLO_DEPLOY"].BlockerKey != "" {
		t.Fatalf("single-item deploy_reported unexpectedly received shared deploy blocker_key: %+v", edgeByCase["ask-F_SOLO_DEPLOY"])
	}
}
