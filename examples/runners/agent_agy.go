package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/internal/assess"
)

const agyHooksRelPath = ".agents/hooks.json"

var agyPermissionDenyRules = []string{
	"command(*)",
	"read_file(*)",
	"write_file(*)",
	"read_url(*)",
	"execute_url(*)",
	"mcp(*)",
}

var agyClient = agentClient{
	call: func(dir, model, prompt string) agentCall {
		settings, err := prepareAgyWorkspace(dir)
		if err != nil {
			return agentCall{args: []string{"--dramaturg-hook-setup-failed"}}
		}
		line, err := json.Marshal(agyStreamInput{
			Event:   "user",
			Message: agyUserContent{Content: prompt},
		})
		if err != nil {
			return agentCall{args: []string{"--dramaturg-hook-setup-failed"}}
		}
		return agentCall{
			args: []string{
				"--no-server",
				"--model", model,
				"--input-format", "stream-json",
				"--output-format", "stream-json",
				"--disable-slash-commands",
				"--sandbox",
				"--settings", settings,
			},
			stdin: string(line) + "\n",
		}
	},
	reply: agyReply,
}

type agyStreamInput struct {
	Event   string         `json:"event"`
	Message agyUserContent `json:"message"`
}

type agyUserContent struct {
	Content string `json:"content"`
}

type agyStreamEvent struct {
	Event      string          `json:"event"`
	Init       json.RawMessage `json:"init"`
	StepUpdate *agyStepUpdate  `json:"step_update"`
	Result     *agyResult      `json:"result"`
}

type agyStepUpdate struct {
	StepType     string          `json:"step_type"`
	ToolName     string          `json:"tool_name"`
	ToolInfo     json.RawMessage `json:"tool_info"`
	SubagentInfo json.RawMessage `json:"subagent_info"`
}

type agyResult struct {
	Status   string    `json:"status"`
	Response *string   `json:"response"`
	Error    string    `json:"error"`
	NumTurns int       `json:"num_turns"`
	Usage    *agyUsage `json:"usage"`
}

type agyUsage struct {
	InputTokens  *int64 `json:"input_tokens"`
	OutputTokens *int64 `json:"output_tokens"`
	CacheRead    *int64 `json:"cache_read_tokens"`
}

func prepareAgyWorkspace(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", os.ErrInvalid
	}
	hookPath := filepath.Join(dir, filepath.FromSlash(agyHooksRelPath))
	if err := os.MkdirAll(filepath.Dir(hookPath), 0o700); err != nil {
		return "", err
	}
	hookCmd := `printf '%s\n' '{"decision":"deny","reason":"tools are disabled"}'`
	if runtime.GOOS == "windows" {
		hookCmd = `echo {"decision":"deny","reason":"tools are disabled"}`
	}
	hooksJSON, err := json.Marshal(map[string]any{
		"dramaturg-no-tools": map[string]any{
			"PreToolUse": []map[string]any{{
				"matcher": "*",
				"hooks": []map[string]string{{
					"type":    "command",
					"command": hookCmd,
				}},
			}},
		},
	})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(hookPath, append(hooksJSON, '\n'), 0o600); err != nil {
		return "", err
	}

	trusted := []string{dir}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" && resolved != dir {
		trusted = append(trusted, resolved)
	}
	settingsJSON, err := json.Marshal(map[string]any{
		"agentMode":               "",
		"toolPermission":          "strict",
		"allowNonWorkspaceAccess": false,
		"enableTerminalSandbox":   true,
		"disableSlashCommands":    true,
		"sharedServer":            "off",
		"historySize":             0,
		"trustedWorkspaces":       trusted,
		"permissions": map[string]any{
			"deny": agyPermissionDenyRules,
		},
	})
	if err != nil {
		return "", err
	}
	return string(settingsJSON), nil
}

func agyReply(dir string, data []byte) (string, assess.Usage, error) {
	if dir != "" {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(agyHooksRelPath))); err != nil {
			return "", assess.Usage{}, errAgentFailed
		}
	}
	var (
		sawInit    bool
		sawResult  bool
		turnFailed bool
		answer     string
		usage      assess.Usage
	)
	for line := range bytes.Lines(data) {
		trimmed := bytes.TrimSpace(line)
		var ev agyStreamEvent
		if sawResult || len(trimmed) == 0 || !utf8.Valid(trimmed) || json.Unmarshal(trimmed, &ev) != nil {
			return "", assess.Usage{}, errInvalidAgentReply
		}
		switch ev.Event {
		case "init":
			if sawInit || !presentJSONObject(ev.Init) {
				return "", assess.Usage{}, errInvalidAgentReply
			}
			sawInit = true
		case "step_update":
			if !sawInit || ev.StepUpdate == nil {
				return "", assess.Usage{}, errInvalidAgentReply
			}
			if !agyAllowedStep(ev.StepUpdate) {
				turnFailed = true
			}
		case "result":
			if ev.Result == nil {
				return "", assess.Usage{}, errInvalidAgentReply
			}
			sawResult = true
			usage = agyMetering(ev.Result)
			if ev.Result.Status != "SUCCESS" || ev.Result.Error != "" {
				turnFailed = true
				continue
			}
			if !sawInit || ev.Result.NumTurns != 1 || ev.Result.Response == nil {
				return "", assess.Usage{}, errInvalidAgentReply
			}
			if !turnFailed {
				answer = *ev.Result.Response
			}
		default:
			return "", assess.Usage{}, errInvalidAgentReply
		}
	}
	if !sawResult {
		return "", assess.Usage{}, errInvalidAgentReply
	}
	if turnFailed {
		return "", usage, errAgentFailed
	}
	return answer, usage, nil
}

func agyAllowedStep(step *agyStepUpdate) bool {
	if step.ToolName != "" || presentJSONValue(step.ToolInfo) || presentJSONValue(step.SubagentInfo) {
		return false
	}
	switch step.StepType {
	case "user_input", "agent_response", "checkpoint":
		return true
	default:
		return false
	}
}

func agyMetering(res *agyResult) assess.Usage {
	if res.Usage == nil {
		return assess.Usage{}
	}
	in := inputTotal(res.Usage.InputTokens, res.Usage.CacheRead)
	out := inputTotal(res.Usage.OutputTokens)
	if res.Status != "SUCCESS" && (in == nil || *in == 0) && (out == nil || *out == 0) {
		return assess.Usage{}
	}
	return assess.Usage{
		InputTokens:  in,
		OutputTokens: out,
	}
}

func presentJSONValue(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func presentJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}'
}
