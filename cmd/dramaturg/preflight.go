package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/preflight"
)

func runPreflight(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("preflight", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rules := preflight.Requirements{}
	fs.Func("require-evidence", "require a summary for decision_kind=evidence_id", rules.Add)
	cases := fs.String("cases", "", "directory of case files")
	decisions := fs.String("decisions", "", "recorded decisions file")
	output := fs.String("format", formatMarkdown, "markdown or json")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 ||
		strings.TrimSpace(*cases) == "" || strings.TrimSpace(*decisions) == "" ||
		(*output != formatJSON && *output != formatMarkdown) {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	summary, err := preflight.Inspect(*cases, *decisions, rules)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *output == formatJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		err = encoder.Encode(summary)
	} else {
		_, err = stdout.Write(preflightMarkdown(summary))
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func preflightMarkdown(summary preflight.Summary) []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "# Backtest preflight\n\n%d cases, %d invalid case files.\n\n", summary.Cases, summary.InvalidCases)
	fmt.Fprintln(&out, "| Scope | Decision kind | Cases | Human choices | Human text | Automatic | Unmatched | Invalid decisions |")
	fmt.Fprintln(&out, "| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |")
	for _, g := range summary.Groups {
		fmt.Fprintf(&out, "| %s | %d | %d | %d | %d | %d | %d |\n", groupCells(g), g.Cases, g.HumanFixed, g.HumanText, g.Automatic, g.Unmatched, g.InvalidDecisions)
	}
	fmt.Fprintln(&out, "\n## Evidence and human waits\n\n| Scope | Decision kind | With entries | With key | Distinct keys | Measured | Unknown | Median | P90 |")
	fmt.Fprintln(&out, "| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
	for _, g := range summary.Groups {
		w := g.HumanWait
		fmt.Fprintf(&out, "| %s | %d | %d | %d | %d | %d | %s | %s |\n", groupCells(g), g.WithEvidence, g.WithBlockerKey, g.DistinctBlockerKeys, w.Measured, w.Unknown, secondsCell(w.MedianSeconds), secondsCell(w.P90Seconds))
	}
	if len(summary.UnmatchedKinds) > 0 {
		fmt.Fprintf(&out, "\nNo cases of kind `%s` were available to check.\n", strings.Join(summary.UnmatchedKinds, "`, `"))
	}
	writeEvidenceChecks(&out, summary.Groups)
	fmt.Fprintln(&out, "\n## Majority baseline\n\nOnly human choices made before each ask with the same set of options can vote.\n\n| Scope | Decision kind | Human choices | Correct/predicted | No history | No majority | Missing ask time |")
	fmt.Fprintln(&out, "| --- | --- | ---: | ---: | ---: | ---: | ---: |")
	for _, g := range summary.Groups {
		m := g.Majority
		score := "—"
		if m.Predicted > 0 {
			score = fmt.Sprintf("%d/%d", m.Correct, m.Predicted)
		}
		fmt.Fprintf(&out, "| %s | %d | %s | %d | %d | %d |\n", groupCells(g), g.HumanFixed, score, m.NoHistory, m.NoMajority, m.MissingTime)
	}
	return out.Bytes()
}

func groupCells(g preflight.Group) string {
	scope := "(unscoped)"
	if g.Scope != "" {
		scope = "`" + g.Scope + "`"
	}
	return scope + " | `" + g.DecisionKind + "`"
}

func secondsCell(v *float64) string {
	if v == nil {
		return "—"
	}
	return strconv.FormatFloat(*v, 'f', -1, 64) + "s"
}

func writeEvidenceChecks(out *bytes.Buffer, groups []preflight.Group) {
	header := false
	for _, g := range groups {
		check := g.EvidenceCheck
		if check == nil {
			continue
		}
		if !header {
			fmt.Fprintln(out, "\n## Required summaries\n\nCoverage counts human cases with a summary for every required ID. Check the content separately.\n\n| Scope | Decision kind | Covered/checked | Required ID | Missing | Reference only | Redacted |")
			fmt.Fprintln(out, "| --- | --- | ---: | --- | ---: | ---: | ---: |")
			header = true
		}
		coverage := "—"
		if check.Checked != 0 {
			coverage = fmt.Sprintf("%d/%d", check.Covered, check.Checked)
		}
		for _, r := range check.Requirements {
			fmt.Fprintf(out, "| %s | %s | `%s` | %d | %d | %d |\n", groupCells(g), coverage, r.ID, r.Missing, r.ReferenceOnly, r.Redacted)
		}
	}
}
