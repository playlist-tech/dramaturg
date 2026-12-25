# Backtest preflight

Use preflight to find a decision kind that keeps people waiting and has enough comparable
choices to evaluate. It also shows how much a simple rule can predict from earlier decisions.

```sh
dramaturg preflight --cases DIR --decisions FILE [--format markdown|json]
```

Use the same [case directory and decisions file](../examples/backtest/README.md) as
`backtest`. Preflight reads them locally, prints a Markdown report or a versioned JSON
summary to standard output and exits. It runs no model and writes no run records.

## Read the counts

The report counts every `*.case.json` file directly in the directory. Malformed cases
contribute to `invalid_cases` outside the groups. Each valid case belongs to a group
defined by its scope and decision kind. An omitted scope forms a separate group.
Use opaque identifiers. The report displays short token names and digests other names.
It omits the questions, evidence contents, blocker keys, personal identifiers and answers.

Each group divides its cases into five counts.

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

## Check what a simple rule predicts

For each human choice, look at earlier human choices in the same scope and decision kind
with the same set of option IDs. Option order can change. Use stable IDs for stable
meanings. An answer can vote only if its decision time is strictly earlier than the
current ask time. File order, answers still pending and later outcomes have no effect.
Times that collapse to the same nanosecond are treated as simultaneous. A missing ask
time excludes the choice from both prediction and history.

Predict an option only if it has more than half the votes. The four counts
`predicted`, `no_history`, `no_majority` and `missing_time` add up to `human_fixed`.
The `correct` count is a subset of `predicted`. A dash means no prediction was possible
or a wait statistic had no observations.

Check coverage alongside accuracy. Getting 9 of 10 predictions right on 100 choices
leaves 90 choices unanswered. Compare methods on the same cases before drawing a
conclusion. A match alone cannot establish that a decision was good or saved time.
