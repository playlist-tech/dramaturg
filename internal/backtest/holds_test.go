package backtest

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func decisionsWithRolloutHolds(t *testing.T, holds string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "backtest", "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}
	marker := `"human_wait": "1h",`
	if strings.Count(string(data), marker) != 1 {
		t.Fatalf("example decisions no longer carry exactly one %s", marker)
	}
	path := filepath.Join(t.TempDir(), "decisions.json")
	edited := strings.Replace(string(data), marker, marker+` "holds": `+holds+`,`, 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResultsCarryDocumentedHoldsAndResumeNoticesAChange(t *testing.T) {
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
	cfg.DecisionsFile = decisionsWithRolloutHolds(t,
		`[{"since": "2026-02-01T09:20:00Z", "until": "2026-02-01T09:40:00Z"}, {"since": "2026-02-01T09:50:00Z", "until": "2026-02-01T10:00:00Z"}]`)

	results := runRecorded(t, cfg)

	want := []Hold{
		{Since: "2026-02-01T09:20:00Z", Until: "2026-02-01T09:40:00Z"},
		{Since: "2026-02-01T09:50:00Z", Until: "2026-02-01T10:00:00Z"},
	}
	if !slices.Equal(results["rollout"].Holds, want) || results["rollout"].HumanWait != "1h" {
		t.Fatalf("rollout holds %+v with wait %q", results["rollout"].Holds, results["rollout"].HumanWait)
	}
	if results["export"].Holds != nil || results["retention"].Holds != nil {
		t.Errorf("decisions without holds gained some: %+v, %+v", results["export"].Holds, results["retention"].Holds)
	}

	cfg.Resume = true
	assessed = 0
	if summary, err := Run(t.Context(), cfg); err != nil || summary.Resumed != 3 || assessed != 0 {
		t.Fatalf("resume with unchanged holds: %+v, %v, %d assessed", summary, err, assessed)
	}
	cfg.DecisionsFile = decisionsWithRolloutHolds(t, `[{"since": "2026-02-01T09:20:00Z", "until": "2026-02-01T09:40:00Z"}]`)
	if _, err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "inputs changed") || assessed != 0 {
		t.Fatalf("resume after a hold changed: %v, %d assessed", err, assessed)
	}
}
