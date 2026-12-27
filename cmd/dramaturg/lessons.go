package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/lessons"
	"github.com/playlist-tech/dramaturg/internal/report"
)

func runLessons(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lessons", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var resultsDir, decisionsPath, outPath string
	var minCases int
	fs.StringVar(&resultsDir, "results", "", "directory of backtest result files")
	fs.StringVar(&decisionsPath, "decisions", "", "decisions file the results were scored against")
	fs.StringVar(&outPath, "out", "", "path to write the proposals to")
	fs.IntVar(&minCases, "min-cases", 1, "fewest supporting cases a proposal needs")

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || resultsDir == "" || decisionsPath == "" || minCases < 1 {
		fmt.Fprint(stderr, usageText)
		return 2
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
