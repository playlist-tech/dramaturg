# Shared playbooks

A playbook gives the runner a team's guidance for a recurring decision. A rule might say
when a local fixture is sufficient. The case still needs evidence that the fixture passed.
A rule cannot authorize an action or prove a check happened.

## Try it offline

From the repository root, build the CLI and use the [sample file](../examples/playbook.json).
The scripted runner returns canned answers. Use this example to inspect the attached rule
IDs and digests. Measuring advice quality requires a real evaluation.

```sh
go build -o dramaturg ./cmd/dramaturg
trial=$(mktemp -d)
./dramaturg assess --case examples/backtest/cases/export.case.json \
  --runner "sh '$PWD/examples/backtest/runner.sh'" --work-dir "$trial" \
  --record "$trial/runs.jsonl" --playbook examples/playbook.json
./dramaturg backtest --cases examples/backtest/cases \
  --decisions examples/backtest/decisions.json --runner "sh '$PWD/examples/backtest/runner.sh'" \
  --record "$trial/runs.jsonl" --playbook examples/playbook.json --out "$trial/history"
./dramaturg report --results "$trial/history"
```

Inspect `$trial/case.json` and `$trial/history/export.result.json`. Only the first rule
was approved when the export question was asked. The free-text comparison runner receives
neither the case nor the playbook.

## Choose rules

The [v1 schema](../schemas/playbook.schema.json) defines a JSON object with
`schema_version` set to `v1` and an `entries` array. Use a trusted, reviewed file for
shared team or workstream rules. The host checks who can see the rules and who approved
them. Keep personal preferences out of the file.

| Field | Meaning |
| --- | --- |
| `id` | Unique opaque identifier. Use a new ID for a different rule. |
| `rule` | Guidance the runner can apply to this question. |
| `scope` | Exact, case-sensitive case scope. Wildcards such as `*` and `?` are invalid. |
| `status` | Only `approved` entries are candidates. `proposed` and `retired` entries are ignored. |
| `approved_at` | RFC 3339 timestamp of approval. |
| `decision_kinds` | Optional nonempty list of distinct kinds. Omit for all kinds in this scope. |

Both commands validate the whole file before running a case. Each case receives only
matching approved entries, in file order, after any inline entries. The approval time must
be at or before `asked_at`, including fractional seconds. A case without a scope or question
time receives no file entries. Use a snapshot of the rules in force at the time. The CLI
cannot recover historical versions of rules edited or retired in place.

Every inline entry must carry the case's exact scope. For historical replay, include
`approved_at` on inline entries too. A missing or ineligible inline approval timestamp
makes the backtest case invalid. For compatibility, `assess` accepts existing scoped inline
entries supplied by the host without a timestamp. A collision between an applicable file
entry and an inline ID makes the case invalid. Both the file and the assembled case must
fit the 4 MiB document limit.

## Simulate a later policy

To try a new rule against earlier questions, use the same inputs and runner with
`--counterfactual` and a **different** directory.

```sh
./dramaturg backtest --cases examples/backtest/cases \
  --decisions examples/backtest/decisions.json --runner "sh '$PWD/examples/backtest/runner.sh'" \
  --playbook examples/playbook.json --counterfactual \
  --record "$trial/runs.jsonl" --out "$trial/simulation"
./dramaturg report --results "$trial/simulation"
```

The flag requires a playbook and relaxes only the order of approval and question times.
It labels the entire batch, including cases where no later rule applies. Simulated matches
cannot establish what advice would have been available historically. The report command
refuses mixed directories. A changed effective playbook or mode prevents `--resume` from
reusing a completed result.

## Keep the inputs private

Selected rules are part of the prompt and the runner's case file. Protect those files,
advice, diagnostics and results. A runner can quote its inputs. [Run records](run-records.md)
store rule IDs and a digest of the selected entries. Reports do not include the entries.
Use opaque IDs without secrets or personal data. Use a separate path for the playbook,
the run log and any output files.

## Check a rule against the cases it should not cover

A rule that lets a report stand as sufficient needs cases where the report is wrong. The
[sign-off examples](../examples/sign-off/README.md) pair one such rule with a reported,
failed, rolled back, unnamed and contradicted release.

## Find rules that might be missing

[Proposed lessons](lessons.md) lists the decisions where a person chose differently from
the advice, grouped for review. It proposes; it never adds an entry to a playbook.
