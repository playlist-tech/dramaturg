package record

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadReturnsWhatAppendWrote(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	tokens := int64(1200)
	for _, run := range []Run{
		{RunID: "run-a", Command: "assess", Outcome: OutcomeAdvice, InputTokens: &tokens},
		{RunID: "run-b", Command: "backtest", Outcome: OutcomeTimeout},
	} {
		if err := Append(path, run); err != nil {
			t.Fatal(err)
		}
	}

	runs, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].RunID != "run-a" || *runs[0].InputTokens != 1200 || runs[1].Outcome != OutcomeTimeout {
		t.Errorf("runs %+v", runs)
	}
}

func TestReadSkipsBlankLinesAndNamesTheLineItCannotParse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	if err := os.WriteFile(path, []byte("{\"run_id\":\"run-a\"}\n\n{\"run_id\":\"run-b\"}\nnot json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil || !strings.Contains(err.Error(), "line 4") {
		t.Errorf("error %v, want one naming line 4", err)
	}

	if err := os.WriteFile(path, []byte("{\"run_id\":\"run-a\"}\n\n{\"run_id\":\"run-b\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runs, err := Read(path)
	if err != nil || len(runs) != 2 {
		t.Errorf("runs %+v, error %v", runs, err)
	}
}

func TestReadOfAMissingFileIsAnError(t *testing.T) {
	if _, err := Read(filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Error("a missing file was accepted")
	}
}
