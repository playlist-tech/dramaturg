package main

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/format"
)

var codexClient = agentClient{
	call: func(_, model, prompt string) agentCall {
		return agentCall{stdin: prompt, args: []string{
			"exec", "--model", model, "--json", "--ephemeral", "--skip-git-repo-check",
			"--ignore-user-config", "--sandbox", "read-only", "--web-search", "disabled",
			"--no-read-memories", "--no-subagents",
			"--disable", "shell_tool", "--disable", "unified_exec",
			"--disable", "hooks", "--disable", "plugins", "--disable", "apps",
			"--disable", "computer_use", "--disable", "image_generation", "--disable", "view_image",
			"--disable", "multi_agent_v2", "--disable", "sleep_tool", "--disable", "goals",
			"--disable", "skill_mcp_dependency_install", "--strict-config",
			"-c", `approval_policy="never"`, "-c", "mcp_servers={}",
			"-c", "project_doc_max_bytes=0", "-c", "skills.include_instructions=false",
			"-c", "skills.bundled.enabled=false", "-c", "check_for_update_on_startup=false",
			"-c", `developer_instructions="Assess only the supplied case. Use no tools. Return only the requested JSON object. For evidence_ids use only IDs from case.evidence. Never include playbook IDs."`,
			"-",
		}}
	},
	reply: codexReply,
}

type codexEvent struct {
	Type string
	Item struct {
		Type  string
		Phase string
		Text  string
	}
	Usage struct {
		Input  *int64 `json:"input_tokens"`
		Output *int64 `json:"output_tokens"`
	}
}

func codexReply(_ string, data []byte) (string, assess.Usage, error) {
	const (
		expectThread = iota
		expectTurn
		readingTurn
		complete
	)
	var usage assess.Usage
	var answer string
	state := expectThread
	for line := range bytes.Lines(data) {
		var event codexEvent
		if state == complete || !utf8.Valid(line) || json.Unmarshal(line, &event) != nil {
			return "", usage, errInvalidAgentReply
		}
		switch {
		case event.Type == "thread.started" && state == expectThread:
			state = expectTurn
		case event.Type == "turn.started" && state == expectTurn:
			state = readingTurn
		case event.Type == "item.completed" && state == readingTurn && answer == "":
			if event.Item.Type == "reasoning" || (event.Item.Type == "agent_message" && event.Item.Phase == "commentary") {
				continue
			}
			if event.Item.Type != "agent_message" || (event.Item.Phase != "" && event.Item.Phase != "final_answer") || event.Item.Text == "" {
				return "", usage, errInvalidAgentReply
			}
			answer = event.Item.Text
		case event.Type == "turn.completed" && state == readingTurn:
			state = complete
			usage.InputTokens = event.Usage.Input
			usage.OutputTokens = event.Usage.Output
		default:
			return "", usage, errInvalidAgentReply
		}
	}
	if state != complete {
		return "", usage, errInvalidAgentReply
	}
	if _, err := format.ParseAdvice([]byte(answer)); err != nil {
		return "", usage, errAgentFailed
	}
	return answer, usage, nil
}
