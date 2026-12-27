package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/delegation"
	"github.com/playlist-tech/dramaturg/internal/report"
)

func runDelegation(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("delegation", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var resultsDirs nameList
	var outcomesPath, outPath string
	thresholds := delegation.Defaults()
	fs.Var(&resultsDirs, "results", "repeatable directory of result files")
	fs.StringVar(&outcomesPath, "outcomes", "", "outcomes file for the decisions")
	fs.StringVar(&outPath, "out", "", "path to write the assessment to")
	fs.IntVar(&thresholds.MinDecisions, "min-decisions", thresholds.MinDecisions, "fewest considered decisions")
	fs.IntVar(&thresholds.MinProspective, "min-prospective", thresholds.MinProspective, "fewest decisions with advice recorded beforehand")
	fs.IntVar(&thresholds.MinAgreementPercent, "min-agreement", thresholds.MinAgreementPercent, "lowest agreement, as a percentage")
	fs.IntVar(&thresholds.MinMature, "min-mature", thresholds.MinMature, "fewest agreed decisions whose follow-up window closed with no adverse outcome")
	fs.IntVar(&thresholds.MaxAdverse, "max-adverse", thresholds.MaxAdverse, "most adverse outcomes allowed")
	fs.IntVar(&thresholds.AuditSamplePercent, "audit-sample", thresholds.AuditSamplePercent, "share of delegated decisions a draft rule samples for review, as a percentage")
	fs.StringVar(&thresholds.ExpiresAfter, "expires-after", thresholds.ExpiresAfter, "how long a draft rule lasts")

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || len(resultsDirs) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	var results []backtest.Result
	for _, dir := range resultsDirs {
		read, err := report.ReadResults(dir)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", dir, err)
			return 1
		}
		results = append(results, read...)
	}
	var outcomes *report.Outcomes
	if outcomesPath != "" {
		read, err := report.ReadOutcomes(outcomesPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		outcomes = &read
	}
	file, err := delegation.Assess(results, outcomes, thresholds)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	document, err := delegation.Marshal(file)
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
