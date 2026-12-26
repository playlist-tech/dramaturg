package backtest

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func recordedAt(t *testing.T, stamp, runID string, advice format.Advice) Recorded {
	t.Helper()
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		t.Fatal(err)
	}
	return Recorded{Advice: advice, RunID: runID, AssessedAt: at, PlaybookIDs: []string{"rule-" + runID}, PlaybookDigest: "sha256:" + runID}
}

func optionAdvice(id, revision, option string) format.Advice {
	return format.Advice{SchemaVersion: "v1", CaseID: id, CaseRevision: revision, Verdict: "recommend", RecommendedOption: option, Reason: "r", Confidence: "high"}
}

func runRecorded(t *testing.T, cfg Config) map[string]Result {
	t.Helper()
	if _, err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	results := map[string]Result{}
	for _, id := range []string{"export", "rollout", "retention"} {
		r, err := readResult(filepath.Join(cfg.OutDir, id+".result.json"))
		if err != nil {
			t.Fatal(err)
		}
		results[id] = r
	}
	return results
}

func TestRecordedAdviceIsScoredFromTheLatestAssessmentBeforeTheDecision(t *testing.T) {
	judged := 0
	cfg := parallelConfig(t, 2, func(_ context.Context, c format.Case, judge bool) (format.Advice, record.Run) {
		if !judge {
			t.Error("recorded advice must not be assessed again")
		}
		judged++
		return format.Advice{Verdict: "recommend", RecommendedOption: "agree"}, record.Run{RunID: "judge", AdviceValid: true}
	})
	cfg.Recorded = func(c format.Case) []Recorded {
		switch c.ID {
		case "export":
			return []Recorded{
				recordedAt(t, "2026-02-01T09:06:00Z", "early", optionAdvice("export", "r2", "hold")),
				recordedAt(t, "2026-02-01T09:10:00Z", "late", optionAdvice("export", "r2", "hold")),
				recordedAt(t, "2026-02-01T09:08:00Z", "shown", optionAdvice("export", "r2", "approve")),
			}
		case "rollout":
			return []Recorded{recordedAt(t, "2026-02-01T10:15:00Z", "late", optionAdvice("rollout", "r1", "hold"))}
		}
		return []Recorded{recordedAt(t, "2026-02-02T10:16:00Z", "text", format.Advice{
			SchemaVersion: "v1", CaseID: "retention", CaseRevision: "r3", Verdict: "recommend", RecommendedAnswer: "Two weeks.", Reason: "r", Confidence: "low",
		})}
	}
	results := runRecorded(t, cfg)

	export := results["export"]
	if export.Status != StatusExact || export.Agreed == nil || !*export.Agreed || export.RunID != "shown" || export.AdviceLead != "2m0s" ||
		!slices.Equal(export.PlaybookIDs, []string{"rule-shown"}) || export.PlaybookDigest != "sha256:shown" {
		t.Errorf("export: %+v", export)
	}
	rollout := results["rollout"]
	if rollout.Status != StatusFailed || rollout.Failure != FailureAdviceAfterDecision || rollout.Advice != nil || rollout.AdviceLead != "" {
		t.Errorf("rollout: %+v", rollout)
	}
	retention := results["retention"]
	if retention.Status != StatusJudged || retention.RunID != "text" || retention.JudgeRunID != "judge" || judged != 1 {
		t.Errorf("retention: %+v after %d comparisons", retention, judged)
	}
	for id, r := range results {
		if !r.RecordedAdvice || r.Counterfactual {
			t.Errorf("%s is not marked as recorded advice: %+v", id, r)
		}
	}

	cfg.Resume = true
	summary, err := Run(t.Context(), cfg)
	if err != nil || summary.Resumed != 2 || summary.Failed != 1 || judged != 1 {
		t.Fatalf("resume: %+v, %v, %d comparisons", summary, err, judged)
	}
	cfg.Recorded = func(format.Case) []Recorded { return nil }
	if _, err := Run(t.Context(), cfg); err == nil {
		t.Fatal("resume accepted results whose recorded advice is gone")
	}
}

func TestMissingAndMismatchedRecordedAdviceStaysInTheDenominator(t *testing.T) {
	cfg := parallelConfig(t, 1, func(context.Context, format.Case, bool) (format.Advice, record.Run) {
		t.Error("no runner call expected")
		return format.Advice{}, record.Run{}
	})
	cfg.Recorded = func(c format.Case) []Recorded {
		switch c.ID {
		case "export":
			first := recordedAt(t, "2026-02-01T09:07:00Z", "first", optionAdvice("export", "r2", "approve"))
			moved := recordedAt(t, "2026-02-01T09:08:00Z", "moved", optionAdvice("export", "r2", "approve"))
			moved.Recipient = "someone-else"
			return []Recorded{moved, first}
		case "rollout":
			return []Recorded{recordedAt(t, "2026-02-01T09:30:00Z", "stale", optionAdvice("rollout", "r0", "hold"))}
		}
		return nil
	}
	results := runRecorded(t, cfg)
	for id, failure := range map[string]string{"export": FailureRecipientChanged, "rollout": record.OutcomeInvalidAdvice, "retention": record.OutcomeNoAdvice} {
		r := results[id]
		if r.Status != StatusFailed || r.Failure != failure || r.Advice != nil || r.RunID != "" || r.Source != "human" {
			t.Errorf("%s: %+v", id, r)
		}
	}
}

func TestRecordedAdviceIsNeverACounterfactualSimulation(t *testing.T) {
	cfg := parallelConfig(t, 1, nil)
	cfg.Counterfactual = true
	cfg.Recorded = func(format.Case) []Recorded { return nil }
	if _, err := Run(t.Context(), cfg); err == nil {
		t.Fatal("want an error")
	}
}
