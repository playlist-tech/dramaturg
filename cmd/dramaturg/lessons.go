package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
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

func runLessons(args []string, stdout, stderr io.Writer) (code int) {
	flags := flag.NewFlagSet("lessons", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var resultsDir, decisionsPath, reasonsPath, outPath string
	var minCases int
	var runner lessonRunner
	flags.StringVar(&reasonsPath, "reasons", "", "stated reasons for the decisions, used when drafting")
	flags.StringVar(&runner.command, "runner", "", "command that drafts the preference text of each proposal")
	flags.StringVar(&runner.label, "runner-label", "", "name for the runner in run records")
	flags.StringVar(&runner.recordPath, "record", "", "file to append run records to")
	flags.DurationVar(&runner.timeout, "timeout", defaultAssessTimeout, "how long the runner may take for one proposal")
	flags.Var(&runner.passEnv, "runner-env", "name of an environment variable to pass to the runner")
	flags.StringVar(&resultsDir, "results", "", "directory of backtest result files")
	flags.StringVar(&decisionsPath, "decisions", "", "decisions file the results were scored against")
	flags.StringVar(&outPath, "out", "", "path to write the proposals to")
	flags.IntVar(&minCases, "min-cases", 1, "fewest supporting cases a proposal needs")

	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || resultsDir == "" || decisionsPath == "" || minCases < 1 || runner.timeout <= 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	runnerOnly := false
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "reasons", "runner-label", "record", "timeout", "runner-env":
			runnerOnly = true
		}
	})
	if runner.command == "" && runnerOnly {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	var reserved *os.File
	if outPath != "" {
		created, err := os.OpenFile(outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			fmt.Fprintf(stderr, "%s already exists; lessons never replaces a file\n", outPath)
			return 1
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		reserved = created
		written := false
		defer func() {
			reserved.Close()
			if !written {
				os.Remove(outPath)
			}
		}()
		defer func() { written = code == 0 }()
	}
	if runner.command != "" {
		if err := keepRecordsApart(runner.recordPath, resultsDir, decisionsPath, reasonsPath, outPath); err != nil {
			fmt.Fprintln(stderr, err)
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
	var target io.Writer = stdout
	if reserved != nil {
		target = reserved
	}
	if _, err := target.Write(document); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func keepRecordsApart(recordPath, resultsDir, decisionsPath, reasonsPath, outPath string) error {
	log, enabled, err := record.Location(recordPath, os.LookupEnv)
	if err != nil || !enabled {
		return nil
	}
	conflict := errors.New("run records must be kept apart from the results, the decisions, the reasons and the output")
	inputs := []string{decisionsPath, reasonsPath, outPath}
	entries, err := os.ReadDir(resultsDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		inputs = append(inputs, filepath.Join(resultsDir, entry.Name()))
	}
	for _, input := range inputs {
		if sameRecordFile(input, recordPath) {
			return conflict
		}
	}
	results, err := os.Stat(resultsDir)
	if err != nil {
		return err
	}
	if parent, err := os.Stat(filepath.Dir(log)); err == nil && os.SameFile(parent, results) {
		return conflict
	}
	return nil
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
	draftCases := make([]format.Case, len(file.Proposals))
	statedReasons := make([]int, len(file.Proposals))
	for i, p := range file.Proposals {
		var err error
		if draftCases[i], statedReasons[i], err = sources.DraftCase(p); err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for i := range file.Proposals {
		p := &file.Proposals[i]
		draftCase, stated := draftCases[i], statedReasons[i]
		if !sources.Bound(*p) {
			fmt.Fprintf(stderr, "dramaturg: proposal %s not drafted: its results carry no decision_digest; run the matching backtest again with --resume to add it\n", p.ID)
			p.DraftFailed(lessons.FailureNotBound, "", stated)
			continue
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
