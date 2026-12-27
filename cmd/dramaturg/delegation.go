package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/delegation"
	"github.com/playlist-tech/dramaturg/internal/report"
)

func runDelegation(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("delegation", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var resultsDirs nameList
	var outcomesPath, outPath string
	var decisionsPath, person string
	thresholds := delegation.Defaults()
	fs.Var(&resultsDirs, "results", "repeatable directory of result files")
	fs.StringVar(&decisionsPath, "decisions", "", "split evidence by the person asked in the scored decisions file")
	fs.StringVar(&person, "for-person", "", "only assess this opaque person identifier")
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

	empty := false
	fs.Visit(func(f *flag.Flag) {
		if (f.Name == "decisions" || f.Name == "for-person") && f.Value.String() == "" {
			empty = true
		}
	})
	if empty || (person != "" && decisionsPath == "") {
		fmt.Fprintln(stderr, "--for-person requires --decisions and neither flag may be empty")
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
	var file delegation.File
	var err error
	if decisionsPath == "" {
		file, err = delegation.Assess(results, outcomes, thresholds)
	} else {
		f, openErr := os.Open(decisionsPath)
		if openErr != nil {
			fmt.Fprintln(stderr, openErr)
			return 1
		}
		set, readErr := decisions.Read(f)
		f.Close()
		if readErr != nil {
			fmt.Fprintln(stderr, readErr)
			return 1
		}
		file, err = delegation.AssessByPerson(results, outcomes, thresholds, set, person)
	}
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
