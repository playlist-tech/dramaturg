package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
	"github.com/playlist-tech/dramaturg/internal/record"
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
	var bookPath, casePath, runner, outPath, workDir, recordPath, runnerLabel string
	var timeout time.Duration
	var passEnv nameList
	var recipient string
	bindFlag(fs, &recipient)
	fs.StringVar(&bookPath, "playbook", "", "shared playbook file")
	fs.StringVar(&casePath, "case", "", "path to case JSON file")
	fs.StringVar(&runner, "runner", "", "command that reads the prompt and returns advice")
	fs.StringVar(&outPath, "out", "", "path to write the advice to")
	fs.StringVar(&workDir, "work-dir", "", "existing directory for exchanging the case and advice as files")
	fs.StringVar(&recordPath, "record", "", "file to append the run record to")
	fs.StringVar(&runnerLabel, "runner-label", "", "name for the runner in run records")
	fs.DurationVar(&timeout, "timeout", defaultAssessTimeout, "how long the runner may take")
	fs.Var(&passEnv, "runner-env", "name of an environment variable to pass to the runner")

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || casePath == "" || runner == "" || timeout <= 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	if recipient != "" && outPath != "" {
		if err := checkDestination(outPath, recordPath, workDir); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	book, err := loadPlaybook(bookPath, recordPath, outPath, workDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	started := time.Now()
	run := record.Run{
		RunID:          record.NewRunID(),
		StartedAt:      started.UTC().Format(time.RFC3339Nano),
		Command:        "assess",
		RunnerLabel:    runnerLabel,
		ContractDigest: assess.ContractDigest(),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code := assessCase(ctx, assess.Request{
		Runner:  runner,
		Timeout: timeout,
		PassEnv: passEnv,
		WorkDir: workDir,
		Stderr:  stderr,
	}, book, casePath, outPath, recipient, &run, stdout, stderr)
	run.DurationMS = time.Since(started).Milliseconds()
	if recipient != "" && sameRecordFile(outPath, recordPath) {
		fmt.Fprintln(stderr, "dramaturg: run record skipped because it would overwrite the attachment")
		return code
	}
	appendRecord(recordPath, run, stderr)
	return code
}

func assessCase(ctx context.Context, req assess.Request, book playbook.Book, casePath, outPath, recipient string, run *record.Run, stdout, stderr io.Writer) int {
	original, err := format.ReadCaseFile(casePath)
	if err == nil && recipient != "" {
		err = attachment.CheckStart(original, recipient, run.StartedAt)
	}
	if err == nil {
		req.Case, err = book.Apply(original, playbook.Live)
	}
	if err != nil {
		run.Outcome = record.OutcomeInvalidCase
		fmt.Fprintln(stderr, err)
		return 1
	}
	result, err := invokeAssessment(ctx, req, run)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	run.Outcome = record.OutcomeOutputFailed
	if recipient != "" {
		result.JSON, err = attachment.Encode(original, req.Case, result.Advice, recipient, run.RunID, time.Now())
	}
	if err == nil {
		switch {
		case outPath == "":
			_, err = stdout.Write(result.JSON)
		case recipient != "":
			err = writeAttachment(outPath, result.JSON)
		default:
			err = os.WriteFile(outPath, result.JSON, 0o600)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	run.Outcome = record.OutcomeAdvice
	return 0
}

func invokeAssessment(ctx context.Context, req assess.Request, run *record.Run) (assess.Result, error) {
	parsedCase := req.Case
	run.CaseID = parsedCase.ID
	run.CaseRevision = parsedCase.Revision
	run.Scope = parsedCase.Scope
	run.DecisionKind = parsedCase.DecisionKind
	run.CaseSchemaVersion = parsedCase.SchemaVersion
	run.PlaybookIDs, run.PlaybookDigest = playbook.Identity(parsedCase.Playbook)

	result, err := assess.Run(ctx, req)
	run.RunnerInvoked = result.RunnerInvoked
	run.RunnerExitStatus = result.ExitStatus
	if result.Usage != nil {
		run.InputTokens = result.Usage.InputTokens
		run.OutputTokens = result.Usage.OutputTokens
		run.CostUSD = result.Usage.CostUSD
	}
	if err != nil {
		run.Outcome = assessOutcome(err)
		return result, err
	}
	run.Outcome = record.OutcomeAdvice
	run.AdviceValid = true
	run.AdviceID = result.Advice.ID
	run.AdviceSchemaVersion = result.Advice.SchemaVersion
	run.Verdict = result.Advice.Verdict
	run.Confidence = result.Advice.Confidence

	return result, nil
}

func assessOutcome(err error) string {
	switch {
	case errors.Is(err, assess.ErrTimeout):
		return record.OutcomeTimeout
	case errors.Is(err, assess.ErrRunnerFailed):
		return record.OutcomeRunnerFailed
	case errors.Is(err, assess.ErrNoAdvice):
		return record.OutcomeNoAdvice
	case errors.Is(err, assess.ErrInvalidAdvice):
		return record.OutcomeInvalidAdvice
	default:
		return record.OutcomeError
	}
}

func appendRecord(flagPath string, run record.Run, stderr io.Writer) {
	path, enabled, err := record.Location(flagPath, os.LookupEnv)
	if err == nil && enabled {
		err = record.Append(path, run)
	}
	if err != nil {
		fmt.Fprintf(stderr, "dramaturg: run record not written: %v\n", err)
	}
}
