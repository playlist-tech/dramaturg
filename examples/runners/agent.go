package main

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/assess"
)

type agentCall struct {
	args  []string
	stdin string
	env   []string
	err   error
}

type agentClient struct {
	call  func(dir, model, prompt string) agentCall
	reply func(dir string, stdout []byte) (answer string, usage assess.Usage, err error)
}

var (
	errInvalidAgentReply = errors.New("invalid agent reply")
	errAgentFailed       = errors.New("agent failed")
)

var agentClients = map[string]agentClient{
	"agy":     agyClient,
	"claude":  claudeClient,
	"codex":   codexClient,
	"copilot": copilotClient,
}

func agentClientNames() string {
	names := make([]string, 0, len(agentClients))
	for name := range agentClients {
		names = append(names, name)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

func agent(client, program, model, prompt string) (string, assess.Usage, error) {
	var empty assess.Usage
	profile, known := agentClients[client]
	if !known {
		return "", empty, errors.New("unknown agent client; choose one of " + agentClientNames())
	}
	dir, err := os.MkdirTemp("", "advice-")
	if err != nil {
		return "", empty, errors.New("cannot create a private directory")
	}
	defer os.RemoveAll(dir)
	call := profile.call(dir, model, prompt)
	if call.err != nil {
		return "", empty, errAgentFailed
	}
	cmd := exec.Command(program, call.args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(call.stdin)
	cmd.Env = []string{}
	for _, name := range []string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE", "USER", "LOGNAME", "SHELL"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, call.env...)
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
		return "", empty, errAgentFailed
	}
	answer, usage, err := profile.reply(dir, b)
	if errors.Is(err, errInvalidAgentReply) {
		return "", empty, err
	}
	if waitErr != nil || err != nil {
		return "", usage, errAgentFailed
	}
	return answer, usage, nil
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
