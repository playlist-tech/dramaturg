package backtest

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func TestEveryResultRecordsHowManyOptionsTheCaseAllowed(t *testing.T) {
	one := format.Case{ID: "case-a", Options: []format.Option{{ID: "approve"}}}
	for name, err := range map[string]error{
		"decided":      nil,
		"no decision":  decisions.ErrNotFound,
		"bad decision": errors.New("mismatch"),
	} {
		r := initialResult(one, decisions.Decision{Source: "human", Outcome: "unknown"}, err)
		if r.OptionCount == nil || *r.OptionCount != 1 {
			t.Errorf("%s: option count %v, want 1", name, r.OptionCount)
		}
	}

	assessed := 0
	cfg := parallelConfig(t, 1, func(_ context.Context, c format.Case, judge bool) (format.Advice, record.Run) {
		run := record.Run{RunID: "run-" + c.ID, AdviceValid: true}
		if judge {
			return format.Advice{Verdict: "recommend", RecommendedOption: "agree"}, run
		}
		assessed++
		if len(c.Options) > 0 {
			return optionAdvice(c.ID, c.Revision, "hold"), run
		}
		advice := optionAdvice(c.ID, c.Revision, "")
		advice.RecommendedAnswer = "Keep failed deliveries for 14 days."
		return advice, run
	})
	results := runRecorded(t, cfg)
	for id, want := range map[string]int{"export": 2, "rollout": 2, "retention": 0} {
		if got := results[id].OptionCount; got == nil || *got != want {
			t.Errorf("%s: option count %v, want %d", id, got, want)
		}
	}

	path := filepath.Join(cfg.OutDir, "rollout.result.json")
	rewrite := func(change func(map[string]json.RawMessage)) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		change(fields)
		edited, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, edited, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Resume = true

	rewrite(func(fields map[string]json.RawMessage) {
		delete(fields, "option_count")
		delete(fields, "decision_digest")
	})
	assessed = 0
	if summary, err := Run(t.Context(), cfg); err != nil || summary.Resumed != 3 || assessed != 0 {
		t.Fatalf("resume over a result without an option count: %+v, %v, %d assessed", summary, err, assessed)
	}
	filled, err := readResult(path)
	if err != nil || filled.OptionCount == nil || *filled.OptionCount != 2 || filled.RunID != results["rollout"].RunID {
		t.Errorf("the older result was not filled in from its case: %+v, %v", filled, err)
	}
	if filled.DecisionDigest == "" || filled.DecisionDigest != results["rollout"].DecisionDigest {
		t.Error("resume did not restore the decision digest")
	}

	answerPath := filepath.Join(cfg.OutDir, "retention.result.json")
	original := results["retention"]
	legacy := original
	legacy.DecisionDigest = ""
	if err := save(answerPath, legacy); err != nil {
		t.Fatal(err)
	}
	cfg.Invoke = func(context.Context, format.Case, bool) (format.Advice, record.Run) {
		t.Error("resume called the assessor or judge again")
		return format.Advice{}, record.Run{}
	}
	text := runRecorded(t, cfg)["retention"]
	if text.DecisionDigest == "" || text.DecisionDigest != original.DecisionDigest || text.RunID != original.RunID || text.JudgeRunID != original.JudgeRunID {
		t.Error("resume did not restore the answer binding and retain both run IDs")
	}
	text.DecisionDigest = "different"
	if err := save(answerPath, text); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "inputs changed") {
		t.Fatalf("resume over a mismatched answer binding: %v", err)
	}
	if err := save(answerPath, original); err != nil {
		t.Fatal(err)
	}

	rewrite(func(fields map[string]json.RawMessage) { fields["option_count"] = json.RawMessage("1") })
	if _, err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "inputs changed") || assessed != 0 {
		t.Fatalf("resume over a count that contradicts the case: %v, %d assessed", err, assessed)
	}
	rewrite(func(fields map[string]json.RawMessage) {
		fields["option_count"] = json.RawMessage("2")
		fields["decision_digest"] = json.RawMessage(`"different"`)
	})
	if _, err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "inputs changed") || assessed != 0 {
		t.Fatalf("resume over a changed decision digest: %v, %d assessed", err, assessed)
	}
}
