package main

import (
	"encoding/json"

	"github.com/playlist-tech/dramaturg/internal/assess"
)

var claudeClient = agentClient{
	call: func(_, model, prompt string) agentCall {
		return agentCall{
			args: []string{"--print", "--model", model, "--output-format", "json",
				"--tools", "", "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence"},
			stdin: prompt,
		}
	},
	reply: func(_ string, stdout []byte) (string, assess.Usage, error) {
		var reply struct {
			Result   string
			IsError  bool `json:"is_error"`
			Metering struct {
				assess.Usage
				CacheRead  *int64 `json:"cache_read_input_tokens"`
				CacheWrite *int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
			Cost *float64 `json:"total_cost_usd"`
		}
		if json.Unmarshal(stdout, &reply) != nil {
			return "", assess.Usage{}, errInvalidAgentReply
		}
		usage := reply.Metering.Usage
		usage.InputTokens = inputTotal(usage.InputTokens, reply.Metering.CacheRead, reply.Metering.CacheWrite)
		if reply.Cost != nil {
			usage.CostUSD = reply.Cost
		}
		if reply.IsError {
			return "", usage, errAgentFailed
		}
		return reply.Result, usage, nil
	},
}
