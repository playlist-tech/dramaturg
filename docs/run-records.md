# Run records

Each runner call appends one JSON line to a local file. The records are how
you measure whether Dramaturg helps: how often it produced usable advice, how long it took and
what it cost. Nothing is sent anywhere.

A backtest writes a record per assessment and another for each free-text comparison.
Both use command `backtest`. The comparison has decision kind `answer_comparison`.
Use the [result file](../examples/backtest/README.md#reading-the-results) to join the
two run IDs. `lessons --runner` writes a record per drafted proposal with command `lessons`
and decision kind `lesson_draft`. Reusing a completed result writes no new records. With multiple
workers the order of records can vary. A failed runner's [diagnostic file](../examples/backtest/README.md#diagnosing-a-failed-call)
is a separate local artifact. Turning off telemetry leaves diagnostics enabled.

## Where they go

| Setting | Effect |
| --- | --- |
| `--record FILE` | Append to `FILE`. |
| `DRAMATURG_RECORD_FILE=FILE` | Append to `FILE` when `--record` is not given. |
| neither | Append to `.dramaturg/runs.jsonl` in your home directory (`HOME`, or `USERPROFILE` when `HOME` is not set). |
| `DRAMATURG_TELEMETRY=off` or `DO_NOT_TRACK=1` | Write no record, whatever else is set. |

The file and its directory are created for the owner only. A record that cannot be written
produces a warning on standard error and does not change the command's result.

## What a record holds

Format version `v1`. A record holds identifiers, categories, flags and numbers. It never holds
the question, the answer, the reason, context or playbook text, the runner command or anything
the runner printed. An identifier that is long or contains anything other than letters, digits
and `._:/+-` is replaced by a digest of itself, so an email address used as an id or a label is
not stored as written.

Use opaque ids. Plain case ids, scopes and runner labels are stored as written, so keep
personal information out of them. A runner can supply the advice id, so the record
always stores a digest of that id.

| Field | Meaning |
| --- | --- |
| `schema_version` | Version of this record format. |
| `run_id` | Random id for this run. A retry is a new run. |
| `started_at` | When the run started, in UTC. |
| `command` | The Dramaturg command, such as `assess`. |
| `outcome` | `advice`, `invalid_case`, `timeout`, `runner_failed`, `no_advice`, `invalid_advice`, `output_failed` or `error`. `output_failed` means the runner returned valid advice that could not be written to `--out` or standard output. |
| `case_id` | Id of the case that was assessed. |
| `case_revision` | Revision of the thing being decided. With `case_id`, it tells a retry from a new decision. |
| `scope` | The case's scope, when it has one. |
| `decision_kind` | The case's decision kind. |
| `case_schema_version` | Format version of the case. |
| `advice_schema_version` | Format version of the advice. |
| `contract_digest` | Digest of the instructions and advice schema sent to the runner. It changes when the prompt contract changes. |
| `counterfactual` | True for every call in a policy simulation, including comparisons. |
| `playbook_ids` | Applied rule IDs in prompt order, sanitized like case IDs. Omitted if the list would push the record over the 1 MiB reader limit. |
| `playbook_digest` | Digest of the playbook entries in the case. Absent when the case has none. |
| `runner_label` | The name you gave the runner with `--runner-label`. |
| `runner_invoked` | Whether the runner was started. |
| `runner_exit_status` | The runner's exit status. Absent when it was not started or was stopped at the timeout. |
| `duration_ms` | How long the assessment took. |
| `advice_valid` | Whether the runner returned valid advice for the case. |
| `advice_id` | A digest of the advice id. The runner chooses that id, so it is never stored as written. |
| `verdict` | `recommend` or `abstain`. |
| `confidence` | `low`, `medium` or `high`. |
| `input_tokens` | Input tokens, when the runner reported them. |
| `output_tokens` | Output tokens, when the runner reported them. |
| `cost_usd` | Cost in US dollars, when the runner reported it. |

## Interpreting failed assessments

When a runner completes successfully, `assess` records `no_advice` for an empty or
whitespace-only answer. It records `invalid_advice` for any other answer that fails
validation, including a refusal in prose or a playbook ID in `evidence_ids`. That
list can cite only evidence supplied in the case. A client that exits with an error
or returns a broken event stream causes `runner_failed` instead.

Group comparisons by `contract_digest` to keep runs made with different shared
instructions or advice schemas separate.

## Reporting usage

A runner started with `--work-dir` can report usage by writing a JSON object to the path in
`DRAMATURG_USAGE_FILE`, with any of `input_tokens`, `output_tokens` and `cost_usd`. Figures that
are missing, negative or malformed are left out of the record. Figures are read whenever the
runner was started, including when it then failed or was stopped at the timeout.
