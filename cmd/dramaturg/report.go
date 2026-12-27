package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/record"
	"github.com/playlist-tech/dramaturg/internal/report"
)

const (
	formatMarkdown = "markdown"
	formatJSON     = "json"
)

func runReport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var resultsDir, recordsPath, outPath, outputFormat, openPath string
	var minCases int
	fs.StringVar(&resultsDir, "results", "", "directory of backtest result files")
	fs.StringVar(&recordsPath, "records", "", "run record file to take usage figures from")
	fs.StringVar(&outPath, "out", "", "path to write the report to")
	fs.StringVar(&openPath, "open", "", "snapshot of open questions to count beside the results")
	var responses, outcomes string
	file := func(target *string) func(string) error {
		return func(path string) error {
			if strings.TrimSpace(path) == "" {
				return errors.New("empty file path")
			}
			*target = path
			return nil
		}
	}
	fs.Func("responses", "host receipts and responses to recorded advice", file(&responses))
	fs.Func("outcomes", "decision follow-up observations", file(&outcomes))
	fs.StringVar(&outputFormat, "format", formatMarkdown, "markdown or json")
	fs.IntVar(&minCases, "min-cases", report.DefaultMinCases, "fewest cases a decision kind needs before rates are shown")
	var minimum *time.Duration
	fs.Func("min-human-wait", "minimum measured wait for a decision to count as considered", func(value string) error {
		duration, err := time.ParseDuration(value)
		if err != nil || duration < 0 {
			return errors.New("not a non-negative duration")
		}
		minimum = &duration
		return nil
	})

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || (resultsDir == "" && openPath == "") || minCases < 1 ||
		(outcomes != "" && resultsDir == "") || (outputFormat != formatMarkdown && outputFormat != formatJSON) {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	var results []backtest.Result
	var err error
	if resultsDir != "" {
		results, err = report.ReadResults(resultsDir)
		allowEmpty := outcomes == "" && (openPath != "" || responses != "")
		if err != nil && !(allowEmpty && errors.Is(err, report.ErrNoResults)) {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	var records []record.Run
	if recordsPath != "" {
		if records, err = record.Read(recordsPath); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}

	opts := report.Options{MinCases: minCases, MinHumanWait: minimum}
	if openPath != "" {
		snapshot, err := report.ReadSnapshot(openPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		opts.Open = &snapshot
	}
	built := report.BuildWith(results, records, opts)
	if responses != "" {
		host, err := report.ReadResponses(responses)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		built.Responses, err = host.Summarize(results)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	if outcomes != "" {
		observations, err := report.ReadOutcomes(outcomes)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		built.FollowUp, err = observations.Summarize(results)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	document := report.Markdown(built)
	if outputFormat == formatJSON {
		if document, err = json.MarshalIndent(built, "", "  "); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		document = append(document, '\n')
	}

	if outPath != "" {
		if err := os.WriteFile(outPath, document, 0o600); err != nil {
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
