package metronome_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/lessons"
	"github.com/playlist-tech/dramaturg/internal/record"
	"github.com/playlist-tech/dramaturg/internal/report"
)

func statedReasonsFixture(t *testing.T) []metronome.Event {
	t.Helper()
	l := &eventLog{t: t}
	l.add("workstream_created", "2026-05-01T09:00:00Z", map[string]any{"workstream": "acme"})
	l.add("item_added", "2026-05-01T09:01:00Z", map[string]any{
		"workstream": "acme", "item_id": "I1", "ref": "https://example.com/issues/1",
		"title": "Split migration from handler", "intent": "Ship safely.", "owner": planOwner, "predicted_tier": 2,
	})
	l.add("plan_proposed", "2026-05-01T09:02:00Z", map[string]any{
		"item_id": "I1", "run_id": "R1", "approver": planOwner,
		"slices": []map[string]any{{"title": "Schema and handler together", "repo": "acme/service"}},
	})
	l.add("plan_declined", "2026-05-01T09:05:00Z", map[string]any{
		"item_id": "I1", "revision": 3, "reason": "Split the migration slice from the API handler change.",
	})
	l.add("plan_proposed", "2026-05-01T09:10:00Z", map[string]any{
		"item_id": "I1", "run_id": "R2", "approver": planOwner,
		"slices": []map[string]any{
			{"title": "Schema migration", "repo": "acme/service"},
			{"title": "Handler change", "repo": "acme/service", "after": []int{1}},
		},
	})
	l.add("plan_approved", "2026-05-01T09:12:00Z", map[string]any{
		"item_id": "I1", "revision": 5, "confirmed_tier": 2, "slice_ids": []string{"I1.1", "I1.2"},
	})
	l.add("amend_proposed", "2026-05-01T09:20:00Z", map[string]any{
		"item_id": "I1", "run_id": "R3", "approver": planOwner,
		"slices": []map[string]any{{"replaces": 2, "title": "Drop rollback flag immediately", "repo": "acme/service"}},
	})
	l.add("amend_declined", "2026-05-01T09:25:00Z", map[string]any{
		"item_id": "I1", "revision": 7, "reason": "Keep the rollback flag until canary finishes.",
	})
	l.add("plan_sent_back", "2026-05-01T09:30:00Z", map[string]any{
		"item_id": "I1", "reason": "Post-approval withdrawal is not a decision.",
	})

	l.add("item_added", "2026-05-01T09:35:00Z", map[string]any{
		"workstream": "acme", "item_id": "I2", "ref": "https://example.com/issues/2",
		"title": "Add metrics counter", "intent": "Track queue depth.", "owner": planOwner, "predicted_tier": 2,
	})
	l.add("plan_proposed", "2026-05-01T09:36:00Z", map[string]any{
		"item_id": "I2", "run_id": "R4", "approver": planOwner,
		"slices": []map[string]any{{"title": "Unbounded label cardinality", "repo": "acme/service"}},
	})
	l.add("plan_declined", "2026-05-01T09:40:00Z", map[string]any{
		"item_id": "I2", "revision": 11, "reason": " \uFEFF \n\t ",
	})
	l.add("plan_declined", "2026-05-01T09:41:00Z", map[string]any{
		"item_id": "I2", "revision": 999, "reason": "Orphan decline without open proposal.",
	})

	l.add("item_added", "2026-05-01T09:45:00Z", map[string]any{
		"workstream": "acme", "item_id": "I3", "ref": "https://example.com/issues/3",
		"title": "Auto-gated plan and free-text asks", "intent": "Check exclusions.", "owner": planOwner, "predicted_tier": 1,
	})
	l.add("plan_proposed", "2026-05-01T09:46:00Z", map[string]any{
		"item_id": "I3", "run_id": "R5", "approver": planOwner,
		"slices": []map[string]any{{"title": "Small fix", "repo": "acme/service"}},
	})
	l.add("plan_approved", "2026-05-01T09:46:05Z", map[string]any{
		"item_id": "I3", "revision": 15, "confirmed_tier": 1, "slice_ids": []string{"I3.1"},
	})
	l.add("plan_auto_approved", "2026-05-01T09:46:05Z", map[string]any{
		"item_id": "I3", "notice_id": "N3",
	})
	l.add("flag_raised", "2026-05-01T09:50:00Z", map[string]any{
		"flag_id": "F3", "subject": map[string]any{"kind": "item", "id": "I3"},
		"ask": "answer", "question": "Use 5m timeout?", "owner": planOwner,
	})
	l.add("flag_resolved", "2026-05-01T09:52:00Z", map[string]any{
		"flag_id": "F3", "owner": planOwner, "answer": "Yes, 5m timeout.", "resolution": "answered",
	})
	return l.events
}

func TestReasonsExportWritesDeclineReasonsAndJoinsLessonsDrafting(t *testing.T) {
	events := statedReasonsFixture(t)
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	decisionsPath := filepath.Join(root, "decisions.json")
	reasonsPath := filepath.Join(root, "out", "reasons.json")

	summary, err := metronome.ExportEvents(events, metronome.Options{
		Key:         []byte("stable-reasons-test-key"),
		ReasonsPath: reasonsPath,
	}, casesDir, decisionsPath)
	if err != nil {
		t.Fatal(err)
	}
	wantSummary := metronome.ReasonsSummary{
		Written:               2,
		DeclinesWithoutReason: 1,
	}
	if summary.Reasons == nil || *summary.Reasons != wantSummary {
		t.Fatalf("reasons summary = %+v, want %+v", summary.Reasons, wantSummary)
	}

	info, err := os.Stat(reasonsPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("reasons file permissions = %04o, want 0600", perm)
	}

	rawReasons, err := os.ReadFile(reasonsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawReasons), planOwner) || strings.Contains(string(rawReasons), "Orphan decline") || strings.Contains(string(rawReasons), "Post-approval withdrawal") || strings.Contains(string(rawReasons), "5m timeout") {
		t.Fatalf("unexpected content in reasons.json:\n%s", rawReasons)
	}
	parsedReasons, err := lessons.ParseReasons(rawReasons)
	if err != nil {
		t.Fatalf("ParseReasons failed: %v\n%s", err, rawReasons)
	}
	if len(parsedReasons) != 2 {
		t.Fatalf("len(parsedReasons) = %d, want 2", len(parsedReasons))
	}

	resultsDir := filepath.Join(root, "results")
	if _, err := backtest.Run(context.Background(), backtest.Config{
		CasesDir:      casesDir,
		DecisionsFile: decisionsPath,
		OutDir:        resultsDir,
		Invoke: func(_ context.Context, c format.Case, judge bool) (format.Advice, record.Run) {
			if judge {
				return format.Advice{
					SchemaVersion:     format.SchemaVersionV1,
					ID:                "adv-judge",
					CaseID:            c.ID,
					CaseRevision:      c.Revision,
					Verdict:           format.VerdictRecommend,
					RecommendedOption: "agree",
					Reason:            "Matches.",
					Confidence:        "high",
				}, record.Run{RunID: "run-judge", AdviceValid: true}
			}
			adv := format.Advice{
				SchemaVersion: format.SchemaVersionV1,
				ID:            "adv-" + c.ID,
				CaseID:        c.ID,
				CaseRevision:  c.Revision,
				Verdict:       format.VerdictRecommend,
				Confidence:    "medium",
				Reason:        "Looks small enough to ship.",
			}
			if len(c.Options) > 0 {
				adv.RecommendedOption = "approve"
			} else {
				adv.RecommendedAnswer = "Yes, 5m timeout."
			}
			return adv, record.Run{RunID: "run-" + c.ID, AdviceValid: true}
		},
	}); err != nil {
		t.Fatal(err)
	}

	results, err := report.ReadResults(resultsDir)
	if err != nil {
		t.Fatal(err)
	}
	rawDecisions, err := os.ReadFile(decisionsPath)
	if err != nil {
		t.Fatal(err)
	}
	set, err := decisions.Parse(rawDecisions)
	if err != nil {
		t.Fatal(err)
	}
	file, err := lessons.Build(results, set, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.Proposals) != 1 {
		t.Fatalf("len(file.Proposals) = %d, want 1 (%+v)", len(file.Proposals), file)
	}
	sources := lessons.NewSources(results, set, parsedReasons)
	if !sources.Bound(file.Proposals[0]) {
		t.Fatal("expected proposal decisions to carry decision_digest bindings")
	}
	draftCase, statedCount, err := sources.DraftCase(file.Proposals[0])
	if err != nil {
		t.Fatal(err)
	}
	if statedCount != 2 {
		t.Fatalf("statedCount = %d, want 2", statedCount)
	}
	var joinedEvidence strings.Builder
	for _, ev := range draftCase.Evidence {
		joinedEvidence.WriteString(ev.Summary)
		joinedEvidence.WriteByte('\n')
	}
	for _, want := range []string{
		"Their stated reason: Split the migration slice from the API handler change.",
		"Their stated reason: Keep the rollback flag until canary finishes.",
		"No reason was recorded.",
	} {
		if !strings.Contains(joinedEvidence.String(), want) {
			t.Errorf("draft case evidence lacks %q:\n%s", want, joinedEvidence.String())
		}
	}
}

func TestReasonsExportShortensOversizedAndControlCharacterReasonsWithinSchemaBounds(t *testing.T) {
	l := &eventLog{t: t}
	l.add("workstream_created", "2026-05-01T09:00:00Z", map[string]any{"workstream": "acme"})
	l.add("item_added", "2026-05-01T09:01:00Z", map[string]any{
		"workstream": "acme", "item_id": "I1", "title": "First item", "owner": planOwner,
	})
	l.add("plan_proposed", "2026-05-01T09:02:00Z", map[string]any{
		"item_id": "I1", "run_id": "R1", "approver": planOwner,
		"slices": []map[string]any{{"title": "Slice 1", "repo": "acme/service"}},
	})
	l.add("plan_declined", "2026-05-01T09:03:00Z", map[string]any{
		"item_id": "I1", "revision": 3, "reason": strings.Repeat("é", 4500),
	})
	l.add("plan_proposed", "2026-05-01T09:04:00Z", map[string]any{
		"item_id": "I1", "run_id": "R2", "approver": planOwner,
		"slices": []map[string]any{{"title": "Slice 2", "repo": "acme/service"}},
	})
	l.add("plan_declined", "2026-05-01T09:05:00Z", map[string]any{
		"item_id": "I1", "revision": 5, "reason": "First\x00word\r\nSecond\x07line\tkept",
	})

	dir := t.TempDir()
	reasonsPath := filepath.Join(dir, "reasons.json")
	summary, err := metronome.ExportEvents(l.events, metronome.Options{
		ReasonsPath: reasonsPath,
	}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantSummary := metronome.ReasonsSummary{
		Written:   2,
		Shortened: 1,
	}
	if summary.Reasons == nil || *summary.Reasons != wantSummary {
		t.Fatalf("reasons summary = %+v, want %+v", summary.Reasons, wantSummary)
	}

	raw, err := os.ReadFile(reasonsPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lessons.ParseReasons(raw); err != nil {
		t.Fatalf("ParseReasons failed: %v", err)
	}
	var doc struct {
		Reasons []struct {
			CaseRevision string `json:"case_revision"`
			Reason       string `json:"reason"`
		} `json:"reasons"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Reasons) != 2 {
		t.Fatalf("len(doc.Reasons) = %d, want 2", len(doc.Reasons))
	}
	if runes := utf8.RuneCountInString(doc.Reasons[0].Reason); runes != 4000 || !strings.HasSuffix(doc.Reasons[0].Reason, "…") {
		t.Errorf("oversized reason rune count = %d, suffix = %q; want 4000 ending in ellipsis", runes, doc.Reasons[0].Reason[len(doc.Reasons[0].Reason)-6:])
	}
	if strings.ContainsAny(doc.Reasons[1].Reason, "\x00\x07\r") || doc.Reasons[1].Reason != "First word\nSecond line\tkept" {
		t.Errorf("control-sanitized reason = %q, want clean text", doc.Reasons[1].Reason)
	}
}

func TestReasonsExportFollowsCohortFiltersAndOmitsSummaryWhenUnrequested(t *testing.T) {
	l := &eventLog{t: t}
	l.add("workstream_created", "2026-05-01T09:00:00Z", map[string]any{"workstream": "acme"})
	l.add("workstream_created", "2026-05-01T09:00:01Z", map[string]any{"workstream": "other"})
	l.add("item_added", "2026-05-01T09:01:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_EARLY", "title": "Early", "owner": planOwner,
	})
	l.add("plan_proposed", "2026-05-01T09:02:00Z", map[string]any{
		"item_id": "I_EARLY", "run_id": "R1", "approver": planOwner,
		"slices": []map[string]any{{"title": "Early slice", "repo": "acme/service"}},
	})
	l.add("plan_declined", "2026-05-01T09:05:00Z", map[string]any{
		"item_id": "I_EARLY", "revision": 4, "reason": "Early reason before window.",
	})
	l.add("item_added", "2026-05-01T10:00:00Z", map[string]any{
		"workstream": "acme", "item_id": "I_IN", "title": "In window", "owner": planOwner,
	})
	l.add("plan_proposed", "2026-05-01T10:01:00Z", map[string]any{
		"item_id": "I_IN", "run_id": "R2", "approver": planOwner,
		"slices": []map[string]any{{"title": "In slice", "repo": "acme/service"}},
	})
	l.add("plan_declined", "2026-05-01T10:05:00Z", map[string]any{
		"item_id": "I_IN", "revision": 7, "reason": "In-window reason.",
	})
	l.add("item_added", "2026-05-01T10:02:00Z", map[string]any{
		"workstream": "other", "item_id": "I_OTHER", "title": "Other workstream", "owner": planOwner,
	})
	l.add("plan_proposed", "2026-05-01T10:03:00Z", map[string]any{
		"item_id": "I_OTHER", "run_id": "R3", "approver": planOwner,
		"slices": []map[string]any{{"title": "Other slice", "repo": "acme/service"}},
	})
	l.add("plan_declined", "2026-05-01T10:06:00Z", map[string]any{
		"item_id": "I_OTHER", "revision": 10, "reason": "Other workstream reason.",
	})

	dir := t.TempDir()
	reasonsPath := filepath.Join(dir, "reasons.json")
	summary, err := metronome.ExportEvents(l.events, metronome.Options{
		Workstream:   "acme",
		DecidedSince: "2026-05-01T10:00:00Z",
		ReasonsPath:  reasonsPath,
	}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if summary.Reasons == nil || *summary.Reasons != (metronome.ReasonsSummary{Written: 1}) {
		t.Fatalf("reasons summary = %+v, want {Written:1}", summary.Reasons)
	}
	raw, err := os.ReadFile(reasonsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "In-window reason.") || strings.Contains(string(raw), "Early reason") || strings.Contains(string(raw), "Other workstream") {
		t.Fatalf("cohort filtering failed:\n%s", raw)
	}

	plainDir := t.TempDir()
	plainSummary, err := metronome.ExportEvents(l.events, metronome.Options{}, filepath.Join(plainDir, "cases"), filepath.Join(plainDir, "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if plainSummary.Reasons != nil {
		t.Fatalf("expected nil Reasons summary when unrequested, got %+v", plainSummary.Reasons)
	}
	encoded, _ := json.Marshal(plainSummary)
	if strings.Contains(string(encoded), "reasons") {
		t.Errorf("summary JSON mentions reasons when unrequested: %s", encoded)
	}
}

func TestReasonsExportRefusesRedactedAndPendingModesAndOverlappingPaths(t *testing.T) {
	events := statedReasonsFixture(t)
	noNetwork := inMemoryClient(func(_ http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected HTTP request before option validation: %s", r.URL.String())
	})

	t.Run("redact refused on events and http", func(t *testing.T) {
		dir := t.TempDir()
		reasonsPath := filepath.Join(dir, "reasons.json")
		_, err := metronome.ExportEvents(events, metronome.Options{
			Redact:      true,
			ReasonsPath: reasonsPath,
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
		if err == nil || !strings.Contains(err.Error(), "--redact") {
			t.Fatalf("ExportEvents redact error = %v, want --redact refusal", err)
		}
		_, err = metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
			BaseURL: "https://metronome.example.com",
			Token:   "tok",
			Client:  noNetwork,
			Options: metronome.Options{Redact: true, ReasonsPath: reasonsPath},
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
		if err == nil || !strings.Contains(err.Error(), "--redact") {
			t.Fatalf("ExportHTTP redact error = %v, want --redact refusal before network", err)
		}
		if _, statErr := os.Lstat(reasonsPath); !os.IsNotExist(statErr) {
			t.Errorf("reasons file exists after refusal: %v", statErr)
		}
	})

	t.Run("pending refused on events and http", func(t *testing.T) {
		dir := t.TempDir()
		reasonsPath := filepath.Join(dir, "reasons.json")
		_, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{
			Options: metronome.Options{ReasonsPath: reasonsPath},
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "pending.json"))
		if err == nil || !strings.Contains(err.Error(), "--pending") {
			t.Fatalf("ExportPendingEvents error = %v, want --pending refusal", err)
		}
		_, err = metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
			BaseURL: "https://metronome.example.com",
			Token:   "tok",
			Client:  noNetwork,
			Options: metronome.PendingOptions{Options: metronome.Options{ReasonsPath: reasonsPath}},
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "pending.json"))
		if err == nil || !strings.Contains(err.Error(), "--pending") {
			t.Fatalf("ExportPendingHTTP error = %v, want --pending refusal before network", err)
		}
	})

	for name, place := range map[string]func(dir string) (reasons, responses string){
		"an existing file": func(dir string) (string, string) {
			path := filepath.Join(dir, "kept.json")
			if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			return path, ""
		},
		"an existing directory": func(dir string) (string, string) {
			path := filepath.Join(dir, "existing-dir")
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			return path, ""
		},
		"a dangling symlink": func(dir string) (string, string) {
			path := filepath.Join(dir, "dangling.json")
			if err := os.Symlink(filepath.Join(dir, "missing-target"), path); err != nil {
				t.Skip(err)
			}
			return path, ""
		},
		"inside the cases directory":                func(dir string) (string, string) { return filepath.Join(dir, "cases", "reasons.json"), "" },
		"the cases directory":                       func(dir string) (string, string) { return filepath.Join(dir, "cases"), "" },
		"above the cases directory":                 func(dir string) (string, string) { return dir, "" },
		"the decisions file":                        func(dir string) (string, string) { return filepath.Join(dir, "decisions.json"), "" },
		"the decisions file in another letter case": func(dir string) (string, string) { return filepath.Join(dir, "DECISIONS.json"), "" },
		"the responses file in another letter case": func(dir string) (string, string) {
			return filepath.Join(dir, "RESPONSES.json"), filepath.Join(dir, "responses.json")
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			reasonsPath, responsesPath := place(dir)
			_, err := metronome.ExportEvents(events, metronome.Options{
				ReasonsPath:   reasonsPath,
				ResponsesPath: responsesPath,
			}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
			if err == nil || !strings.Contains(err.Error(), "reasons output") {
				t.Fatalf("error = %v, want reasons output refusal", err)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "cases")); !os.IsNotExist(statErr) {
				t.Errorf("cases directory was created before refusal")
			}
			if kept, readErr := os.ReadFile(filepath.Join(dir, "kept.json")); readErr == nil && string(kept) != "keep" {
				t.Errorf("existing file was modified")
			}
		})
	}
}
