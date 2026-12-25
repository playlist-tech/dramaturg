package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
)

const usageText = `usage:
  dramaturg-metronome-export --url URL --cases-dir DIR --decisions-out FILE [--workstream NAME] [--token-env NAME] [--redact] [--key-env NAME] [--timeout DURATION]
  dramaturg-metronome-export --events FILE --cases-dir DIR --decisions-out FILE [--workstream NAME] [--redact] [--key-env NAME]
`

const defaultExportTimeout = 2 * time.Minute

func main() {
	os.Exit(run(os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr))
}

func run(args []string, lookupEnv func(string) (string, bool), stdout, stderr io.Writer) int {
	return runWithClient(args, lookupEnv, nil, stdout, stderr)
}

func runWithClient(args []string, lookupEnv func(string) (string, bool), client *http.Client, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dramaturg-metronome-export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var baseURL, eventsFile, casesDir, decisionsOut, workstream, tokenEnv, keyEnv string
	var redact, allowInsecureHTTP bool
	var timeout time.Duration
	var pageSize int

	fs.StringVar(&baseURL, "url", "", "Metronome base URL")
	fs.StringVar(&eventsFile, "events", "", "path to saved Metronome /v1/events JSON file")
	fs.StringVar(&casesDir, "cases-dir", "", "directory to write exported *.case.json files")
	fs.StringVar(&decisionsOut, "decisions-out", "", "path to write held-out decisions JSON file")
	fs.StringVar(&workstream, "workstream", "", "optional workstream name filter")
	fs.StringVar(&tokenEnv, "token-env", metronome.DefaultTokenVariable, "environment variable holding the Metronome read token")
	fs.StringVar(&keyEnv, "key-env", "", "optional environment variable holding an HMAC key for repeatable digests across runs")
	fs.BoolVar(&redact, "redact", false, "redact free text and identifiers with HMAC-SHA256 placeholders (fresh random key per run unless --key-env is set)")
	fs.BoolVar(&allowInsecureHTTP, "allow-insecure-http", false, "allow sending bearer token over cleartext HTTP")
	fs.DurationVar(&timeout, "timeout", defaultExportTimeout, "overall HTTP export timeout")
	fs.IntVar(&pageSize, "page-size", metronome.DefaultPageSize, "events per HTTP page")

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	explicitEmpty := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "url", "events", "cases-dir", "decisions-out", "workstream", "token-env", "key-env":
			if strings.TrimSpace(f.Value.String()) == "" {
				explicitEmpty = true
			}
		}
	})
	if explicitEmpty || timeout <= 0 || pageSize <= 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	hasURL := strings.TrimSpace(baseURL) != ""
	hasEvents := strings.TrimSpace(eventsFile) != ""
	if hasURL == hasEvents || strings.TrimSpace(casesDir) == "" || strings.TrimSpace(decisionsOut) == "" {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	var hmacKey []byte
	if keyVar := strings.TrimSpace(keyEnv); keyVar != "" {
		secret, ok := lookupEnv(keyVar)
		if !ok || strings.TrimSpace(secret) == "" {
			fmt.Fprintf(stderr, "dramaturg-metronome-export: environment variable %s is not set\n", keyVar)
			return 1
		}
		hmacKey = []byte(strings.TrimSpace(secret))
	}

	opts := metronome.Options{
		Workstream: strings.TrimSpace(workstream),
		Redact:     redact,
		Key:        hmacKey,
	}

	var summary metronome.Summary
	var err error
	if hasEvents {
		var events []metronome.Event
		events, err = metronome.ReadEventsFile(eventsFile)
		if err == nil {
			summary, err = metronome.ExportEvents(events, opts, casesDir, decisionsOut)
		}
	} else {
		tokenVar := strings.TrimSpace(tokenEnv)
		token, ok := lookupEnv(tokenVar)
		if !ok || strings.TrimSpace(token) == "" {
			fmt.Fprintf(stderr, "dramaturg-metronome-export: environment variable %s is not set\n", tokenVar)
			return 1
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		summary, err = metronome.ExportHTTP(ctx, metronome.HTTPRequest{
			BaseURL:           baseURL,
			Token:             strings.TrimSpace(token),
			PageSize:          pageSize,
			AllowInsecureHTTP: allowInsecureHTTP,
			Client:            client,
			Options:           opts,
		}, casesDir, decisionsOut)
	}
	if err != nil {
		fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
		return 1
	}

	encoded, err := json.Marshal(summary)
	if err != nil {
		fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, string(encoded))
	return 0
}
