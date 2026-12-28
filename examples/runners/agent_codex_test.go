package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const codexStart = `{"type":"thread.started","thread_id":"example"}
{"type":"turn.started"}
`
const codexDone = `{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":8,"output_tokens":0,"reasoning_output_tokens":0}}` + "\n"

func codexMessage(phase, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type": "item.completed",
		"item": map[string]string{"type": "agent_message", "phase": phase, "text": text},
	})
	return string(b) + "\n"
}

func TestCodexCompletedTurn(t *testing.T) {
	start := codexStart + codexMessage("commentary", "Working on it") + codexMessage("final_answer", validAdvice)
	got, usage, err := codexReply("", []byte(start+codexDone))
	if err != nil || got != validAdvice {
		t.Fatalf("wanted the final advice only, got %q (%v)", got, err)
	}
	if usage.InputTokens == nil || *usage.InputTokens != 10 || usage.OutputTokens == nil || *usage.OutputTokens != 0 || usage.CostUSD != nil {
		t.Fatalf("wrong token or cost accounting: %+v", usage)
	}
	got, usage, err = codexReply("", []byte(start+`{"type":"turn.completed"}`))
	if err != nil || got != validAdvice || usage.InputTokens != nil || usage.OutputTokens != nil || usage.CostUSD != nil {
		t.Fatalf("unmetered turn: %+v (%v)", usage, err)
	}
}

func TestCodexRejectsInvalidEventStreams(t *testing.T) {
	answer := codexMessage("final_answer", validAdvice)
	tool := `{"type":"item.completed","item":{"type":"command_execution"}}` + "\n"
	for name, stream := range map[string]string{
		"missing end":       codexStart + answer,
		"missing start":     answer + codexDone,
		"wrong order":       codexDone + codexStart + answer,
		"second answer":     codexStart + answer + answer + codexDone,
		"second turn":       strings.Repeat(codexStart+answer+codexDone, 2),
		"commentary only":   codexStart + codexMessage("commentary", validAdvice) + codexDone,
		"failed":            codexStart + answer + `{"type":"turn.failed"}` + "\n" + codexDone,
		"error":             codexStart + answer + `{"type":"error","message":"private"}` + "\n" + codexDone,
		"malformed":         codexStart + "private\n" + answer + codexDone,
		"no final message":  codexStart + codexDone,
		"missing text":      codexStart + `{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer"}}` + "\n" + codexDone,
		"explicit refusal":  codexStart + `{"type":"item.completed","item":{"type":"refusal"}}` + "\n" + codexDone,
		"empty then answer": codexStart + codexMessage("final_answer", "") + answer + codexDone,
		"tool":              codexStart + tool + answer + codexDone,
		"trailing":          codexStart + answer + codexDone + "private",
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := codexReply("", []byte(stream))
			if err == nil || got != "" || strings.Contains(err.Error(), "private") {
				t.Fatalf("unexpected reply %q (%v)", got, err)
			}
		})
	}
}

func TestCodexClient(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := format.ReadCaseFile("../fixed-option-plan.case.json")
	if err != nil {
		t.Fatal(err)
	}
	client := filepath.Join(t.TempDir(), "test client")
	script := `#!/bin/sh
set -e
test "$1" = exec
test "$2" = --model
test -z "$DRAMATURG_USAGE_FILE"
test -z "$DRAMATURG_CASE_FILE"
test -z "$TEST_PRIVATE"
test -z "$(ls -A)"
grep 'case-acme-export-101' >/dev/null
cat <<'EVENTS'
` + codexStart + codexMessage("final_answer", validAdvice) + codexDone + `EVENTS
case "$3" in
    ok) exit 0 ;;
    fail) echo 'private error' >&2; exit 1 ;;
    slow) sleep 30 ;;
esac
`
	if err := os.WriteFile(client, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_PRIVATE", "secret")
	for _, tt := range []struct {
		model string
		want  error
	}{{"ok", nil}, {"fail", assess.ErrRunnerFailed}, {"slow", assess.ErrTimeout}} {
		t.Run(tt.model, func(t *testing.T) {
			timeout := 10 * time.Second
			if tt.want == assess.ErrTimeout {
				timeout = 500 * time.Millisecond
			}
			var stderr bytes.Buffer
			res, err := assess.Run(t.Context(), assess.Request{
				Case: c, Runner: "'" + exe + "' runner agent codex '" + client + "' " + tt.model,
				Timeout: timeout, Stderr: &stderr, PassEnv: []string{"TEST_PRIVATE"}, WorkDir: t.TempDir(),
			})
			if !errors.Is(err, tt.want) || strings.Contains(stderr.String(), "private") {
				t.Fatalf("unexpected status %v (%s)", err, &stderr)
			}
			if tt.want != nil {
				if len(res.JSON) != 0 {
					t.Fatal("failed client returned advice")
				}
				return
			}
			if res.Advice.RecommendedOption != "approve_with_fixtures" || res.Usage == nil || res.Usage.InputTokens == nil || *res.Usage.InputTokens != 10 || res.Usage.CostUSD != nil {
				t.Fatalf("unexpected result: %s (%+v)", res.JSON, res.Usage)
			}
		})
	}
}

func TestCodexInvocation(t *testing.T) {
	call := codexClient.call(t.TempDir(), "example model", "private prompt")
	args := " " + strings.Join(call.args, " ") + " "
	if call.stdin != "private prompt" || strings.Contains(args, "private prompt") || !strings.HasSuffix(args, " - ") {
		t.Fatal("prompt must travel over stdin only")
	}
	for _, flag := range []string{
		"exec --model example model", "--json", "--ephemeral", "--skip-git-repo-check",
		"--ignore-user-config", "--sandbox read-only", "--web-search disabled", "--no-read-memories", "--no-subagents",
		`-c approval_policy="never"`, "-c mcp_servers={}", "-c check_for_update_on_startup=false",
		"-c project_doc_max_bytes=0", "-c skills.include_instructions=false", "-c skills.bundled.enabled=false",
	} {
		if !strings.Contains(args, " "+flag+" ") {
			t.Errorf("missing %q", flag)
		}
	}
	for _, feature := range []string{"shell_tool", "unified_exec", "hooks", "plugins", "apps", "computer_use", "image_generation", "view_image", "multi_agent_v2", "skill_mcp_dependency_install", "sleep_tool", "goals"} {
		if !strings.Contains(args, " --disable "+feature+" ") {
			t.Errorf("missing --disable %s", feature)
		}
	}
	if strings.Contains(args, "evidence_ids") || strings.Contains(args, "case.evidence") {
		t.Fatal("evidence reference instructions belong in the shared prompt")
	}
}

func TestCodexAndClaudeLeaveFinalTextToAssess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := format.ReadCaseFile("../fixed-option-plan.case.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		answer string
		want   error
	}{
		{"refusal", "Unable to assess this request.", assess.ErrInvalidAdvice},
		{"invalid", `{"unknown":true}`, assess.ErrInvalidAdvice},
		{"empty", "", assess.ErrNoAdvice},
		{"whitespace", "  \n", assess.ErrNoAdvice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claude, _ := json.Marshal(map[string]any{"result": tc.answer, "usage": map[string]int{"input_tokens": 10}})
			client := filepath.Join(t.TempDir(), "client")
			script := `#!/bin/sh
cat >/dev/null
case "$1" in
    exec)
        cat <<'CODEX'
` + codexStart + codexMessage("final_answer", tc.answer) + codexDone + `CODEX
        ;;
    --print)
        cat <<'CLAUDE'
` + string(claude) + `
CLAUDE
        ;;
    *) exit 1 ;;
esac
`
			if err := os.WriteFile(client, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"claude", "codex"} {
				res, err := assess.Run(t.Context(), assess.Request{
					Case: c, Runner: "'" + exe + "' runner agent " + name + " '" + client + "' test",
					Timeout: 10 * time.Second, WorkDir: t.TempDir(),
				})
				if !errors.Is(err, tc.want) || len(res.JSON) != 0 || res.Usage == nil || res.Usage.InputTokens == nil || *res.Usage.InputTokens != 10 {
					t.Errorf("%s: want %v with reported input tokens and no advice, got %v (%+v)", name, tc.want, err, res.Usage)
				}
			}
		})
	}
}
