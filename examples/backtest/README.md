# A backtest with the answers held out

These three fictional cases exercise the input boundary for a backtest. They need no
network, model or tracker. The files under [cases](cases/) are snapshots of what was
known when each question was asked. Only the scorer reads [decisions.json](decisions.json).

| Case | What it tests |
| --- | --- |
| [Export](cases/export.case.json) | A fixed choice about work that can proceed with local fixtures. |
| [Rollout](cases/rollout.case.json) | The same blocker, with a different revision and evidence requirement. |
| [Retention](cases/retention.case.json) | A free-text answer followed by reopened work. |

Run the [offline example](../../README.md#backtest-past-decisions) with the
[scripted runner](runner.sh). It returns canned advice for these three cases.
Use `go test ./internal/decisions` to check only the files and matching rules.

## Running a backtest

`dramaturg backtest --cases DIR --decisions FILE --runner CMD --out DIR` reads
`*.case.json` snapshots directly under the cases directory. Use only evidence and
preferences that were available at the time of the question. The command cannot detect
an answer copied into the evidence. Each scope, ID and revision must occur only once.

Each assessment starts a fresh process in a temporary directory. Use absolute paths
for scripts. The runner receives the same prompt, file variables and environment
allowlist as `assess`. Set `--timeout` per call, `--runner-label` to identify the
model or settings and `--runner-env NAME` for any required variable. These directories
are for file exchange. A runner can still access files allowed by its operating system
account. Use a trusted, stateless runner with no access to the dataset or prior sessions.

For free text the scoring call **does see both answers**. Only use a runner authorized
to handle them. The comparison has a fixed question, two evidence entries for the
candidate and reference, and two options, `agree` and `disagree`. The rubric compares
actions, quantities, timing and material conditions and ignores wording. The separate
call receives no case history, owner ID, wait or later outcome. A model can still be
influenced by wording in either answer. Keep judged results separate and spot-check
a sample before using them to change a policy.

### Running cases in parallel

The default is one case at a time. Set `--jobs 4` to run up to four cases at once.
Use a positive integer within your runner's rate and resource limits. The assessment
and the optional free-text comparison for a case run in sequence within one slot.
Each call gets its own temporary directory. The runner must support concurrent calls.

A single command owns the output directory. Results and records can arrive in any
order. Join them by run ID. Changing `--jobs` alone keeps completed results reusable
with `--resume`. On interruption, workers stop and completed files remain available.

### Passing a proxy to a runner

If your runner needs a proxy, set the variables in the parent environment and pass
their names explicitly. For example, a runner using the uppercase variables can use

```sh
dramaturg backtest --cases DIR --decisions FILE --runner CMD --out RESULTS \
  --runner-env HTTPS_PROXY --runner-env HTTP_PROXY --runner-env NO_PROXY
```

Some runners read `https_proxy`, `http_proxy`, `no_proxy` or `ALL_PROXY` instead.
Pass only the names your runner uses. Keep proxy URLs and credentials out of the
command line. The same settings apply to free-text comparisons.

### Diagnosing a failed call

If an assessment or comparison fails and its runner wrote to standard error,
Dramaturg saves the last 8192 bytes in a new owner-only file under the output
directory. The CLI prints the run ID and file path to standard error. Match the
ID to `run_id` or `judge_run_id` in the result. Successful calls discard the buffer.
A problem saving the diagnostic produces a warning and preserves the failure result.

Treat `*.stderr` files as untrusted private data. They can contain prompts,
held-out answers or credentials. They stay outside results and run records and
remain available when telemetry is off. Each retry gets a new run ID. Remove the
files when you finish troubleshooting and exclude them from anything you share.

## Reading the results

Each `name.case.json` produces a private `name.result.json` with `schema_version`
`v1`. Inspect the saved advice beside the original case and decision to audit a sample.

| Status | Meaning |
| --- | --- |
| `exact` | `agreed` compares the recommended and recorded option IDs. |
| `judged` | `agreed` records the second call's choice on a free-text answer. |
| `abstained` | The assessor declined to recommend an answer. |
| `not_scored` | The decision was missing or automatic, or the judge abstained. |
| `failed` | `failure` gives the category. Other cases still run. |

Only the first two groups have a boolean `agreed`. A false value is a disagreement.
Results carry the decision kind, scope, blocker key when present and later `outcome`.
A fixed-choice result also carries `chosen_option`, the option that was recorded.
For human decisions, `decision_digest` links the scope, case, revision, person asked,
decision time (UTC to nanosecond precision) and chosen option or exact free-text answer.
When present, `resolved_via`, `resolved_by` and the routed answerer's
`answered_person_id` are also bound. Only the two resolution markers appear in the
result. The digest lets a reader check the decisions file without copying either
person's ID or the reference answer. Decisions without routing fields keep their digests. A text answer and
an option with the same spelling have different digests.

Keep results private. A digest can detect an accidental mismatch, but it cannot
authenticate a file or keep a guessable answer secret. Before using older results
for personal lessons, repeat the original command with `--resume` and the original
decisions file. Matching completed results gain the optional field without another
assessment or judgment. Missing and failed cases still run.

`duration_ms` sums both calls when judging was needed. `run_id` and `judge_run_id` link
to separate [run records](../../docs/run-records.md) with command `backtest`. Use
`--record FILE` to choose a separate log. Turning telemetry off leaves results available.

Use [a shared playbook](../../docs/playbooks.md) with `--playbook FILE`. A result identifies
the applied rules with `playbook_ids` and `playbook_digest`. The `--counterfactual` flag marks
every result in a policy simulation. A changed rule set or simulation mode invalidates reuse.

Use a separate output directory per experiment. Each result is written atomically.
The command exits 1 after a batch with failures. Fix the cause and repeat with
`--resume` to retry failures and run missing cases. Completed results are reused
only when the snapshot, recorded decision and runner configuration match.
The input digest covers the command, label, timeout, environment variable names,
prompt contract and rubric. It cannot detect changes in a model, executable or
environment variable value. Change the label and use a fresh directory for those.
Keep results private and run only one writer per output directory.

## Reading a recorded decision

Pass the scorer's input to `decisions.Read` or `decisions.Parse`. For each
`format.Case`, call `set.Lookup(c)` with that snapshot. The key is the exact
combination of scope, case ID and revision. An omitted scope matches only an omitted
scope. Order, file names and shared blocker keys never select an answer.

A missing match returns `decisions.ErrNotFound`. Count that case as unscored. A bad
option, mismatched answer type or impossible timing is a case error. A duplicate key
makes the entire file ambiguous, so parsing fails.

## Decisions v1

The [schema](../../schemas/decisions.schema.json) describes one JSON object with
`schema_version` set to `v1` and a `decisions` array. The file limit is 4 MiB.

- Each entry names `case_id`, `case_revision`, optional `scope`, `source` (`human` or
  `automatic`) and an RFC 3339 `decided_at`. A decision cannot predate the case's `asked_at`.
- Supply exactly one of `option_id` for a fixed choice or `answer` for free text.
  The option ID must be present on the matching revision.
- Hosts that record routing can supply `resolved_via` (`local` or `routed`) and
  `resolved_by` (`person` for human, `policy` for automatic). A routed human answer
  can name a separate opaque `answered_person_id`. For example, advice for `p1`
  that `p2` settles through a router keeps `asked_person_id` set to `p1` and
  `answered_person_id` set to `p2`.
- A human decision may include an opaque `asked_person_id` and an observed `human_wait`
  as a nonnegative Go duration such as `3m`. When both timestamps are known, the wait must
  fit between them. Use `0s` only for a measured zero. Omit unknown waits. Automatic
  decisions omit both fields and have no applicable human wait.
- The optional `outcome` is `clean`, `reopened`, `reverted`, `rolled_back` or `unknown`.
  An omitted outcome means `unknown`.

Replay compares instants using every fractional digit, after accounting for the UTC offset.
A decision even a fraction of a nanosecond before the question is invalid. The available
wait is the number of whole nanoseconds in the interval. Longer intervals saturate at
the largest Go duration, so overflow cannot reverse their order.

An interval from `1990-12-31T23:59:59Z` to `1991-01-01T00:00:00Z` allows a two-second
wait. The extra second can also be written as `1991-01-01T08:59:60+09:00`. Replay accepts
`:60` only in a recorded UTC insertion minute. Validation and elapsed time use the same
offline table in [datetime.go](../../internal/format/datetime.go).

To update the table, check the [IERS leap-second history](https://hpiers.obspm.fr/iers/bul/bulc/Leap_Second.dat).
For each new one-second increase, append the preceding UTC date as `YYYYMMDD` in ascending
order to `leapSecondDays`. Add a test spanning that midnight and an offset timestamp
inside the insertion. The first row of the IERS table establishes the starting offset.

Keep the decision file, scorer and later evidence outside the runner's working directory
and access scope. A directory layout alone cannot restrict a process. Real decisions
may contain private text. Keep them out of source control, prompts and telemetry.
