package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/format"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("choose chat, agent or local")
	}
	mode := args[0]
	var settings []string
	switch mode {
	case "chat":
		settings = []string{"endpoint", "model", "key variable name"}
	case "local":
		settings = []string{"endpoint", "model"}
	case "agent":
		settings = []string{"client", "executable", "model"}
	default:
		return errors.New("choose chat, agent or local")
	}
	for i, name := range settings {
		if len(args) <= i+1 || strings.TrimSpace(args[i+1]) == "" {
			return fmt.Errorf("%s requires %s", mode, name)
		}
	}
	if len(args) != len(settings)+1 {
		return errors.New("unexpected arguments")
	}
	prompt, err := readPrompt()
	if err != nil {
		return err
	}
	var answer string
	var usage assess.Usage
	switch mode {
	case "agent":
		answer, usage, err = agent(args[1], args[2], args[3], prompt)
	case "chat":
		answer, usage, err = chat(args[1], args[2], args[3], prompt)
	case "local":
		answer, usage, err = local(args[1], args[2], prompt)
	}
	writeUsage(usage)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, answer)
	return err
}

func readPrompt() (string, error) {
	if path := os.Getenv(assess.CaseFileVariable); path != "" {
		c, err := format.ReadCaseFile(path)
		if err != nil {
			return "", errors.New("invalid DRAMATURG_CASE_FILE")
		}
		data, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return "", errors.New("cannot encode case")
		}
		return string(assess.Prompt(data)), nil
	}
	data, err := bounded(os.Stdin)
	if err != nil || len(data) == 0 {
		return "", errors.New("expected a prompt on stdin")
	}
	return string(data), nil
}

func bounded(r io.Reader) ([]byte, error) {
	const limit = 4 * format.MaxDocumentBytes
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(b) > limit {
		return nil, errors.New("unreadable or oversized data")
	}
	return b, nil
}

func writeUsage(u assess.Usage) {
	path := os.Getenv(assess.UsageFileVariable)
	if path == "" || (u.InputTokens == nil && u.OutputTokens == nil && u.CostUSD == nil) {
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		err = errors.Join(json.NewEncoder(f).Encode(u), f.Close())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not record usage")
	}
}
