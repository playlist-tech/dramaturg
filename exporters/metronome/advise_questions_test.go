package metronome_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
)

func writeQuestioningAdvisorRunner(t *testing.T) string {
	t.Helper()
	scriptPath := filepath.Join(t.TempDir(), "questioning-runner.sh")
	script := `#!/bin/sh
set -eu
input="$(cat)"
case_block="$(printf '%s\n' "$input" | awk '/^## Case$/{flag=1; next} flag{print}')"
case_id="$(printf '%s\n' "$case_block" | sed -n 's/.*"id": *"\([^"]*\)".*/\1/p' | head -n 1)"
case_rev="$(printf '%s\n' "$case_block" | sed -n 's/.*"revision": *"\([^"]*\)".*/\1/p' | head -n 1)"

case "$case_id" in
  plan-I4)
    cat <<EOF
{"schema_version":"v1","case_id":"$case_id","case_revision":"$case_rev","verdict":"recommend","recommended_option":"approve","reason":"Single slice covers the item.","confidence":"high","missing_facts":["release date of the export consumer"],"owner_questions":[{"owner":"data-platform","question":"Does the nightly export keep running while the slice ships?","blocker_key":"export-cutover"}]}
EOF
    ;;
  ask-F5)
    cat <<EOF
{"schema_version":"v1","case_id":"$case_id","case_revision":"$case_rev","verdict":"recommend","recommended_answer":"postgres","reason":"Nightly export needs transactional writes.","confidence":"medium","missing_facts":["expected write volume"]}
EOF
    ;;
  *)
    cat <<EOF
{"schema_version":"v1","case_id":"$case_id","case_revision":"$case_rev","verdict":"abstain","reason":"The criteria are cut short.","confidence":"low","missing_facts":["expected row count"],"owner_questions":[{"owner":"analytics","question":"How many rows does the nightly export hold today?"}]}
EOF
    ;;
esac
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return scriptPath
}

func adviseGoldenBatchWithLimits(t *testing.T, limits map[string]any) map[string]metronome.AdvisorReply {
	t.Helper()
	var batch map[string]any
	if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
		t.Fatal(err)
	}
	stated := batch["limits"].(map[string]any)
	for name, value := range limits {
		stated[name] = value
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	err = metronome.AdviseBatch(context.Background(), bytes.NewReader(raw), &stdout, metronome.AdviseConfig{
		Runner:     writeQuestioningAdvisorRunner(t),
		Jobs:       3,
		Timeout:    15 * time.Second,
		RecordPath: filepath.Join(t.TempDir(), "runs.jsonl"),
		Stderr:     &stderr,
		Now:        func() time.Time { return ts("2026-11-26T09:01:00Z") },
	})
	if err != nil {
		t.Fatalf("AdviseBatch failed: %v (stderr=%s)", err, stderr.String())
	}
	var reply struct {
		Recommendations []metronome.AdvisorReply `json:"recommendations"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &reply); err != nil {
		t.Fatalf("unmarshal reply: %v\n%s", err, stdout.Bytes())
	}
	byFlag := map[string]metronome.AdvisorReply{}
	for _, rec := range reply.Recommendations {
		byFlag[rec.FlagID] = rec
	}
	return byFlag
}

func TestMissingFactsAndOwnerQuestionsReachTheOwnerWhenTheBatchStatesQuestionLimits(t *testing.T) {
	byFlag := adviseGoldenBatchWithLimits(t, map[string]any{
		"max_questions": 10, "max_question_runes": 1000, "max_question_key_runes": 200,
	})

	plan := byFlag["F9"]
	if plan.Choice != "approve" || len(plan.MissingFacts) != 1 || plan.MissingFacts[0] != "release date of the export consumer" {
		t.Errorf("plan approval: choice %q, missing facts %v", plan.Choice, plan.MissingFacts)
	}
	if strings.Contains(plan.Reason, "Noted gaps") {
		t.Errorf("missing facts repeated in the reason: %q", plan.Reason)
	}
	wantQuestion := metronome.AdvisorQuestion{Owner: "data-platform", Question: "Does the nightly export keep running while the slice ships?", Blocker: "export-cutover"}
	if len(plan.Questions) != 1 || plan.Questions[0] != wantQuestion {
		t.Errorf("plan approval questions = %+v, want %+v", plan.Questions, wantQuestion)
	}

	answer := byFlag["F5"]
	if answer.Answer != "postgres" || len(answer.MissingFacts) != 1 || len(answer.Questions) != 0 {
		t.Errorf("free-text answer: %+v", answer)
	}

	abstention := byFlag["F8"]
	if !abstention.Abstain || len(abstention.MissingFacts) != 1 {
		t.Errorf("abstention: %+v", abstention)
	}
	if len(abstention.Questions) != 1 || abstention.Questions[0].Owner != "analytics" || abstention.Questions[0].Blocker != "" {
		t.Errorf("abstention questions = %+v", abstention.Questions)
	}
}

func TestABatchWithoutQuestionLimitsGetsTheReplyAnOlderHostAccepts(t *testing.T) {
	for name, limits := range map[string]map[string]any{
		"none stated":     {},
		"count only":      {"max_questions": 10},
		"no key limit":    {"max_questions": 10, "max_question_runes": 1000},
		"zero questions":  {"max_questions": 0, "max_question_runes": 1000, "max_question_key_runes": 200},
		"no text allowed": {"max_questions": 10, "max_question_runes": 0, "max_question_key_runes": 200},
	} {
		t.Run(name, func(t *testing.T) {
			byFlag := adviseGoldenBatchWithLimits(t, limits)

			for flag, rec := range byFlag {
				if len(rec.Questions) != 0 {
					t.Errorf("%s carries questions: %+v", flag, rec.Questions)
				}
				if !rec.Abstain && len(rec.MissingFacts) != 0 {
					t.Errorf("%s carries missing facts on a recommendation: %v", flag, rec.MissingFacts)
				}
			}
			if plan := byFlag["F9"]; !strings.Contains(plan.Reason, "Noted gaps: release date of the export consumer") {
				t.Errorf("plan approval reason lost its noted gap: %q", plan.Reason)
			}
			if abstention := byFlag["F8"]; len(abstention.MissingFacts) != 1 {
				t.Errorf("abstention lost its missing facts: %+v", abstention)
			}
		})
	}
}
