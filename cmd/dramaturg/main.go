package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/report"
)

const usageText = "usage:\n  dramaturg version\n  dramaturg validate [--case FILE] [--advice FILE]\n" +
	"  dramaturg validate --attachment FILE --case FILE --bind-to KEY [--playbook FILE]\n" +
	"  dramaturg validate --responses FILE\n" +
	"  dramaturg validate --outcomes FILE\n" +
	"  dramaturg assess --case FILE --runner CMD [--out FILE] [--timeout DURATION] [--runner-env NAME]... [--work-dir DIR]\n" +
	"      [--record FILE] [--runner-label NAME] [--playbook FILE] [--bind-to KEY]\n" +
	"  dramaturg preflight --cases DIR --decisions FILE [--min-human-wait DURATION] [--require-evidence KIND=ID]... [--format markdown|json]\n" +
	"  dramaturg backtest --cases DIR --decisions FILE --runner CMD --out DIR [--resume] [--jobs N] [--playbook FILE [--counterfactual]]\n" +
	"      [--attachments DIR [--match-asked-person]] [--timeout DURATION] [--runner-env NAME]... [--record FILE] [--runner-label NAME]\n" +
	"  dramaturg report --results DIR [--records FILE] [--min-cases N] [--min-human-wait DURATION]\n" +
	"      [--open FILE] [--responses FILE] [--outcomes FILE] [--format markdown|json] [--out FILE]\n" +
	"  dramaturg report --open FILE [--results DIR] [--format markdown|json] [--out FILE]\n" +
	"  dramaturg lessons --results DIR --decisions FILE [--min-cases N] [--out FILE]\n" +
	"      [--runner CMD [--reasons FILE] [--runner-label NAME] [--runner-env NAME]... [--timeout DURATION] [--record FILE]]\n" +
	"  dramaturg delegation --results DIR... [--outcomes FILE] [--decisions FILE [--for-person ID]]\n" +
	"      [--min-decisions N] [--min-prospective N]\n" +
	"      [--min-agreement PERCENT] [--min-mature N] [--max-adverse N] [--audit-sample PERCENT]\n" +
	"      [--expires-after DURATION] [--out FILE]\n"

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
	case "lessons":
		return runLessons(args[1:], stdout, stderr)
	case "delegation":
		return runDelegation(args[1:], stdout, stderr)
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
	var casePath, advicePath, attachmentPath, bookPath, recipient string
	responses := fs.String("responses", "", "host responses file")
	outcomes := fs.String("outcomes", "", "decision follow-up file")
	fs.StringVar(&casePath, "case", "", "path to case JSON file")
	fs.StringVar(&advicePath, "advice", "", "path to advice JSON file")
	fs.StringVar(&attachmentPath, "attachment", "", "path to a saved advice attachment")
	fs.StringVar(&bookPath, "playbook", "", "shared playbook file")
	bindFlag(fs, &recipient)

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	blank := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "bind-to" && strings.TrimSpace(f.Value.String()) == "" {
			blank = true
		}
	})
	caseSet, adviceSet := casePath != "", advicePath != ""
	if *responses != "" || *outcomes != "" {
		if blank || fs.NFlag() != 1 {
			fmt.Fprint(stderr, usageText)
			return 2
		}
		var err error
		if *responses != "" {
			_, err = report.ReadResponses(*responses)
		} else {
			_, err = report.ReadOutcomes(*outcomes)
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	bound := attachmentPath != "" || recipient != "" || bookPath != ""
	if blank || (!caseSet && !adviceSet) || (bound && (!caseSet || adviceSet || attachmentPath == "" || recipient == "")) {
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

	if bound {
		if err := validateAttachment(parsedCase, attachmentPath, bookPath, recipient); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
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
