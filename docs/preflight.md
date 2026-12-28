# Backtest preflight

Use preflight to find a decision kind that keeps people waiting and has enough comparable
choices to evaluate. It also shows how much a simple rule can predict from earlier decisions.

```sh
dramaturg preflight --cases DIR --decisions FILE [--min-human-wait DURATION] [--require-evidence KIND=ID]... [--format markdown|json]
```

Use the same [case directory and decisions file](../examples/backtest/README.md) as
`backtest`. Preflight reads them locally, prints a Markdown report or a versioned JSON
summary to standard output and exits. It runs no model and writes no run records.

## Read the counts

The report counts every `*.case.json` file directly in the directory. Malformed cases
contribute to `invalid_cases` outside the groups. Each valid case belongs to a group
defined by its scope, decision kind and routing. Rows marked `(routed)` in Markdown
or `"routed": true` in JSON have their own history for predictions. An omitted scope
forms a separate group.
Use opaque identifiers. The report displays short token names and digests other names.
It omits the questions, evidence contents, blocker keys, personal identifiers and answers.

The `recorded` count includes every matching decision, even an invalid one.
It equals the case count minus `unmatched`. The five counts below add up to the
case count.

| JSON field | Meaning |
| --- | --- |
| `human_fixed` | A human chose an option. The backtest can compare option IDs directly. |
| `human_text` | A human answered in text. Comparing a recommendation requires a judge. |
| `automatic` | An automatic decision needs no human assessment. |
| `unmatched` | No decision matches this scope, case ID and revision. |
| `invalid_decisions` | A matching decision conflicts with the case, for example an unknown option. |

Evidence counts indicate that a case has at least one evidence entry. Key counts show
how often a blocker key is present and how many distinct keys occur in the group.
Neither count validates the contents. Human wait statistics use only reported waits
on valid human decisions, including explicit zeroes. Unknown waits are counted separately.
The median averages the middle two values for an even sample. P90 uses nearest rank.

An empty directory, unreadable input, duplicate case identity or invalid decisions file
fails the command. Inspect invalid and unmatched counts even when it succeeds. Decisions
without a corresponding case file are outside the sample.

## Separate rapid responses

Use `--min-human-wait 1s` to evaluate only choices where a person waited at least
one second. This is an operator-selected cutoff. A short wait alone cannot tell
you whether the decision was automated.

- Measured waits at or above the cutoff count as considered. Shorter waits count
  as rapid. Median and P90 use the considered waits.
- When the flag is present, rapid and unknown waits stay visible in the counts.
  Both are excluded from predictions and earlier votes. An explicit `0s` keeps
  measured zeroes and excludes unknown waits.
- Without the flag every measured wait counts as considered. Human choices with
  unknown waits also qualify for the baseline. Automatic decisions never vote.

## Check the evidence available to the runner

A case can describe an item yet omit the review that the question asks about. Use a
stable evidence ID for each role. Repeat `--require-evidence` for every summary a
decision kind needs. In the example, one plan has criteria and neither has a review.

```sh
dramaturg preflight --cases examples/backtest/cases \
  --decisions examples/backtest/decisions.json \
  --require-evidence plan_approval=criteria \
  --require-evidence plan_approval=review
```

For each scope and configured kind, `evidence_check.checked` counts valid case
snapshots, including cases without a human decision. The `covered` count includes only cases with a nonempty inline summary
for every required ID. Each required ID has three gap counts.

| Gap | What the runner would see |
| --- | --- |
| `missing` | No entry with that ID |
| `reference_only` | A reference without an inline summary |
| `redacted` | A placeholder such as `[redacted]` or `[redacted summary abc123]` |

A case can have gaps for several IDs. Repeating a rule has no effect. A kind with
no requirements has no coverage assessment. The report lists configured kinds
absent from the input under `unmatched_evidence_kinds`. Rules leave the baseline
and all case counts intact.

These checks measure presence. Verify separately that each summary answers the
question, uses the relevant revision and contains only material available to the
recipient when the ask opened. Preflight never follows links.

## Check what a simple rule predicts

For each human choice, look at earlier human choices in the same scope and decision kind
with the same set of option IDs. Option order can change. Use stable IDs for stable
meanings. An answer can vote only if its decision time is strictly earlier than the
current ask time. File order, answers still pending and later outcomes have no effect.
Times that collapse to the same nanosecond are treated as simultaneous. A missing ask
time excludes the choice from both prediction and history.

Predict the single most frequent option. Leave a tie unpredicted. The four counts
`predicted`, `no_history`, `tied` and `missing_time` add up to `baseline.eligible`,
the human choices that passed the wait filter.
A human choice on a case with exactly one option is counted as `baseline.single_option`
and left out of `baseline.eligible`: it is never predicted and never votes. The person could
not have answered differently, so a correct prediction there would say nothing. Those
choices stay in the case counts and the wait figures, as they do in the
[report](report.md#considered-decisions).
The `correct` count is a subset of `predicted`. A dash means no prediction was possible
or a wait statistic had no observations.

Check coverage alongside accuracy. Getting 9 of 10 predictions right on 100 choices
leaves 90 choices unanswered. Compare methods on the same cases before drawing a
conclusion. A match alone cannot establish that a decision was good or saved time.
