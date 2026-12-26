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
