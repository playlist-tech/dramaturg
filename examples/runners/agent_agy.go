package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/internal/assess"
)

const agySettings = `{"agentMode":"","toolPermission":"strict","allowNonWorkspaceAccess":false,"enableTerminalSandbox":true,"disableSlashCommands":true,"sharedServer":"off","historySize":0,"permissions":{"deny":["command(*)","read_file(*)","write_file(*)","read_url(*)","execute_url(*)","mcp(*)"]}}`

var agyClient = agentClient{
	call: func(_, model, prompt string) agentCall {
		line, _ := json.Marshal(agyStreamInput{
			Event:   "user",
			Message: agyUserContent{Content: prompt},
		})
		return agentCall{
			args: []string{
				"--no-server",
				"--model", model,
				"--input-format", "stream-json",
				"--output-format", "stream-json",
				"--disable-slash-commands",
				"--sandbox",
				"--settings", agySettings,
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
	Response string    `json:"response"`
	Error    string    `json:"error"`
	NumTurns int       `json:"num_turns"`
	Usage    *agyUsage `json:"usage"`
}

type agyUsage struct {
	InputTokens  *int64 `json:"input_tokens"`
	OutputTokens *int64 `json:"output_tokens"`
	CacheRead    *int64 `json:"cache_read_tokens"`
}

func agyReply(_ string, data []byte) (string, assess.Usage, error) {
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
			if !sawInit || ev.Result.NumTurns != 1 {
				return "", assess.Usage{}, errInvalidAgentReply
			}
			if turnFailed || strings.TrimSpace(ev.Result.Response) == "" {
				turnFailed = true
				continue
			}
			answer = ev.Result.Response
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
