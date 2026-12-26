package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/format"
)

const usageText = "usage:\n  dramaturg version\n  dramaturg validate [--case FILE] [--advice FILE]\n" +
	"  dramaturg assess --case FILE --runner CMD [--out FILE] [--timeout DURATION] [--runner-env NAME]... [--work-dir DIR]\n" +
	"      [--record FILE] [--runner-label NAME] [--playbook FILE]\n" +
	"  dramaturg preflight --cases DIR --decisions FILE [--min-human-wait DURATION] [--require-evidence KIND=ID]... [--format markdown|json]\n" +
	"  dramaturg backtest --cases DIR --decisions FILE --runner CMD --out DIR [--resume] [--jobs N] [--playbook FILE [--counterfactual]]\n" +
	"      [--attachments DIR] [--timeout DURATION] [--runner-env NAME]... [--record FILE] [--runner-label NAME]\n" +
	"  dramaturg report --results DIR [--records FILE] [--min-cases N] [--min-human-wait DURATION]\n" +
	"      [--format markdown|json] [--out FILE]\n"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	switch args[0] {
	case "version":
		if len(args) != 1 {
			fmt.Fprint(stderr, usageText)
			return 2
		}
		return runVersion(stdout, stderr)
	case "validate":
		return runValidate(args[1:], stderr)
	case "assess":
		return runAssess(args[1:], stdout, stderr)
	case "preflight":
		return runPreflight(args[1:], stdout, stderr)
	case "backtest":
		return runBacktest(args[1:], stdout, stderr)
	case "report":
		return runReport(args[1:], stdout, stderr)
	default:
		fmt.Fprint(stderr, usageText)
		return 2
	}
}

func runVersion(stdout, stderr io.Writer) int {
	version := "dev"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		version = info.Main.Version
	}
	if _, err := fmt.Fprintln(stdout, "dramaturg", version); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func runValidate(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var casePath, advicePath string
	fs.StringVar(&casePath, "case", "", "path to case JSON file")
	fs.StringVar(&advicePath, "advice", "", "path to advice JSON file")

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	var caseSet, adviceSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "case":
			caseSet = true
		case "advice":
			adviceSet = true
		}
	})
	if (!caseSet && !adviceSet) || (caseSet && strings.TrimSpace(casePath) == "") || (adviceSet && strings.TrimSpace(advicePath) == "") {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	var parsedCase format.Case
	if caseSet {
		var err error
		parsedCase, err = format.ReadCaseFile(casePath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}

	var parsedAdvice format.Advice
	if adviceSet {
		var err error
		parsedAdvice, err = format.ReadAdviceFile(advicePath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}

	if caseSet && adviceSet {
		if err := format.ValidateAdviceForCase(parsedCase, parsedAdvice); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	return 0
}
