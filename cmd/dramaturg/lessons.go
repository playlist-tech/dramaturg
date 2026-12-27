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
	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/lessons"
	"github.com/playlist-tech/dramaturg/internal/record"
	"github.com/playlist-tech/dramaturg/internal/report"
)

type lessonRunner struct {
	command, label, recordPath string
	timeout                    time.Duration
	passEnv                    nameList
}

func runLessons(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lessons", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var resultsDir, decisionsPath, reasonsPath, outPath string
	var minCases int
	var runner lessonRunner
	fs.StringVar(&reasonsPath, "reasons", "", "stated reasons for the decisions, used when drafting")
	fs.StringVar(&runner.command, "runner", "", "command that drafts the preference text of each proposal")
	fs.StringVar(&runner.label, "runner-label", "", "name for the runner in run records")
	fs.StringVar(&runner.recordPath, "record", "", "file to append run records to")
	fs.DurationVar(&runner.timeout, "timeout", defaultAssessTimeout, "how long the runner may take for one proposal")
	fs.Var(&runner.passEnv, "runner-env", "name of an environment variable to pass to the runner")
	fs.StringVar(&resultsDir, "results", "", "directory of backtest result files")
	fs.StringVar(&decisionsPath, "decisions", "", "decisions file the results were scored against")
	fs.StringVar(&outPath, "out", "", "path to write the proposals to")
	fs.IntVar(&minCases, "min-cases", 1, "fewest supporting cases a proposal needs")

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || resultsDir == "" || decisionsPath == "" || minCases < 1 || runner.timeout <= 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	runnerOnly := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "reasons", "runner-label", "record", "timeout", "runner-env":
			runnerOnly = true
		}
	})
	if runner.command == "" && runnerOnly {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	if outPath != "" {
		if _, err := os.Lstat(outPath); err == nil {
			fmt.Fprintf(stderr, "%s already exists; lessons never replaces a file\n", outPath)
			return 1
		}
	}

	results, err := report.ReadResults(resultsDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	source, err := os.Open(decisionsPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	set, err := decisions.Read(source)
	source.Close()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	file, err := lessons.Build(results, set, minCases)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if runner.command != "" {
		if err := draftLessons(&file, results, set, reasonsPath, runner, stderr); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	document, err := lessons.Marshal(file)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if outPath != "" {
		if err := writeNew(outPath, document); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if _, err := stdout.Write(document); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func draftLessons(file *lessons.File, results []backtest.Result, set decisions.Set, reasonsPath string, runner lessonRunner, stderr io.Writer) error {
	var reasons lessons.Reasons
	if reasonsPath != "" {
		data, err := format.ReadBoundedFile(reasonsPath)
		if err == nil {
			reasons, err = lessons.ParseReasons(data)
		}
		if err != nil {
			return err
		}
	}
	sources := lessons.NewSources(results, set, reasons)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for i := range file.Proposals {
		p := &file.Proposals[i]
		draftCase, stated, err := sources.DraftCase(*p)
		if err != nil {
			return err
		}
		dir, err := os.MkdirTemp("", "dramaturg-lesson-*")
		if err != nil {
			return err
		}
		started := time.Now()
		run := record.Run{
			RunID: record.NewRunID(), StartedAt: started.UTC().Format(time.RFC3339Nano), Command: "lessons",
			RunnerLabel: runner.label, ContractDigest: assess.ContractDigest(),
		}
		result, err := invokeAssessment(ctx, assess.Request{
			Case: draftCase, Runner: runner.command, Timeout: runner.timeout, PassEnv: runner.passEnv,
			WorkDir: dir, Dir: dir, Stderr: stderr,
		}, &run)
		run.DurationMS = time.Since(started).Milliseconds()
		os.RemoveAll(dir)
		appendRecord(runner.recordPath, run, stderr)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			fmt.Fprintf(stderr, "dramaturg: proposal %s not drafted: %v\n", p.ID, err)
			p.DraftFailed(run.Outcome, run.RunID, stated)
			continue
		}
		p.Drafted(result.Advice, run.RunID, stated)
	}
	return nil
}

func writeNew(path string, document []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(document); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
