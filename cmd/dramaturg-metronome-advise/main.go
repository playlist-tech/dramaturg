package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
)

const usageText = `usage:
  dramaturg-metronome-advise --runner CMD [--playbook FILE] [--attachments-dir DIR] [--record FILE] [--runner-label NAME] [--runner-env NAME]... [--jobs N] [--timeout DURATION]
`

const defaultRunnerTimeout = 2 * time.Minute

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.LookupEnv, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, lookupEnv func(string) (string, bool), stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dramaturg-metronome-advise", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var runner, playbookPath, attachmentsDir, recordPath, runnerLabel string
	var passEnv stringSliceFlag
	var jobs int
	var timeout time.Duration

	fs.StringVar(&runner, "runner", "", "command that reads the Dramaturg prompt and returns advice")
	fs.StringVar(&playbookPath, "playbook", "", "optional shared playbook JSON file")
	fs.StringVar(&attachmentsDir, "attachments-dir", "", "optional directory to archive paired NAME.case.json and NAME.attachment.json files")
	fs.StringVar(&recordPath, "record", "", "optional path to append run records JSONL")
	fs.StringVar(&runnerLabel, "runner-label", "", "optional runner label in run records")
	fs.Var(&passEnv, "runner-env", "repeatable environment variable name to forward to the runner")
	fs.IntVar(&jobs, "jobs", 1, "maximum concurrent assessments within one batch")
	fs.DurationVar(&timeout, "timeout", defaultRunnerTimeout, "per-ask runner timeout")

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	explicitEmpty := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "runner", "playbook", "attachments-dir", "record", "runner-label":
			if strings.TrimSpace(f.Value.String()) == "" {
				explicitEmpty = true
			}
		}
	})
	for _, name := range passEnv {
		if strings.TrimSpace(name) == "" {
			explicitEmpty = true
		}
	}
	if explicitEmpty || strings.TrimSpace(runner) == "" || jobs <= 0 || timeout <= 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := metronome.AdviseBatch(sigCtx, stdin, stdout, metronome.AdviseConfig{
		Runner:         runner,
		PlaybookPath:   strings.TrimSpace(playbookPath),
		AttachmentsDir: strings.TrimSpace(attachmentsDir),
		RecordPath:     strings.TrimSpace(recordPath),
		RunnerLabel:    strings.TrimSpace(runnerLabel),
		PassEnv:        []string(passEnv),
		Jobs:           jobs,
		Timeout:        timeout,
		Stderr:         stderr,
		LookupEnv:      lookupEnv,
	})
	if err != nil {
		fmt.Fprintf(stderr, "dramaturg-metronome-advise: %v\n", err)
		return 1
	}
	return 0
}
