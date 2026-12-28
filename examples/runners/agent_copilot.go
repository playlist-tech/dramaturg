package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/internal/assess"
)

const (
	copilotHomeName  = "home"
	copilotUsageName = "usage.json"
)

var copilotClient = agentClient{
	call: func(dir, model, prompt string) agentCall {
		return agentCall{
			stdin: prompt,
			env:   []string{"COPILOT_HOME=" + filepath.Join(dir, copilotHomeName)},
			args: []string{
				"--model", model, "--output-format", "json", "--stream", "off",
				"--available-tools", "", "--disable-builtin-mcps", "--no-custom-instructions",
				"--no-ask-user", "--no-auto-update", "--sync-session=off",
				"--usage-output-file", filepath.Join(dir, copilotUsageName),
			},
		}
	},
	reply: copilotReply,
}

type copilotEvent struct {
	Type     string
	ExitCode *int `json:"exitCode"`
	Data     struct {
		Content      *string
		Phase        string
		ToolRequests []json.RawMessage `json:"toolRequests"`
	}
}

func copilotReply(dir string, data []byte) (string, assess.Usage, error) {
	usage := copilotUsage(dir)
	var answer *string
	var finished bool
	for line := range bytes.Lines(data) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var event copilotEvent
		if finished || !utf8.Valid(line) || json.Unmarshal(line, &event) != nil {
			return "", usage, errInvalidAgentReply
		}
		switch {
		case event.Type == "" || strings.HasPrefix(event.Type, "tool."):
			return "", usage, errInvalidAgentReply
		case event.Type == "error" || strings.HasSuffix(event.Type, ".error"):
			return "", usage, errAgentFailed
		case event.Type == "assistant.message":
			if len(event.Data.ToolRequests) > 0 {
				return "", usage, errInvalidAgentReply
			}
			if event.Data.Phase != "final_answer" {
				continue
			}
			if answer != nil || event.Data.Content == nil {
				return "", usage, errInvalidAgentReply
			}
			answer = event.Data.Content
		case event.Type == "result":
			if event.ExitCode == nil {
				return "", usage, errInvalidAgentReply
			}
			if *event.ExitCode != 0 {
				return "", usage, errAgentFailed
			}
			finished = true
		}
	}
	if !finished || answer == nil {
		return "", usage, errInvalidAgentReply
	}
	return *answer, usage, nil
}

func copilotUsage(dir string) assess.Usage {
	var usage assess.Usage
	f, err := os.Open(filepath.Join(dir, copilotUsageName))
	if err != nil {
		return usage
	}
	defer f.Close()
	data, err := bounded(f)
	if err != nil {
		return usage
	}
	var reported struct {
		TokenDetails struct {
			Input      *copilotCount
			CacheRead  *copilotCount `json:"cache_read"`
			CacheWrite *copilotCount `json:"cache_write"`
			Output     *copilotCount
		} `json:"tokenDetails"`
	}
	if json.Unmarshal(data, &reported) != nil {
		return usage
	}
	details := reported.TokenDetails
	usage.InputTokens = inputTotal(details.Input.count(), details.CacheRead.count(), details.CacheWrite.count())
	if output := details.Output.count(); output != nil && *output >= 0 {
		usage.OutputTokens = output
	}
	return usage
}

type copilotCount struct {
	TokenCount *int64 `json:"tokenCount"`
}

func (c *copilotCount) count() *int64 {
	if c == nil {
		return nil
	}
	return c.TokenCount
}
