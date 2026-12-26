package backtest

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

	cfg := parallelConfig(t, 1, func(_ context.Context, c format.Case, judge bool) (format.Advice, record.Run) {
		run := record.Run{RunID: "run-" + c.ID, AdviceValid: true}
		if judge {
			return format.Advice{Verdict: "recommend", RecommendedOption: "agree"}, run
		}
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
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "option_count")
	older, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, older, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Resume = true
	if summary, err := Run(t.Context(), cfg); err != nil || summary.Resumed != 3 {
		t.Fatalf("resume over a result without an option count: %+v, %v", summary, err)
	}
	if kept, err := readResult(path); err != nil || kept.OptionCount != nil {
		t.Errorf("the older result was rewritten: %+v, %v", kept.OptionCount, err)
	}
}
