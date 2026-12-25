package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const defaultAssessTimeout = 5 * time.Minute

type nameList []string

func (l *nameList) String() string { return fmt.Sprint(*l) }

func (l *nameList) Set(value string) error {
	*l = append(*l, value)
	return nil
}

func runAssess(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("assess", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var casePath, runner, outPath, workDir string
	var timeout time.Duration
	var passEnv nameList
	fs.StringVar(&casePath, "case", "", "path to case JSON file")
	fs.StringVar(&runner, "runner", "", "command that reads the prompt and returns advice")
	fs.StringVar(&outPath, "out", "", "path to write the advice to")
	fs.StringVar(&workDir, "work-dir", "", "existing directory for exchanging the case and advice as files")
	fs.DurationVar(&timeout, "timeout", defaultAssessTimeout, "how long the runner may take")
	fs.Var(&passEnv, "runner-env", "name of an environment variable to pass to the runner")

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || casePath == "" || runner == "" || timeout <= 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	parsedCase, err := format.ReadCaseFile(casePath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := assess.Run(ctx, assess.Request{
		Case:    parsedCase,
		Runner:  runner,
		Timeout: timeout,
		PassEnv: passEnv,
		WorkDir: workDir,
		Stderr:  stderr,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}

	if outPath != "" {
		if err := os.WriteFile(outPath, result.JSON, 0o600); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if _, err := stdout.Write(result.JSON); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
