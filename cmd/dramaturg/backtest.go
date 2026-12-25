package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func runBacktest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backtest", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var cfg backtest.Config
	var runner, recordPath, label string
	var timeout time.Duration
	var passEnv nameList
	fs.StringVar(&cfg.CasesDir, "cases", "", "directory of *.case.json snapshots")
	fs.StringVar(&cfg.DecisionsFile, "decisions", "", "held-out decisions")
	fs.StringVar(&cfg.OutDir, "out", "", "private result directory")
	fs.BoolVar(&cfg.Resume, "resume", false, "reuse completed results and retry failures")
	fs.StringVar(&runner, "runner", "", "command that returns advice for each case")
	fs.StringVar(&recordPath, "record", "", "file for run records")
	fs.StringVar(&label, "runner-label", "", "name for the runner in run records")
	fs.DurationVar(&timeout, "timeout", defaultAssessTimeout, "time limit per runner call")
	fs.Var(&passEnv, "runner-env", "name of an environment variable to pass to the runner")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || cfg.CasesDir == "" || cfg.DecisionsFile == "" || cfg.OutDir == "" || strings.TrimSpace(runner) == "" || timeout <= 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	cfg.RecordFile, _, _ = record.Location(recordPath, os.LookupEnv)
	contract, _ := json.Marshal([]any{assess.ContractDigest(), runner, label, passEnv, timeout})
	cfg.Contract = record.Digest(contract)
	cfg.Invoke = func(ctx context.Context, c format.Case, judge bool) (format.Advice, record.Run) {
		started := time.Now()
		run := record.Run{
			RunID: record.NewRunID(), StartedAt: started.UTC().Format(time.RFC3339Nano),
			Command: "backtest", RunnerLabel: label, ContractDigest: assess.ContractDigest(),
		}
		if judge {
			run.ContractDigest = record.Digest([]byte(run.ContractDigest + c.Question))
		}
		dir, err := os.MkdirTemp("", "dramaturg-call-*")
		if err != nil {
			run.Outcome = record.OutcomeError
			appendRecord(recordPath, run, stderr)
			return format.Advice{}, run
		}
		defer os.RemoveAll(dir)
		res, _ := invokeAssessment(ctx, assess.Request{
			Case: c, Runner: runner, Timeout: timeout, PassEnv: passEnv,
			WorkDir: dir, Dir: dir, Stderr: io.Discard,
		}, &run)
		run.DurationMS = time.Since(started).Milliseconds()
		appendRecord(recordPath, run, stderr)
		return res.Advice, run
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	summary, err := backtest.Run(ctx, cfg)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if _, err := fmt.Fprintf(stdout, "%d written, %d resumed, %d failed\n", summary.Completed, summary.Resumed, summary.Failed); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if summary.Failed > 0 {
		return 1
	}
	return 0
}
