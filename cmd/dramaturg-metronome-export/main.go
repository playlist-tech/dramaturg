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
  dramaturg-metronome-export --url URL [--events-cache FILE] --cases-dir DIR --decisions-out FILE [--workstream NAME] [--asked-since RFC3339] [--decided-since RFC3339] [--related-items] [--advisor-owner-ids] [--token-env NAME] [--github --github-repo OWNER/REPO ... [--github-repo-alias OLD_OWNER/OLD_REPO=NEW_OWNER/NEW_REPO ...]] [--github-api URL] [--github-token-env NAME] [--github-timeout DURATION] [--github-total-timeout DURATION] [--redact] [--key-env NAME] [--responses-out FILE] [--reasons-out FILE] [--outcomes-out FILE --outcomes-horizon DURATION [--observed-through RFC3339]] [--timeout DURATION]
  dramaturg-metronome-export --events FILE --cases-dir DIR --decisions-out FILE [--workstream NAME] [--asked-since RFC3339] [--decided-since RFC3339] [--related-items] [--advisor-owner-ids] [--github --github-repo OWNER/REPO ... [--github-repo-alias OLD_OWNER/OLD_REPO=NEW_OWNER/NEW_REPO ...]] [--github-api URL] [--github-token-env NAME] [--github-timeout DURATION] [--github-total-timeout DURATION] [--redact] [--key-env NAME] [--responses-out FILE] [--reasons-out FILE] [--outcomes-out FILE --outcomes-horizon DURATION [--observed-through RFC3339]] [--timeout DURATION]
  dramaturg-metronome-export --url URL [--events-cache FILE] --pending --cases-dir DIR [--pending-out FILE] [--as-of RFC3339] [--asked-since RFC3339] [--related-items] [--advisor-owner-ids] [--workstream NAME] [--token-env NAME] [--github --github-repo OWNER/REPO ... [--github-repo-alias OLD_OWNER/OLD_REPO=NEW_OWNER/NEW_REPO ...]] [--github-api URL] [--github-token-env NAME] [--github-timeout DURATION] [--github-total-timeout DURATION] [--redact] [--key-env NAME] [--responses-out FILE] [--timeout DURATION]
  dramaturg-metronome-export --events FILE --pending --cases-dir DIR [--pending-out FILE] [--as-of RFC3339] [--asked-since RFC3339] [--related-items] [--advisor-owner-ids] [--workstream NAME] [--github --github-repo OWNER/REPO ... [--github-repo-alias OLD_OWNER/OLD_REPO=NEW_OWNER/NEW_REPO ...]] [--github-api URL] [--github-token-env NAME] [--github-timeout DURATION] [--github-total-timeout DURATION] [--redact] [--key-env NAME] [--responses-out FILE] [--timeout DURATION]
`

const defaultExportTimeout = 2 * time.Minute

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func main() {
	os.Exit(run(os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr))
}

func run(args []string, lookupEnv func(string) (string, bool), stdout, stderr io.Writer) int {
	return runWithClient(args, lookupEnv, nil, stdout, stderr)
}

func runWithClient(args []string, lookupEnv func(string) (string, bool), client *http.Client, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dramaturg-metronome-export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var baseURL, eventsFile, eventsCache, casesDir, decisionsOut, pendingOut, responsesOut, reasonsOut, outcomesOut, outcomesHorizon, observedThrough, asOf, askedSince, decidedSince, workstream, tokenEnv, keyEnv string
	var githubAPI, githubTokenEnv string
	var githubRepos, githubRepoAliases stringSliceFlag
	var pending, relatedItems, advisorOwnerIDs, githubEnabled, redact, allowInsecureHTTP bool
	var timeout, githubTimeout, githubTotalTimeout time.Duration
	var pageSize int

	fs.StringVar(&baseURL, "url", "", "Metronome base URL")
	fs.StringVar(&eventsFile, "events", "", "path to saved Metronome /v1/events JSON file")
	fs.StringVar(&eventsCache, "events-cache", "", "optional path to a local raw /v1/events cache file for incremental --url fetches (0600, never inside --cases-dir)")
	fs.StringVar(&casesDir, "cases-dir", "", "directory to write exported *.case.json files")
	fs.StringVar(&decisionsOut, "decisions-out", "", "path to write held-out decisions JSON file")
	fs.BoolVar(&pending, "pending", false, "export currently open, undecided pending asks instead of resolved decisions")
	fs.StringVar(&pendingOut, "pending-out", "", "optional path to write pending-ask manifest JSON file when --pending is set")
	fs.StringVar(&responsesOut, "responses-out", "", "optional path to write the host responses file: which recommendations were displayed to the person they were prepared for")
	fs.StringVar(&reasonsOut, "reasons-out", "", "optional path to write stated decline reasons JSON file for dramaturg lessons (resolved unredacted exports only)")
	fs.StringVar(&outcomesOut, "outcomes-out", "", "optional path to write the decision follow-up outcomes JSON file (requires --outcomes-horizon)")
	fs.StringVar(&outcomesHorizon, "outcomes-horizon", "", "positive follow-up observation window duration (for example 168h) when --outcomes-out is set")
	fs.StringVar(&observedThrough, "observed-through", "", "optional RFC 3339 observation cutoff timestamp when --outcomes-out is set")
	fs.StringVar(&asOf, "as-of", "", "optional RFC 3339 snapshot cutoff timestamp when --pending is set")
	fs.StringVar(&askedSince, "asked-since", "", "optional RFC 3339 lower bound on case asked_at timestamp")
	fs.StringVar(&decidedSince, "decided-since", "", "optional RFC 3339 lower bound on resolved decision decided_at timestamp")
	fs.BoolVar(&relatedItems, "related-items", false, "include bounded same-workstream sibling item evidence from explicit structured links")
	fs.BoolVar(&advisorOwnerIDs, "advisor-owner-ids", false, "emit Metronome stored-advisor pseudonymous o_<24hex> owner digests as asked_person_id for local cohort scoring (incompatible with --redact and --key-env)")
	fs.StringVar(&workstream, "workstream", "", "optional workstream name filter")
	fs.StringVar(&tokenEnv, "token-env", metronome.DefaultTokenVariable, "environment variable holding the Metronome read token")
	fs.BoolVar(&githubEnabled, "github", false, "read as-of pull request, issue and commit-ancestry evidence from the code host (requires --github-repo)")
	fs.StringVar(&githubAPI, "github-api", "", "optional GitHub REST API base URL (implies --github)")
	fs.StringVar(&githubTokenEnv, "github-token-env", metronome.DefaultGitHubTokenVariable, "environment variable holding the GitHub read token when --github is enabled")
	fs.Var(&githubRepos, "github-repo", "repeatable owner/repo allow-list when --github is enabled (implies --github)")
	fs.Var(&githubRepoAliases, "github-repo-alias", "repeatable OLD_OWNER/OLD_REPO=NEW_OWNER/NEW_REPO code-host lookup alias (implies --github)")
	fs.DurationVar(&githubTimeout, "github-timeout", metronome.DefaultCodeHostRequestTimeout, "per-request timeout for code-host GET calls")
	fs.DurationVar(&githubTotalTimeout, "github-total-timeout", metronome.DefaultCodeHostTotalTimeout, "overall time budget for the code-host enrichment phase")
	fs.StringVar(&keyEnv, "key-env", "", "optional environment variable holding an HMAC key for repeatable digests across runs")
	fs.BoolVar(&redact, "redact", false, "redact free text and identifiers with HMAC-SHA256 placeholders (fresh random key per run unless --key-env is set)")
	fs.BoolVar(&allowInsecureHTTP, "allow-insecure-http", false, "allow sending bearer token over cleartext HTTP")
	fs.DurationVar(&timeout, "timeout", defaultExportTimeout, "HTTP timeout for fetching /v1/events from --url")
	fs.IntVar(&pageSize, "page-size", metronome.DefaultPageSize, "events per HTTP page")

	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	explicitEmpty := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "url", "events", "events-cache", "cases-dir", "decisions-out", "pending-out", "responses-out", "reasons-out", "outcomes-out", "outcomes-horizon", "observed-through", "as-of", "asked-since", "decided-since", "workstream", "token-env", "key-env", "github-api", "github-token-env":
			if strings.TrimSpace(f.Value.String()) == "" {
				explicitEmpty = true
			}
		}
	})
	for _, r := range githubRepos {
		if strings.TrimSpace(r) == "" {
			explicitEmpty = true
		}
	}
	for _, a := range githubRepoAliases {
		if strings.TrimSpace(a) == "" {
			explicitEmpty = true
		}
	}
	if explicitEmpty || timeout <= 0 || githubTimeout <= 0 || githubTotalTimeout <= 0 || pageSize <= 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	hasURL := strings.TrimSpace(baseURL) != ""
	hasEvents := strings.TrimSpace(eventsFile) != ""
	if hasURL == hasEvents || strings.TrimSpace(casesDir) == "" {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	if hasEvents && strings.TrimSpace(eventsCache) != "" {
		fmt.Fprintln(stderr, "dramaturg-metronome-export: --events-cache requires --url and cannot be combined with --events")
		return 2
	}
	if advisorOwnerIDs && (redact || strings.TrimSpace(keyEnv) != "") {
		fmt.Fprintln(stderr, "dramaturg-metronome-export: --advisor-owner-ids cannot be combined with --redact or --key-env")
		return 2
	}
	if redact && strings.TrimSpace(reasonsOut) != "" {
		fmt.Fprintln(stderr, "dramaturg-metronome-export: --reasons-out cannot be combined with --redact")
		return 2
	}
	if strings.TrimSpace(askedSince) != "" {
		if err := metronome.ValidateAskedSince(askedSince); err != nil {
			fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
			return 2
		}
	}
	if pending {
		if strings.TrimSpace(decisionsOut) != "" {
			fmt.Fprintln(stderr, "dramaturg-metronome-export: --decisions-out cannot be combined with --pending")
			return 2
		}
		if strings.TrimSpace(reasonsOut) != "" {
			fmt.Fprintln(stderr, "dramaturg-metronome-export: --reasons-out cannot be combined with --pending")
			return 2
		}
		if strings.TrimSpace(outcomesOut) != "" || strings.TrimSpace(outcomesHorizon) != "" || strings.TrimSpace(observedThrough) != "" {
			fmt.Fprintln(stderr, "dramaturg-metronome-export: --outcomes-out, --outcomes-horizon and --observed-through cannot be combined with --pending")
			return 2
		}
		if strings.TrimSpace(decidedSince) != "" {
			fmt.Fprintln(stderr, "dramaturg-metronome-export: --decided-since cannot be combined with --pending")
			return 2
		}
		if strings.TrimSpace(asOf) != "" {
			if err := metronome.ValidateAskedSinceWindow(askedSince, asOf); err != nil {
				fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
				return 2
			}
		}
	} else {
		if strings.TrimSpace(decisionsOut) == "" {
			fmt.Fprint(stderr, usageText)
			return 2
		}
		if strings.TrimSpace(pendingOut) != "" || strings.TrimSpace(asOf) != "" {
			fmt.Fprintln(stderr, "dramaturg-metronome-export: --pending-out and --as-of require --pending")
			return 2
		}
		if strings.TrimSpace(decidedSince) != "" {
			if err := metronome.ValidateDecidedSince(decidedSince); err != nil {
				fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
				return 2
			}
		}
		hasOutcomesOut := strings.TrimSpace(outcomesOut) != ""
		hasOutcomesHorizon := strings.TrimSpace(outcomesHorizon) != ""
		hasObservedThrough := strings.TrimSpace(observedThrough) != ""
		if hasOutcomesOut || hasOutcomesHorizon || hasObservedThrough {
			if !hasOutcomesOut {
				fmt.Fprintln(stderr, "dramaturg-metronome-export: --outcomes-horizon and --observed-through require --outcomes-out")
				return 2
			}
			if !hasOutcomesHorizon {
				fmt.Fprintln(stderr, "dramaturg-metronome-export: --outcomes-horizon is required when --outcomes-out is set")
				return 2
			}
			if _, err := metronome.ValidateOutcomesHorizon(outcomesHorizon); err != nil {
				fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
				return 2
			}
			if hasObservedThrough {
				if err := metronome.ValidateObservedThrough(observedThrough); err != nil {
					fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
					return 2
				}
			}
		}
	}

	useCodeHost := githubEnabled || strings.TrimSpace(githubAPI) != "" || len(githubRepos) > 0 || len(githubRepoAliases) > 0
	if useCodeHost {
		if len(githubRepos) == 0 {
			fmt.Fprintln(stderr, "dramaturg-metronome-export: at least one --github-repo OWNER/REPO is required when --github is enabled")
			return 2
		}
		for _, r := range githubRepos {
			if err := metronome.ValidateAllowedRepoSlug(r); err != nil {
				if redact {
					fmt.Fprintln(stderr, "dramaturg-metronome-export: invalid allowed repository; expected owner/repo")
				} else {
					fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
				}
				return 2
			}
		}
		if err := metronome.ValidateRepoAliases(githubRepoAliases, githubRepos); err != nil {
			fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
			return 2
		}
		if err := metronome.ValidateCodeHostBaseURL(githubAPI); err != nil {
			if redact {
				fmt.Fprintln(stderr, "dramaturg-metronome-export: invalid code host base URL")
			} else {
				fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
			}
			return 2
		}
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

	var codeHostOpts metronome.CodeHostOptions
	if useCodeHost {
		ghTokenVar := strings.TrimSpace(githubTokenEnv)
		ghToken, ok := lookupEnv(ghTokenVar)
		if !ok || strings.TrimSpace(ghToken) == "" {
			fmt.Fprintf(stderr, "dramaturg-metronome-export: environment variable %s is not set\n", ghTokenVar)
			return 1
		}
		codeHostOpts = metronome.CodeHostOptions{
			Enabled:           true,
			BaseURL:           strings.TrimSpace(githubAPI),
			Token:             strings.TrimSpace(ghToken),
			AllowedRepos:      []string(githubRepos),
			RepoAliases:       []string(githubRepoAliases),
			RequestTimeout:    githubTimeout,
			TotalTimeout:      githubTotalTimeout,
			AllowInsecureHTTP: allowInsecureHTTP,
			Client:            client,
		}
	}

	opts := metronome.Options{
		Workstream:      strings.TrimSpace(workstream),
		AskedSince:      strings.TrimSpace(askedSince),
		DecidedSince:    strings.TrimSpace(decidedSince),
		RelatedItems:    relatedItems,
		Redact:          redact,
		AdvisorOwnerIDs: advisorOwnerIDs,
		Key:             hmacKey,
		CodeHost:        codeHostOpts,

		ResponsesPath:   strings.TrimSpace(responsesOut),
		ReasonsPath:     strings.TrimSpace(reasonsOut),
		OutcomesPath:    strings.TrimSpace(outcomesOut),
		OutcomesHorizon: strings.TrimSpace(outcomesHorizon),
		ObservedThrough: strings.TrimSpace(observedThrough),
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var summary metronome.Summary
	var err error
	if hasEvents {
		var events []metronome.Event
		events, err = metronome.ReadEventsFile(eventsFile)
		if err == nil {
			if pending {
				summary, err = metronome.ExportPendingEventsContext(sigCtx, events, metronome.PendingOptions{
					Options: opts,
					AsOf:    strings.TrimSpace(asOf),
				}, casesDir, strings.TrimSpace(pendingOut))
			} else {
				summary, err = metronome.ExportEventsContext(sigCtx, events, opts, casesDir, decisionsOut)
			}
		}
	} else {
		tokenVar := strings.TrimSpace(tokenEnv)
		token, ok := lookupEnv(tokenVar)
		if !ok || strings.TrimSpace(token) == "" {
			fmt.Fprintf(stderr, "dramaturg-metronome-export: environment variable %s is not set\n", tokenVar)
			return 1
		}

		if pending {
			summary, err = metronome.ExportPendingHTTP(sigCtx, metronome.PendingHTTPRequest{
				BaseURL:           baseURL,
				Token:             strings.TrimSpace(token),
				EventsCachePath:   strings.TrimSpace(eventsCache),
				PageSize:          pageSize,
				FetchTimeout:      timeout,
				AllowInsecureHTTP: allowInsecureHTTP,
				Client:            client,
				Options: metronome.PendingOptions{
					Options: opts,
					AsOf:    strings.TrimSpace(asOf),
				},
			}, casesDir, strings.TrimSpace(pendingOut))
		} else {
			summary, err = metronome.ExportHTTP(sigCtx, metronome.HTTPRequest{
				BaseURL:           baseURL,
				Token:             strings.TrimSpace(token),
				EventsCachePath:   strings.TrimSpace(eventsCache),
				PageSize:          pageSize,
				FetchTimeout:      timeout,
				AllowInsecureHTTP: allowInsecureHTTP,
				Client:            client,
				Options:           opts,
			}, casesDir, decisionsOut)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
		return 1
	}

	if useCodeHost && (summary.CodeHostNotFound > 0 || summary.CodeHostUnavailable > 0 || summary.CodeHostOutOfScope > 0 || summary.CodeHostCapped > 0) {
		fmt.Fprintf(
			stderr,
			"dramaturg-metronome-export: warning: code-host gaps recorded (not_found=%d, unavailable=%d, out_of_scope=%d, capped=%d)\n",
			summary.CodeHostNotFound,
			summary.CodeHostUnavailable,
			summary.CodeHostOutOfScope,
			summary.CodeHostCapped,
		)
	}

	encoded, err := json.Marshal(summary)
	if err != nil {
		fmt.Fprintf(stderr, "dramaturg-metronome-export: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, string(encoded))
	return 0
}
