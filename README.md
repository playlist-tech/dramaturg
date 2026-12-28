<h1><picture><source media="(prefers-color-scheme: dark)" srcset="./docs/brand/dramaturg-wordmark-dark.svg"><img alt="Dramaturg" src="./docs/brand/dramaturg-wordmark-light.svg"></picture></h1>

Dramaturg helps software teams identify the decisions blocking work and recommend a next
step. The first milestone is a read-only backtest of those recommendations against past
decisions. Dramaturg ships no model. The design calls for a configurable runner to assess
cases that require judgment.

See [the project intent](INTENT.md) for the planned decision loop and how to measure its
impact.

## Build and run

From the repository root with Go 1.26 or later installed, run

```sh
go build -o dramaturg ./cmd/dramaturg
./dramaturg version
```

The `version` command prints `dramaturg` followed by the Go module version, or `dev` if
the build has no version information.

## Validate case and advice files

Versioned JSON Schemas for decision inputs and assessment outputs live under
[`schemas/`](schemas/), with synthetic examples under [`examples/`](examples/). Validate a
case file, an advice file, or a matching pair:

```sh
./dramaturg validate --case examples/fixed-option-plan.case.json
./dramaturg validate --advice examples/fixed-option-plan.advice.json
./dramaturg validate \
  --case examples/fixed-option-plan.case.json \
  --advice examples/fixed-option-plan.advice.json
```

When `--case` and `--advice` are passed together, `validate` also checks that the advice
matches the case identifier, revision, defined option identifiers and evidence references.

## Assess a case

`assess` hands one case to a runner and returns the runner's advice once it has been
checked against the case. Dramaturg ships no model: the runner is any command you choose
that reads the prompt on standard input and prints one advice JSON object.

The [runner examples](examples/runners/README.md) cover four model sources and how to
measure the results:

1. A signed-in command-line client on a subscription you already have. This is the default
   and needs no endpoint or key.
2. An HTTPS endpoint with a key.
3. A keyless local model.
4. Your own platform, through a small wrapper. The examples state the whole runner contract.

```sh
./dramaturg assess \
  --case examples/fixed-option-plan.case.json \
  --runner 'your-agent-command --print' \
  --out advice.json
```

- The prompt holds the instructions, the advice schema and the case. Without `--out`, the
  advice goes to standard output.
- The runner command runs through `sh -c`. It must finish within `--timeout` (five minutes
  unless you set it). On Unix, Dramaturg kills the process group at the deadline, on
  interruption or when the runner exits. Allow up to four extra seconds for shutdown,
  two for open pipes and two for temporary file cleanup. A timeout produces no advice.
- The runner reads its limit for this call from `DRAMATURG_TIMEOUT_SECONDS`, in whole
  seconds rounded down. A runner that waits for work elsewhere can use it to cancel that
  work before it is killed.
- Each runner gets a private `TMPDIR` under the system temporary directory, even with
  `--runner-env TMPDIR`. Dramaturg removes it after each call, including failed and
  timed-out calls. If cleanup fails or exceeds its budget, the call reports an error
  and files may remain. A forced stop of Dramaturg itself can also leave files behind.
- The runner inherits only `PATH`, `HOME`, `LANG`, `LC_ALL`, `LC_CTYPE`, `USER`,
  `LOGNAME` and `SHELL`. Name other variables it needs with `--runner-env NAME`, once per
  variable. Give it no credential that can write, publish or approve.
- For a runner that has no standard input or prints other text, pass `--work-dir DIR` with
  an existing directory. Dramaturg writes the case to `DIR/case.json` and sets
  `DRAMATURG_CASE_FILE` and `DRAMATURG_ADVICE_FILE` to absolute paths. Advice written to
  that file is used in place of standard output. Use regular files for advice and usage.
  The work directory and its files are yours to keep or remove.
- Empty output, output that is not valid advice for the case, a failing runner and a
  timeout all exit with status 1, say what was wrong, and leave `--out` unwritten.

Dramaturg opens no network connection itself. Outside the temporary directory, `assess`
writes only to `--out`, `--work-dir` and the run record file.

For an open question, use `assess --bind-to KEY` to save advice with its recipient and
input fingerprints. Run `validate --attachment FILE --case FILE --bind-to KEY` against
the latest snapshot before showing it. See [advice attachments](docs/attachments.md)
for a local example, the host's checks and how to handle retries.

## Apply shared rules

Pass `--playbook FILE` to `assess` or `backtest` to attach approved rules for the case's scope,
decision kind and question time. Use a separate results directory for each experiment.
[Shared playbooks](docs/playbooks.md) covers the file format, how to replay historical rules
and how to simulate a later policy with `backtest --counterfactual`.

## Inspect the history before a backtest

Run a [preflight check](docs/preflight.md) to count cases by scope and decision kind,
inspect human wait times and see how often the most frequent earlier choice would have
predicted the next one. This reads local files and prints a summary without a runner.

```sh
./dramaturg preflight --cases examples/backtest/cases \
  --decisions examples/backtest/decisions.json
```

The example has two plan approvals. The first has no history. The second differs from
the earlier decision, so the baseline gets zero of its one prediction right.
Add `--require-evidence plan_approval=review` to count plans missing a review
summary. Use `--min-human-wait 1s` to separate rapid responses and unknown waits
from the baseline. Use `--format json` for the same counts in a script.

## Backtest past decisions

Replay three fictional cases offline with a scripted runner. Run this from the repository root.

```sh
results=$(mktemp -d)
./dramaturg backtest --cases examples/backtest/cases \
  --decisions examples/backtest/decisions.json \
  --runner "sh '$PWD/examples/backtest/runner.sh'" \
  --record "$results/runs.jsonl" --out "$results"
cat "$results"/*.result.json
```

Expect one exact agreement, one exact disagreement and one judged agreement. The
script deliberately gives one poor recommendation. These numbers exercise the scorer
and say nothing about how a model would perform on real decisions.

Use `--jobs N` to run up to N cases concurrently. The default is one. Keep the
output directory private. Failed calls can leave an owner-only file containing
the last 8192 bytes of the runner's standard error.

See [the backtest guide](examples/backtest/README.md) for the file format, runner
access, scoring rules and how to resume. Results include private advice.

## Run records

Each `assess` appends one JSON line to a local file, `.dramaturg/runs.jsonl` in your home
directory unless you pass `--record FILE` or set `DRAMATURG_RECORD_FILE`. A record holds identifiers,
categories, timings and outcomes, and never the question, the answer or the reason. Nothing
is sent anywhere.

- `--runner-label NAME` names the runner in the record. The runner command itself is never
  recorded.
- `DRAMATURG_TELEMETRY=off` or `DO_NOT_TRACK=1` turns recording off.
- A record that cannot be written produces a warning and does not change the result.
- A runner started with `--work-dir` can report token and cost figures through
  `DRAMATURG_USAGE_FILE`.

[docs/run-records.md](docs/run-records.md) lists every field.

## Report on a backtest

```sh
dramaturg report --results DIR [--records FILE] [--min-cases N] [--min-human-wait DURATION] [--open FILE] [--responses FILE] [--outcomes FILE] [--format markdown|json]
```

`report` reads a directory of backtest results and shows, per decision kind, how often
Dramaturg recommended what the person decided. Exact matches, judged matches,
disagreements, abstentions, failures and unscored cases are counted separately, and every
rate is a share of all the cases of the kind. It also shows how many agreements were with a
decision that later went wrong, why cases failed, runner time, and how long decisions waited
on a person. For fixed-option decisions it sets the advice beside always recommending the most
common choice, shows which choices the advice matched and which recommendations the person
rejected, and splits agreement by the confidence the advice stated.
[docs/report.md](docs/report.md) explains each number.
For recorded advice, [host responses](docs/responses.md) distinguish display receipts,
explicit acceptance and decisions that happened to match.
[Decision follow-up](docs/outcomes.md) shows how many decisions have linked adverse
signals and how many still need observation.

## Propose lessons from disagreements

```sh
dramaturg lessons --results DIR --decisions FILE [--min-cases N] [--out FILE]
    [--runner CMD [--reasons FILE]]
```

`lessons` groups the decisions where a person chose differently from the advice into
proposals, each with its supporting cases and the cases that contradict it. With a runner
it also drafts the preference behind each proposal, using the person's stated reasons when
they are supplied. It changes no playbook: a person reviews a proposal and approves the rule.
See [proposed lessons](docs/lessons.md).

## Check the evidence for delegating a decision

```sh
dramaturg delegation --results DIR... [--outcomes FILE] [--decisions FILE [--for-person ID]] [--out FILE]
```

`delegation` says, for each scope, decision kind and recommended option, whether the
evidence supports handing that decision to a rule. The answer is "not enough evidence"
until every threshold is met, and backtest evidence alone never meets them. When they are
met it drafts a rule with limits, an expiry and an audit sample. It grants nothing.
Supply the scoring decisions file to apply every threshold separately to each person.
Use `--for-person ID` to restrict that report to one opaque recipient ID.
See [delegation evidence](docs/delegation.md).

## Score advice given before a decision

In a pilot, advice is recorded while a question is open and the person then decides.
`backtest --attachments DIR` scores that recorded advice against the decisions exported
afterwards, without assessing anything again. Questions with no advice, or advice that came
after the decision, stay in the count as failures.
[docs/recorded-advice.md](docs/recorded-advice.md) describes the pilot loop.

## Check a change

With Go and a POSIX shell, run the same checks as CI

```sh
./scripts/check.sh
```

The script checks formatting, runs `go vet` and the tests, then builds a temporary binary
and runs its version command. It leaves source files unchanged.

See [AGENTS.md](AGENTS.md) for the contribution and testing guidelines.
