package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/assess"
)

func agent(program, model, prompt string) (string, assess.Usage, error) {
	var empty assess.Usage
	dir, err := os.MkdirTemp("", "advice-")
	if err != nil {
		return "", empty, errors.New("cannot create a private directory")
	}
	defer os.RemoveAll(dir)
	cmd := exec.Command(program, "--print", "--model", model, "--output-format", "json",
		"--tools", "", "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = []string{}
	for _, name := range []string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE", "USER", "LOGNAME", "SHELL"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return "", empty, errors.New("cannot start agent executable")
	}
	b, err := bounded(stdout)
	if err != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if err != nil {
		return "", empty, errors.New("agent failed")
	}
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
	if json.Unmarshal(b, &reply) != nil {
		return "", empty, errors.New("invalid agent reply")
	}
	usage := reply.Metering.Usage
	usage.InputTokens = inputTotal(usage.InputTokens, reply.Metering.CacheRead, reply.Metering.CacheWrite)
	if reply.Cost != nil {
		usage.CostUSD = reply.Cost
	}
	if waitErr != nil || reply.IsError {
		return "", usage, errors.New("agent failed")
	}
	return reply.Result, usage, nil
}

func inputTotal(counts ...*int64) *int64 {
	var total int64
	var reported bool
	for _, count := range counts {
		if count == nil {
			continue
		}
		if *count < 0 || *count > math.MaxInt64-total {
			return nil
		}
		total += *count
		reported = true
	}
	if !reported {
		return nil
	}
	return &total
}
