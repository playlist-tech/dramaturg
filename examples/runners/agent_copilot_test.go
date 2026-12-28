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

const (
	copilotStart = `{"type":"session.start","data":{"copilotVersion":"example"}}
{"type":"session.tools_updated","data":{"model":"example"}}
{"type":"user.message","data":{"content":"example"}}
`
	copilotDone       = `{"type":"result","exitCode":0,"usage":{"premiumRequests":1}}` + "\n"
	copilotUsageFile  = `{"totalNanoAiu":63133000,"tokenDetails":{"input":{"tokenCount":2},"cache_read":{"tokenCount":3},"cache_write":{"tokenCount":5},"output":{"tokenCount":0}}}`
	copilotToolResult = `{"type":"tool.execution_complete","data":{"content":"private"}}` + "\n"
)

func copilotMessage(phase, text string, toolRequests ...string) string {
	requests := []map[string]string{}
	for _, name := range toolRequests {
		requests = append(requests, map[string]string{"name": name})
	}
	b, _ := json.Marshal(map[string]any{
		"type": "assistant.message",
		"data": map[string]any{"phase": phase, "content": text, "toolRequests": requests},
	})
	return string(b) + "\n"
}

func TestCopilotCompletedRunReturnsTheFinalAnswerAndReportedTokens(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, copilotUsageName), []byte(copilotUsageFile), 0o600); err != nil {
		t.Fatal(err)
	}
	stream := copilotStart + copilotMessage("commentary", "Working on it") + copilotMessage("final_answer", validAdvice) + copilotDone

	got, usage, err := copilotReply(dir, []byte(stream))

	if err != nil || got != validAdvice {
		t.Fatalf("wanted the final answer only, got %q (%v)", got, err)
	}
	if usage.InputTokens == nil || *usage.InputTokens != 10 || usage.OutputTokens == nil || *usage.OutputTokens != 0 {
		t.Fatalf("wrong token figures: %+v", usage)
	}
	if usage.CostUSD != nil {
		t.Fatalf("invented a cost in USD from credits: %+v", usage)
	}
}

func TestCopilotPassesACompletedAnswerThroughUnjudged(t *testing.T) {
	for name, text := range map[string]string{"empty": "", "refusal": "I cannot help with that.", "not advice": `{"verdict":"maybe"}`} {
		t.Run(name, func(t *testing.T) {
			got, _, err := copilotReply(t.TempDir(), []byte(copilotStart+copilotMessage("final_answer", text)+copilotDone))

			if err != nil || got != text {
				t.Fatalf("got %q (%v)", got, err)
			}
		})
	}
}

func TestCopilotReportsNoUsageTheClientDidNotWrite(t *testing.T) {
	for name, file := range map[string]string{"no file": "", "not JSON": "private", "no counts": `{"tokenDetails":{}}`, "negative": `{"tokenDetails":{"input":{"tokenCount":-1},"cache_read":{"tokenCount":5},"output":{"tokenCount":-2}}}`} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if file != "" {
				if err := os.WriteFile(filepath.Join(dir, copilotUsageName), []byte(file), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			_, usage, err := copilotReply(dir, []byte(copilotStart+copilotMessage("final_answer", validAdvice)+copilotDone))

			if err != nil || usage != (assess.Usage{}) {
				t.Fatalf("usage %+v, error %v", usage, err)
			}
		})
	}
}

func TestCopilotRefusesUnusableOutput(t *testing.T) {
	answer := copilotMessage("final_answer", validAdvice)
	for name, stream := range map[string]string{
		"missing result":   copilotStart + answer,
		"missing answer":   copilotStart + copilotDone,
		"commentary only":  copilotStart + copilotMessage("commentary", validAdvice) + copilotDone,
		"answer no text":   copilotStart + `{"type":"assistant.message","data":{"phase":"final_answer","toolRequests":[]}}` + "\n" + copilotDone,
		"second answer":    copilotStart + answer + answer + copilotDone,
		"tool request":     copilotStart + copilotMessage("final_answer", validAdvice, "shell") + copilotDone,
		"tool event":       copilotStart + copilotToolResult + answer + copilotDone,
		"tool then answer": copilotStart + copilotMessage("", "", "glob") + answer + copilotDone,
		"session error":    copilotStart + `{"type":"session.error","data":{"message":"private"}}` + "\n" + answer + copilotDone,
		"untagged event":   copilotStart + "{}\n" + answer + copilotDone,
		"null event":       copilotStart + "null\n" + answer + copilotDone,
		"failed result":    copilotStart + answer + `{"type":"result","exitCode":1}` + "\n",
		"result no status": copilotStart + answer + `{"type":"result"}` + "\n",
		"malformed":        copilotStart + "private\n" + answer + copilotDone,
		"trailing":         copilotStart + answer + copilotDone + `{"type":"assistant.message"}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := copilotReply(t.TempDir(), []byte(stream))

			if err == nil || got != "" || strings.Contains(err.Error(), "private") {
				t.Fatalf("unexpected reply %q (%v)", got, err)
			}
		})
	}
}

func TestCopilotInvocationKeepsThePromptOffTheCommandLine(t *testing.T) {
	dir := t.TempDir()

	call := copilotClient.call(dir, "example model", "private prompt")

	args := " " + strings.Join(call.args, " ") + " "
	if call.stdin != "private prompt" || strings.Contains(args, "private prompt") || strings.Contains(args, " -p ") || strings.Contains(args, " --prompt ") {
		t.Fatal("the prompt must travel over standard input only")
	}
	for _, flag := range []string{
		"--model example model", "--output-format json", "--stream off", "--disable-builtin-mcps",
		"--no-custom-instructions", "--no-ask-user", "--no-auto-update", "--sync-session=off",
		"--usage-output-file " + filepath.Join(dir, copilotUsageName),
	} {
		if !strings.Contains(args, " "+flag+" ") {
			t.Errorf("missing %q", flag)
		}
	}
	at := -1
	for i, arg := range call.args {
		if arg == "--available-tools" {
			at = i
		}
	}
	if at < 0 || at+1 >= len(call.args) || call.args[at+1] != "" {
		t.Error("the tool list must be given and empty")
	}
	if len(call.env) != 1 || call.env[0] != "COPILOT_HOME="+filepath.Join(dir, copilotHomeName) {
		t.Errorf("the client must keep its configuration and sessions in the private directory, got %v", call.env)
	}
}

func TestCopilotClient(t *testing.T) {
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
test "$1" = --model
model=$2
test -z "$DRAMATURG_USAGE_FILE"
test -z "$DRAMATURG_CASE_FILE"
test -z "$TEST_PRIVATE"
test -z "$(ls -A)"
here=$(pwd -P)
test "$(basename "$COPILOT_HOME")" = home
test "$(cd "$(dirname "$COPILOT_HOME")" && pwd -P)" = "$here"
usage=
while [ $# -gt 0 ]; do
    case "$1" in
        --usage-output-file) usage=$2 ;;
        -p|--prompt) exit 9 ;;
    esac
    shift
done
test "$(basename "$usage")" = usage.json
test "$(cd "$(dirname "$usage")" && pwd -P)" = "$here"
grep 'case-acme-export-101' >/dev/null
printf '%s' '` + copilotUsageFile + `' > "$usage"
cat <<'EVENTS'
` + copilotStart + copilotMessage("final_answer", validAdvice) + copilotDone + `EVENTS
case "$model" in
    ok) exit 0 ;;
    fail) echo 'private error' >&2; exit 1 ;;
    slow) sleep 30 ;;
esac
`
	if err := os.WriteFile(client, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_PRIVATE", "secret")
	t.Setenv("COPILOT_HOME", "/somewhere/else")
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
				Case: c, Runner: "'" + exe + "' runner agent copilot '" + client + "' " + tt.model,
				Timeout: timeout, Stderr: &stderr, PassEnv: []string{"TEST_PRIVATE", "COPILOT_HOME"}, WorkDir: t.TempDir(),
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
