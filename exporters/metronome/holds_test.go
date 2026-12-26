package metronome_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func TestPendingAndResolvedExportsRecordDocumentedHoldsWithoutAlteringCaseDigestsOrLeakingText(t *testing.T) {
	baseEvents := []metronome.Event{
		{
			Seq: 1, ID: "H1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "H2", Type: "item_added", At: ts("2026-04-10T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_HELD",
				"ref": "https://github.com/acme/service/issues/20", "title": "Held plan item", "owner": "pat@example.com", "predicted_tier": 2,
			}),
		},
		{
			Seq: 3, ID: "H3", Type: "plan_proposed", At: ts("2026-04-10T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_HELD",
				"slices":  []map[string]any{{"title": "Held slice", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 4, ID: "H4", Type: "flag_raised", At: ts("2026-04-10T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_PLAN", "subject": map[string]any{"kind": "item", "id": "I_HELD"},
				"ask": "approve", "question": "Approve plan for I_HELD?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 5, ID: "H5", Type: "item_added", At: ts("2026-04-10T08:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_EXEC",
				"ref": "https://github.com/acme/service/issues/21", "title": "Executing item", "owner": "pat@example.com", "predicted_tier": 1,
			}),
		},
		{
			Seq: 6, ID: "H6", Type: "plan_proposed", At: ts("2026-04-10T08:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_EXEC",
				"slices":  []map[string]any{{"title": "Exec slice", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 7, ID: "H7", Type: "plan_approved", At: ts("2026-04-10T08:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_EXEC", "revision": 6, "confirmed_tier": 1, "slice_ids": []string{"I_EXEC.1"},
			}),
		},
		{
			Seq: 8, ID: "H8", Type: "plan_auto_approved", At: ts("2026-04-10T08:04:00Z"),
			Data: mustRawJSON(t, map[string]any{"item_id": "I_EXEC"}),
		},
		{
			Seq: 9, ID: "H9", Type: "flag_raised", At: ts("2026-04-10T08:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_SLICE", "subject": map[string]any{"kind": "slice", "id": "I_EXEC.1"},
				"ask": "answer", "question": "Which config key?", "owner": "pat@example.com",
			}),
		},
	}

	stableKey := []byte("0123456789abcdef0123456789abcdef")
	beforeDir := t.TempDir()
	beforeCases := filepath.Join(beforeDir, "cases")
	beforeManifest := filepath.Join(beforeDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(baseEvents, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey},
		AsOf:    "2026-04-10T09:30:00Z",
	}, beforeCases, beforeManifest); err != nil {
		t.Fatalf("baseline pending export failed: %v", err)
	}

	withHoldEvents := append(append([]metronome.Event(nil), baseEvents...),
		metronome.Event{
			Seq: 10, ID: "H10", Type: "flow_wait_annotated", At: ts("2026-04-10T08:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_HELD"},
				"wait": map[string]any{
					"by":         "SECRET_HOLD_AUTHOR",
					"reason":     "SECRET_HOLD_REASON_TEXT",
					"at":         "2026-04-10T08:30:00Z",
					"revisit_at": "2026-04-11T00:00:00Z",
				},
			}),
		},
		metronome.Event{
			Seq: 11, ID: "H11", Type: "flow_wait_annotated", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_HELD"},
				"wait": map[string]any{
					"by":         "SECRET_HOLD_AUTHOR",
					"reason":     "SECRET_EXTENDED_HOLD_REASON",
					"at":         "2026-04-10T09:00:00Z",
					"revisit_at": "2026-04-12T00:00:00Z",
				},
			}),
		},
		metronome.Event{
			Seq: 12, ID: "H12", Type: "flow_wait_annotated", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_EXEC"},
				"wait": map[string]any{
					"by":         "SECRET_HOLD_AUTHOR",
					"reason":     "SECRET_ITEM_HOLD_ON_SLICE_PARENT",
					"at":         "2026-04-10T08:00:00Z",
					"revisit_at": "2026-04-10T10:00:00Z",
				},
			}),
		},
		metronome.Event{
			Seq: 13, ID: "H13", Type: "flow_wait_annotated", At: ts("2026-04-10T09:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "slice", "id": "I_EXEC.1"},
				"wait": map[string]any{
					"by":         "SECRET_HOLD_AUTHOR",
					"reason":     "SECRET_SLICE_HOLD_REASON",
					"at":         "2026-04-10T09:15:00Z",
					"revisit_at": "2026-04-10T11:00:00Z",
				},
			}),
		},
	)

	for _, redact := range []bool{false, true} {
		afterDir := t.TempDir()
		afterCases := filepath.Join(afterDir, "cases")
		afterManifestPath := filepath.Join(afterDir, "pending.json")
		if _, err := metronome.ExportPendingEvents(withHoldEvents, metronome.PendingOptions{
			Options: metronome.Options{Workstream: "acme", Key: stableKey, Redact: redact},
			AsOf:    "2026-04-10T09:30:00Z",
		}, afterCases, afterManifestPath); err != nil {
			t.Fatalf("pending export with holds (redact=%v) failed: %v", redact, err)
		}

		if !redact {
			for _, name := range []string{"plan-I_HELD-seq-3.case.json", "ask-F_SLICE-seq-9.case.json"} {
				beforeBytes, err := os.ReadFile(filepath.Join(beforeCases, name))
				if err != nil {
					t.Fatal(err)
				}
				afterBytes, err := os.ReadFile(filepath.Join(afterCases, name))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(beforeBytes, afterBytes) {
					t.Fatalf("case file %s changed when flow_wait_annotated was added; case_digest must stay invariant", name)
				}
			}
		}

		manifestBytes, err := os.ReadFile(afterManifestPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(manifestBytes), "SECRET_") {
			t.Fatalf("pending manifest leaked hold author or reason (redact=%v):\n%s", redact, string(manifestBytes))
		}
		var manifest metronome.PendingManifest
		if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
			t.Fatal(err)
		}
		if len(manifest.Pending) != 2 {
			t.Fatalf("expected 2 pending entries, got %+v", manifest.Pending)
		}
		if manifest.Pending[0].Hold == nil ||
			manifest.Pending[0].Hold.Since != "2026-04-10T08:30:00Z" ||
			manifest.Pending[0].Hold.RevisitAt != "2026-04-12T00:00:00Z" {
			t.Fatalf("unexpected plan hold at 09:30 (redact=%v): %+v", redact, manifest.Pending[0].Hold)
		}
		if manifest.Pending[1].Hold == nil ||
			manifest.Pending[1].Hold.Since != "2026-04-10T08:00:00Z" ||
			manifest.Pending[1].Hold.RevisitAt != "2026-04-10T11:00:00Z" {
			t.Fatalf("unexpected coalesced item+slice hold at 09:30 (redact=%v): %+v", redact, manifest.Pending[1].Hold)
		}
	}

	lapsedDir := t.TempDir()
	lapsedManifestPath := filepath.Join(lapsedDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(withHoldEvents, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme", Key: stableKey},
		AsOf:    "2026-04-10T11:00:00Z",
	}, filepath.Join(lapsedDir, "cases"), lapsedManifestPath); err != nil {
		t.Fatalf("pending export at revisit_at boundary failed: %v", err)
	}
	lapsedBytes, err := os.ReadFile(lapsedManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var lapsedManifest metronome.PendingManifest
	if err := json.Unmarshal(lapsedBytes, &lapsedManifest); err != nil {
		t.Fatal(err)
	}
	if lapsedManifest.Pending[1].Hold != nil {
		t.Fatalf("expected slice hold to lapse at exact revisit_at 11:00:00Z, got %+v", lapsedManifest.Pending[1].Hold)
	}

	resolvedEvents := append(append([]metronome.Event(nil), withHoldEvents...),
		metronome.Event{
			Seq: 14, ID: "H14", Type: "flow_wait_cleared", At: ts("2026-04-10T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_HELD"},
			}),
		},
		metronome.Event{
			Seq: 15, ID: "H15", Type: "flow_wait_annotated", At: ts("2026-04-10T11:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_HELD"},
				"wait": map[string]any{
					"by":         "SECRET_HOLD_AUTHOR",
					"reason":     "SECRET_SECOND_HOLD",
					"at":         "2026-04-10T11:00:00Z",
					"revisit_at": "2026-04-12T00:00:00Z",
				},
			}),
		},
		metronome.Event{
			Seq: 16, ID: "H16", Type: "plan_approved", At: ts("2026-04-10T12:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_HELD", "revision": 3, "confirmed_tier": 2, "slice_ids": []string{"I_HELD.1"},
			}),
		},
		metronome.Event{
			Seq: 17, ID: "H17", Type: "flag_resolved", At: ts("2026-04-10T12:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_PLAN", "resolution": "closed_without_answer",
			}),
		},
		metronome.Event{
			Seq: 18, ID: "H18", Type: "flag_resolved", At: ts("2026-04-10T12:30:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_SLICE", "answer": "Use ACME_URL", "resolution": "answered",
			}),
		},
	)

	resDir := t.TempDir()
	resCases := filepath.Join(resDir, "cases")
	resDecPath := filepath.Join(resDir, "decisions.json")
	if _, err := metronome.ExportEvents(resolvedEvents, metronome.Options{
		Workstream: "acme",
		Key:        stableKey,
	}, resCases, resDecPath); err != nil {
		t.Fatalf("resolved export with holds failed: %v", err)
	}
	decBytes, err := os.ReadFile(resDecPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(decBytes), "SECRET_") {
		t.Fatalf("decisions.json leaked hold author or reason:\n%s", string(decBytes))
	}
	decSet, err := decisions.Parse(decBytes)
	if err != nil {
		t.Fatal(err)
	}

	planCase, err := format.ReadCaseFile(filepath.Join(resCases, "plan-I_HELD-seq-3.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	planDec, err := decSet.Lookup(planCase)
	if err != nil {
		t.Fatal(err)
	}
	if planDec.HumanWait != "3h50m0s" {
		t.Fatalf("expected gross human_wait 3h50m0s preserved, got %q", planDec.HumanWait)
	}
	if len(planDec.Holds) != 2 ||
		planDec.Holds[0].SinceRFC3339() != "2026-04-10T08:30:00Z" ||
		planDec.Holds[0].UntilRFC3339() != "2026-04-10T10:00:00Z" ||
		planDec.Holds[1].SinceRFC3339() != "2026-04-10T11:00:00Z" ||
		planDec.Holds[1].UntilRFC3339() != "2026-04-10T12:00:00Z" {
		t.Fatalf("unexpected plan hold intervals: %+v", planDec.Holds)
	}

	sliceCase, err := format.ReadCaseFile(filepath.Join(resCases, "ask-F_SLICE-seq-9.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	sliceDec, err := decSet.Lookup(sliceCase)
	if err != nil {
		t.Fatal(err)
	}
	if sliceDec.HumanWait != "4h15m0s" {
		t.Fatalf("expected gross slice human_wait 4h15m0s preserved, got %q", sliceDec.HumanWait)
	}
	if len(sliceDec.Holds) != 1 ||
		sliceDec.Holds[0].SinceRFC3339() != "2026-04-10T08:15:00Z" ||
		sliceDec.Holds[0].UntilRFC3339() != "2026-04-10T11:00:00Z" {
		t.Fatalf("expected slice hold clipped to [asked_at=08:15, revisit_at=11:00], got %+v", sliceDec.Holds)
	}

	autoPlanCase, err := format.ReadCaseFile(filepath.Join(resCases, "plan-I_EXEC-seq-6.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	autoPlanDec, err := decSet.Lookup(autoPlanCase)
	if err != nil {
		t.Fatal(err)
	}
	if autoPlanDec.Source != "automatic" || len(autoPlanDec.Holds) != 0 {
		t.Fatalf("expected automatic decision to omit holds, got %+v", autoPlanDec)
	}
}

func TestHoldExportCoversSliceIsolationAutoDeployRetryClearAndMalformedEvents(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "workstream_created", At: ts("2026-04-10T08:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"workstream": "acme"}),
		},
		{
			Seq: 2, ID: "E2", Type: "item_added", At: ts("2026-04-10T08:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I_ISO",
				"ref": "https://github.com/acme/service/issues/30", "title": "Isolation item", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "flow_wait_annotated", At: ts("2026-04-10T08:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "slice", "id": "I_ISO.1"},
				"wait": map[string]any{
					"by": "pat", "reason": "slice only", "at": "2026-04-10T08:05:00Z", "revisit_at": "2026-04-11T00:00:00Z",
				},
			}),
		},
		{
			Seq: 4, ID: "E4", Type: "flag_raised", At: ts("2026-04-10T08:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_ITEM_ASK", "subject": map[string]any{"kind": "item", "id": "I_ISO"},
				"ask": "decide", "question": "Retry deploy?", "owner": "pat@example.com",
			}),
		},
	}

	pendDir := t.TempDir()
	pendManifestPath := filepath.Join(pendDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme"},
		AsOf:    "2026-04-10T08:30:00Z",
	}, filepath.Join(pendDir, "cases"), pendManifestPath); err != nil {
		t.Fatal(err)
	}
	rawManifest, err := os.ReadFile(pendManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest metronome.PendingManifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Pending) != 1 || manifest.Pending[0].Hold != nil {
		t.Fatalf("slice-level wait must not mark item-level ask as held: %+v", manifest.Pending)
	}

	itemHoldAndClear := append(append([]metronome.Event(nil), events...),
		metronome.Event{
			Seq: 5, ID: "E5", Type: "flow_wait_annotated", At: ts("2026-04-10T08:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_ISO"},
				"wait":    map[string]any{"by": "pat", "reason": "item hold", "revisit_at": "2026-04-11T00:00:00Z"},
			}),
		},
		metronome.Event{
			Seq: 6, ID: "E6", Type: "flow_wait_cleared", At: ts("2026-04-10T08:25:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_ISO"},
			}),
		},
	)
	clearedDir := t.TempDir()
	clearedManifestPath := filepath.Join(clearedDir, "pending.json")
	if _, err := metronome.ExportPendingEvents(itemHoldAndClear, metronome.PendingOptions{
		Options: metronome.Options{Workstream: "acme"},
		AsOf:    "2026-04-10T08:30:00Z",
	}, filepath.Join(clearedDir, "cases"), clearedManifestPath); err != nil {
		t.Fatal(err)
	}
	rawCleared, err := os.ReadFile(clearedManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var clearedManifest metronome.PendingManifest
	if err := json.Unmarshal(rawCleared, &clearedManifest); err != nil {
		t.Fatal(err)
	}
	if len(clearedManifest.Pending) != 1 || clearedManifest.Pending[0].Hold != nil {
		t.Fatalf("expected cleared item wait to omit pending hold: %+v", clearedManifest.Pending)
	}

	autoRetryEvents := append(append([]metronome.Event(nil), itemHoldAndClear...),
		metronome.Event{
			Seq: 7, ID: "E7", Type: "flag_resolved", At: ts("2026-04-10T08:40:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F_ITEM_ASK", "answer": "run-again", "resolution": "answered",
			}),
		},
		metronome.Event{
			Seq: 8, ID: "E8", Type: "deploy_run_again_accepted", At: ts("2026-04-10T08:40:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I_ISO", "flag_id": "F_ITEM_ASK",
			}),
		},
	)
	retryDir := t.TempDir()
	retryDecPath := filepath.Join(retryDir, "decisions.json")
	if _, err := metronome.ExportEvents(autoRetryEvents, metronome.Options{Workstream: "acme"}, filepath.Join(retryDir, "cases"), retryDecPath); err != nil {
		t.Fatalf("auto deploy retry export failed: %v", err)
	}
	retryDecBytes, err := os.ReadFile(retryDecPath)
	if err != nil {
		t.Fatal(err)
	}
	retrySet, err := decisions.Parse(retryDecBytes)
	if err != nil {
		t.Fatal(err)
	}
	retryCase, err := format.ReadCaseFile(filepath.Join(retryDir, "cases", "ask-F_ITEM_ASK-seq-4.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	retryDec, err := retrySet.Lookup(retryCase)
	if err != nil || retryDec.Source != "automatic" || len(retryDec.Holds) != 0 {
		t.Fatalf("expected automatic deploy retry decision to clear holds, got dec=%+v err=%v", retryDec, err)
	}

	malformed := append(append([]metronome.Event(nil), events...),
		metronome.Event{
			Seq: 5, ID: "E_BAD", Type: "flow_wait_annotated", At: ts("2026-04-10T08:15:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"subject": map[string]any{"kind": "item", "id": "I_ISO"},
			}),
		},
	)
	badDir := t.TempDir()
	if _, err := metronome.ExportPendingEvents(malformed, metronome.PendingOptions{}, filepath.Join(badDir, "cases"), filepath.Join(badDir, "pending.json")); err == nil {
		t.Fatal("expected flow_wait_annotated without wait payload to fail")
	}
}
