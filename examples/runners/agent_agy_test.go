package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const agyInitLine = `{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-helium-low","cwd":"/tmp/empty","tools":["run_command","search_web"],"permission_mode":"strict"}}` + "\n"
const agyUserStepLine = `{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":0,"state":"DONE","step_type":"user_input"}}` + "\n"

func agyResponseStep(state, delta string) string {
	b, _ := json.Marshal(map[string]any{
		"event": "step_update",
		"step_update": map[string]any{
			"conversation_id": "conv-1",
			"step_index":      1,
			"state":           state,
			"step_type":       "agent_response",
			"text_delta":      delta,
		},
	})
	return string(b) + "\n"
}

func agyResultLine(status, response, errMsg string, turns int, usage any) string {
	res := map[string]any{
		"conversation_id":  "conv-1",
		"status":           status,
		"response":         response,
		"duration_seconds": 1.25,
		"num_turns":        turns,
	}
	if errMsg != "" {
		res["error"] = errMsg
	}
	if usage != nil {
		res["usage"] = usage
	}
	b, _ := json.Marshal(map[string]any{"event": "result", "result": res})
	return string(b) + "\n"
}

func TestAgyInvocationInstallsPreToolDenyHookAndSendsPromptOverStdinOnly(t *testing.T) {
	dir := t.TempDir()
	call := agyClient.call(dir, "gemini-helium-low", "private prompt text")
	args := " " + strings.Join(call.args, " ") + " "
	if strings.Contains(args, "private prompt text") {
		t.Fatal("prompt leaked into command-line arguments")
	}
	for _, want := range []string{
		"--no-server",
		"--model gemini-helium-low",
		"--input-format stream-json",
		"--output-format stream-json",
		"--disable-slash-commands",
		"--sandbox",
	} {
		if !strings.Contains(args, " "+want+" ") {
			t.Errorf("missing %q in args %v", want, call.args)
		}
	}
	settingsIdx := slices.Index(call.args, "--settings")
	if settingsIdx < 0 || settingsIdx+1 >= len(call.args) {
		t.Fatalf("missing --settings argument in %v", call.args)
	}
	var settings struct {
		AgentMode               *string  `json:"agentMode"`
		ToolPermission          string   `json:"toolPermission"`
		AllowNonWorkspaceAccess *bool    `json:"allowNonWorkspaceAccess"`
		EnableTerminalSandbox   bool     `json:"enableTerminalSandbox"`
		DisableSlashCommands    bool     `json:"disableSlashCommands"`
		SharedServer            string   `json:"sharedServer"`
		HistorySize             *int     `json:"historySize"`
		TrustedWorkspaces       []string `json:"trustedWorkspaces"`
		Permissions             struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(call.args[settingsIdx+1]), &settings); err != nil {
		t.Fatalf("invalid --settings JSON: %v", err)
	}
	if settings.AgentMode == nil || *settings.AgentMode != "" || settings.ToolPermission != "strict" {
		t.Fatalf("unexpected execution mode settings: %+v", settings)
	}
	if settings.AllowNonWorkspaceAccess == nil || *settings.AllowNonWorkspaceAccess || !settings.EnableTerminalSandbox || !settings.DisableSlashCommands {
		t.Fatalf("unexpected isolation settings: %+v", settings)
	}
	if settings.SharedServer != "off" || settings.HistorySize == nil || *settings.HistorySize != 0 {
		t.Fatalf("unexpected server or history settings: %+v", settings)
	}
	if !slices.Contains(settings.TrustedWorkspaces, dir) {
		t.Fatalf("trustedWorkspaces %v must include %q so PreToolUse hook loads", settings.TrustedWorkspaces, dir)
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" && !slices.Contains(settings.TrustedWorkspaces, resolved) {
		t.Fatalf("trustedWorkspaces %v must include resolved path %q", settings.TrustedWorkspaces, resolved)
	}
	for _, rule := range []string{"command(*)", "read_file(*)", "write_file(*)", "read_url(*)", "execute_url(*)", "mcp(*)"} {
		if !slices.Contains(settings.Permissions.Deny, rule) {
			t.Errorf("missing deny rule %q in %v", rule, settings.Permissions.Deny)
		}
	}

	hookBytes, err := os.ReadFile(filepath.Join(dir, ".agents", "hooks.json"))
	if err != nil {
		t.Fatalf("missing .agents/hooks.json: %v", err)
	}
	var hooksFile map[string]struct {
		PreToolUse []struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"PreToolUse"`
	}
	if err := json.Unmarshal(hookBytes, &hooksFile); err != nil {
		t.Fatalf("invalid hooks.json: %v", err)
	}
	hookSpec, ok := hooksFile["dramaturg-no-tools"]
	if !ok || len(hookSpec.PreToolUse) != 1 || hookSpec.PreToolUse[0].Matcher != "*" || len(hookSpec.PreToolUse[0].Hooks) != 1 {
		t.Fatalf("unexpected hooks.json contents: %s", hookBytes)
	}
	if runtime.GOOS != "windows" {
		out, err := exec.Command("sh", "-c", hookSpec.PreToolUse[0].Hooks[0].Command).Output()
		if err != nil {
			t.Fatalf("hook command failed: %v", err)
		}
		var decision struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal(out, &decision); err != nil || decision.Decision != "deny" || decision.Reason == "" {
			t.Fatalf("unexpected hook output %q (%v)", out, err)
		}
	}

	if !strings.HasSuffix(call.stdin, "\n") || strings.Count(call.stdin, "\n") != 1 {
		t.Fatalf("stdin must be one NDJSON line, got %q", call.stdin)
	}
	var msg struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(call.stdin), &msg); err != nil {
		t.Fatalf("invalid stdin JSON: %v", err)
	}
	if msg.Event != "user" || msg.Message.Content != "private prompt text" {
		t.Fatalf("unexpected stdin envelope: %+v", msg)
	}
}

func TestAgyHookSetupFailureFailsClosed(t *testing.T) {
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	call := agyClient.call(notADir, "gemini-helium-low", "private prompt")
	if call.err == nil || len(call.args) != 0 || call.stdin != "" {
		t.Fatalf("failed hook setup must report call.err without building args or stdin: %+v", call)
	}

	marker := filepath.Join(t.TempDir(), "started")
	script := filepath.Join(t.TempDir(), "client")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	agentClients["broken-setup-test"] = agentClient{
		call:  func(_, _, prompt string) agentCall { return agyClient.call(notADir, "m", prompt) },
		reply: agyReply,
	}
	t.Cleanup(func() { delete(agentClients, "broken-setup-test") })
	if got, _, err := agent("broken-setup-test", script, "m", "private prompt"); !errors.Is(err, errAgentFailed) || got != "" {
		t.Fatalf("expected errAgentFailed before exec, got %q (%v)", got, err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("executable was started after hook setup failed")
	}

	okStream := agyInitLine + agyResultLine("SUCCESS", validAdvice, "", 1, nil)
	if got, _, err := agyReply(notADir, []byte(okStream)); !errors.Is(err, errAgentFailed) || got != "" {
		t.Fatalf("expected missing hooks.json to fail closed, got %q (%v)", got, err)
	}
}

func TestAgyCompletedTurnPassesAnswerThroughIncludingEmptyAndSumsDisjointCachedInput(t *testing.T) {
	stream := agyInitLine +
		agyUserStepLine +
		agyResponseStep("ACTIVE", validAdvice[:20]) +
		agyResponseStep("DONE", validAdvice[20:]+"\n") +
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":2,"state":"DONE","step_type":"checkpoint"}}` + "\n" +
		agyResultLine("SUCCESS", validAdvice+"\n", "", 1, map[string]int{
			"input_tokens":      2,
			"cache_read_tokens": 8,
			"output_tokens":     0,
			"thinking_tokens":   0,
			"total_tokens":      2,
		})

	got, usage, err := agyReply("", []byte(stream))
	if err != nil || strings.TrimSpace(got) != validAdvice {
		t.Fatalf("unexpected reply %q (%v)", got, err)
	}
	if usage.InputTokens == nil || *usage.InputTokens != 10 || usage.OutputTokens == nil || *usage.OutputTokens != 0 || usage.CostUSD != nil {
		t.Fatalf("wrong usage accounting: %+v", usage)
	}

	unmetered := agyInitLine + agyUserStepLine + agyResultLine("SUCCESS", "non-advice text", "", 1, nil)
	got, usage, err = agyReply("", []byte(unmetered))
	if err != nil || got != "non-advice text" || usage.InputTokens != nil || usage.OutputTokens != nil || usage.CostUSD != nil {
		t.Fatalf("expected non-advice text passed through without invented usage, got %q %+v %v", got, usage, err)
	}

	blank := agyInitLine + agyUserStepLine + agyResultLine("SUCCESS", "   \n", "", 1, map[string]int{"input_tokens": 3, "output_tokens": 1})
	got, usage, err = agyReply("", []byte(blank))
	if err != nil || got != "   \n" || usage.InputTokens == nil || *usage.InputTokens != 3 {
		t.Fatalf("expected completed blank response passed through for ErrNoAdvice classification, got %q %+v %v", got, usage, err)
	}

	empty := agyInitLine + agyUserStepLine + agyResultLine("SUCCESS", "", "", 1, map[string]int{"input_tokens": 4, "output_tokens": 0})
	got, usage, err = agyReply("", []byte(empty))
	if err != nil || got != "" || usage.InputTokens == nil || *usage.InputTokens != 4 || usage.OutputTokens == nil || *usage.OutputTokens != 0 {
		t.Fatalf("expected completed empty response passed through with usage preserved, got %q %+v %v", got, usage, err)
	}
}

func TestAgyRefusesMalformedFailedOrToolUsingStreams(t *testing.T) {
	okUsage := map[string]int{"input_tokens": 4, "cache_read_tokens": 6, "output_tokens": 3}
	zeroUsage := map[string]int{"input_tokens": 0, "cache_read_tokens": 0, "output_tokens": 0}
	okResult := agyResultLine("SUCCESS", validAdvice, "", 1, okUsage)
	toolStep := `{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":2,"state":"DONE","step_type":"tool","tool_name":"search_web","tool_info":{"name":"search_web"}}}` + "\n"
	subagentStep := `{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":2,"state":"DONE","step_type":"subagent","tool_name":"invoke_subagent","subagent_info":{"subagents":[]}}}` + "\n"

	for name, tc := range map[string]struct {
		stream    string
		wantErr   error
		wantInput *int64
	}{
		"empty":            {stream: "", wantErr: errInvalidAgentReply},
		"init only":        {stream: agyInitLine, wantErr: errInvalidAgentReply},
		"missing init":     {stream: okResult, wantErr: errInvalidAgentReply},
		"duplicate init":   {stream: agyInitLine + agyInitLine + okResult, wantErr: errInvalidAgentReply},
		"duplicate result": {stream: agyInitLine + okResult + okResult, wantErr: errInvalidAgentReply},
		"trailing line":    {stream: agyInitLine + okResult + "private\n", wantErr: errInvalidAgentReply},
		"malformed line":   {stream: agyInitLine + "private\n" + okResult, wantErr: errInvalidAgentReply},
		"unknown event":    {stream: agyInitLine + `{"event":"other"}` + "\n" + okResult, wantErr: errInvalidAgentReply},
		"zero turns":       {stream: agyInitLine + agyResultLine("SUCCESS", validAdvice, "", 0, okUsage), wantErr: errInvalidAgentReply},
		"two turns":        {stream: agyInitLine + agyResultLine("SUCCESS", validAdvice, "", 2, okUsage), wantErr: errInvalidAgentReply},
		"missing response": {stream: agyInitLine + `{"event":"result","result":{"status":"SUCCESS","num_turns":1}}` + "\n", wantErr: errInvalidAgentReply},
		"null response":    {stream: agyInitLine + `{"event":"result","result":{"status":"SUCCESS","response":null,"num_turns":1}}` + "\n", wantErr: errInvalidAgentReply},
		"startup error":    {stream: agyResultLine("ERROR", "", "private error", 0, zeroUsage), wantErr: errAgentFailed},
		"mid-turn error":   {stream: agyInitLine + agyResultLine("ERROR", validAdvice, "private error", 1, okUsage), wantErr: errAgentFailed, wantInput: int64Ptr(10)},
		"canceled status":  {stream: agyInitLine + agyResultLine("CANCELED", validAdvice, "", 1, okUsage), wantErr: errAgentFailed, wantInput: int64Ptr(10)},
		"tool step":        {stream: agyInitLine + toolStep + okResult, wantErr: errAgentFailed, wantInput: int64Ptr(10)},
		"subagent step":    {stream: agyInitLine + subagentStep + okResult, wantErr: errAgentFailed, wantInput: int64Ptr(10)},
		"unexpected step":  {stream: agyInitLine + `{"event":"step_update","step_update":{"step_type":"finish"}}` + "\n" + okResult, wantErr: errAgentFailed, wantInput: int64Ptr(10)},
	} {
		t.Run(name, func(t *testing.T) {
			got, usage, err := agyReply("", []byte(tc.stream))
			if !errors.Is(err, tc.wantErr) || got != "" || strings.Contains(err.Error(), "private") {
				t.Fatalf("got (%q, %+v, %v), want error %v", got, usage, err, tc.wantErr)
			}
			if tc.wantInput == nil {
				if usage.InputTokens != nil || usage.OutputTokens != nil || usage.CostUSD != nil {
					t.Fatalf("expected no usage, got %+v", usage)
				}
			} else if usage.InputTokens == nil || *usage.InputTokens != *tc.wantInput || usage.CostUSD != nil {
				t.Fatalf("expected input %d and nil cost, got %+v", *tc.wantInput, usage)
			}
		})
	}
}

func TestAgyClientThroughAssess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := format.ReadCaseFile("../fixed-option-plan.case.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(agentClientNames(), "agy") {
		t.Fatalf("agentClientNames() %q missing agy", agentClientNames())
	}

	client := filepath.Join(t.TempDir(), "fake agy")
	script := `#!/bin/sh
set -e
test "$1" = --no-server
test "$2" = --model
model="$3"
test "$4" = --input-format
test "$5" = stream-json
test "$6" = --output-format
test "$7" = stream-json
test "$8" = --disable-slash-commands
test "$9" = --sandbox
test "${10}" = --settings
test -z "$DRAMATURG_USAGE_FILE"
test -z "$DRAMATURG_CASE_FILE"
test -z "$DRAMATURG_ADVICE_FILE"
test -z "$TEST_PRIVATE"
test "$(ls -A)" = ".agents"
test -f ".agents/hooks.json"
grep '"PreToolUse"' ".agents/hooks.json" >/dev/null
grep 'decision.*deny' ".agents/hooks.json" >/dev/null
input="$(cat)"
printf '%s' "$input" | grep '"event":"user"' >/dev/null
printf '%s' "$input" | grep 'case-acme-export-101' >/dev/null

case "$model" in
  slow)
    sleep 30
    ;;
  fail)
    printf '%s\n' '{"event":"result","result":{"conversation_id":"","status":"ERROR","response":"","error":"private error","num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"cache_read_tokens":0}}}'
    exit 1
    ;;
  blank)
    printf '%s\n' '` + strings.TrimSpace(agyInitLine) + `'
    printf '%s\n' '` + strings.TrimSpace(agyResultLine("SUCCESS", "   ", "", 1, map[string]int{"input_tokens": 10, "output_tokens": 0})) + `'
    ;;
  invalid)
    printf '%s\n' '` + strings.TrimSpace(agyInitLine) + `'
    printf '%s\n' '` + strings.TrimSpace(agyResultLine("SUCCESS", `{"unknown":true}`, "", 1, map[string]int{"input_tokens": 10, "output_tokens": 0})) + `'
    ;;
  unmetered)
    printf '%s\n' '` + strings.TrimSpace(agyInitLine) + `'
    printf '%s\n' '` + strings.TrimSpace(agyResultLine("SUCCESS", validAdvice, "", 1, nil)) + `'
    ;;
  *)
    printf '%s\n' '` + strings.TrimSpace(agyInitLine) + `'
    printf '%s\n' '` + strings.TrimSpace(agyResultLine("SUCCESS", validAdvice, "", 1, map[string]int{"input_tokens": 2, "cache_read_tokens": 8, "output_tokens": 0})) + `'
    ;;
esac
`
	if err := os.WriteFile(client, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_PRIVATE", "secret")

	for _, mode := range []string{"metered", "unmetered", "stdin", "blank", "invalid", "fail", "slow"} {
		t.Run(mode, func(t *testing.T) {
			var stderr bytes.Buffer
			req := assess.Request{
				Case:    c,
				Runner:  "'" + exe + "' runner agent agy '" + client + "' " + mode,
				Timeout: 10 * time.Second,
				PassEnv: []string{"TEST_PRIVATE"},
				Stderr:  &stderr,
			}
			if mode != "stdin" {
				req.WorkDir = t.TempDir()
			}
			if mode == "slow" {
				req.Timeout = 500 * time.Millisecond
			}
			res, err := assess.Run(t.Context(), req)
			if strings.Contains(stderr.String(), "private") || strings.Contains(stderr.String(), "secret") {
				t.Fatalf("leaked private output in stderr: %s", &stderr)
			}
			switch mode {
			case "slow":
				if !errors.Is(err, assess.ErrTimeout) {
					t.Fatalf("expected timeout, got %v (%s)", err, &stderr)
				}
				return
			case "fail":
				if !errors.Is(err, assess.ErrRunnerFailed) || len(res.JSON) != 0 {
					t.Fatalf("expected runner failure with no advice, got %v", err)
				}
				if _, statErr := os.Stat(filepath.Join(req.WorkDir, "usage.json")); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatal("startup error invented usage file")
				}
				return
			case "blank":
				if !errors.Is(err, assess.ErrNoAdvice) {
					t.Fatalf("expected ErrNoAdvice, got %v (%s)", err, &stderr)
				}
				return
			case "invalid":
				if !errors.Is(err, assess.ErrInvalidAdvice) {
					t.Fatalf("expected invalid advice, got %v (%s)", err, &stderr)
				}
				return
			}
			if err != nil || res.Advice.RecommendedOption != "approve_with_fixtures" {
				t.Fatalf("unexpected recommendation %v (%s)", err, &stderr)
			}
			if mode == "stdin" {
				return
			}
			if mode == "unmetered" {
				if _, statErr := os.Stat(filepath.Join(req.WorkDir, "usage.json")); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatal("invented usage")
				}
				return
			}
			if res.Usage == nil || res.Usage.InputTokens == nil || *res.Usage.InputTokens != 10 || res.Usage.OutputTokens == nil || *res.Usage.OutputTokens != 0 || res.Usage.CostUSD != nil {
				t.Fatalf("wrong usage figures: %+v", res.Usage)
			}
		})
	}
}

func int64Ptr(v int64) *int64 { return &v }
