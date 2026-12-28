# Report

`dramaturg report` turns a directory of backtest results into the numbers that show whether
Dramaturg recommends what a person actually decided, and what that would have cost.

```sh
dramaturg report --results DIR [--records FILE] [--min-cases N] [--min-human-wait DURATION]
    [--open FILE] [--format markdown|json] [--out FILE]
```

| Flag | Effect |
| --- | --- |
| `--results DIR` | Read every `*.result.json` file in `DIR`. Required. |
| `--records FILE` | Add token and cost totals from a run record file. |
| `--min-cases N` | Fewest cases a decision kind needs before rates are shown. Default 10. |
| `--min-human-wait DURATION` | Count a decision as considered only when its measured wait is at least this long. |
| `--open FILE` | Count the questions still open, from a snapshot, beside the results. |
| `--format` | `markdown` (default) or `json`. |
| `--out FILE` | Write the report to `FILE` and print nothing. |

The report holds counts, rates and timings. It never holds a question, an answer, a reason or
the text of a missing fact beyond its one-word label. A decision kind, option id or confidence
level that is not a plain name (letters, digits and `._:/+-`) is shown as a digest of itself.

## Routed decisions

If a router settled any asks, the Markdown report gives local and routed decisions
separate agreement sections. Each uses its own case count, minimum sample size,
choice baseline, confidence breakdown and outcome counts. Cases without a routing
marker stay in the local section. A policy settlement counts as automatic and is
never scored against a person.

In JSON, `cases` counts the entire input. The original comparison fields cover local
cases and `routed` holds the corresponding fields for routed cases. Follow-up counts
are also separated under `follow_up.routed` and routed rows in `follow_up.by_kind`
carry `routed: true`. Coverage, overall waits, failures and usage span both groups.
The host response comparison links only local human decisions to the recipient.

## Policy simulations

A [counterfactual backtest](playbooks.md) measures how advice under a different policy compares
with recorded choices. Its Markdown heading identifies the simulation and its JSON report has
`counterfactual: true`. Report historical and simulated results in separate directories.
The reader rejects a directory mixing both modes.

## Recorded advice

Results from [scoring recorded advice](recorded-advice.md) are headed as recorded advice, and
the JSON report has `recorded_advice: true`. Agreement then means the person chose what the
advice already said. Keep these results in their own directory. The reader rejects a directory
that mixes them with replays or simulations.

Runner time is not measured for recorded advice, because scoring does not assess a case
again. Every case is counted as not run. Pass the pilot's run records with `--records` to see
what the assessments cost.

### Recommendation coverage

For recorded advice, the `coverage` object and Markdown table count every human decision,
including single-option decisions and short waits, regardless of `--min-human-wait`.
Automatic decisions and cases with an unknown source are counted separately.

| Group | Meaning |
| --- | --- |
| Recommended | A recommendation was recorded strictly before the decision. |
| Abstained | An assessment arrived in time and declined to recommend. |
| No attachment | No attachment matched the question and revision. |
| Late | All matching assessments were recorded at or after the decision. |
| Unusable | Other cases, including invalid advice, failed recipient checks and missing lead times. |

For example, if a person made ten decisions, six had recommendations, one had an
abstention and three had no attachment, coverage was 60%. A later failure to compare
answers leaves coverage unchanged and still appears under failures. The rate is omitted
below `--min-cases`. Median lead time measures the gap from assessment to decision for
recommendations only and is omitted when there were none. Coverage alone cannot establish
that anyone saw or agreed with the recommendation, or that it saved time.

The **Coverage by decision kind** table splits that same set of human decisions by
decision kind and the options the person had. Each decision appears in one row.
In JSON, `coverage.by_kind` is a list of rows sorted by `decision_kind` and `options`.
The `options` field is `free_text`, `single` or `multiple`. A result without an option
count gets `unknown`. A single-option row can have full coverage even if advice
rarely arrives for decisions with several possible answers.

Each row uses its own human decision count for the rate and the `--min-cases`
threshold. Median lead time uses recommendations in that row. The overall figures
still use individual decisions, so a small group has no extra weight.

## Agreement by decision kind

Each case lands in exactly one group, and the groups add up to the cases of the kind.

| Group | A case is counted here when |
| --- | --- |
| Exact match | the recommended option is the one the person chose. |
| Judged match | a free-text answer was compared with the person's answer and judged to agree. |
| Disagreed | the recommendation was compared and did not agree. |
| Abstained | Dramaturg declined to recommend. |
| Failed | no valid advice was produced. |
| Comparison abstained | a free-text answer was compared with the person's answer and the comparison declined to judge. |
| Not scored | there was no decision to compare with. |

Every rate is a share of all the cases of that kind. Abstentions, failures and unscored cases
stay in the denominator, so a rate cannot be raised by leaving hard cases out. A kind with fewer
than `--min-cases` cases shows counts and is marked as not enough data; it has no rates.

## Considered decisions

This section counts every case by group. The three sections below it cover considered
decisions only. Without `--min-human-wait`, every
decision a person made is considered. With it, a decision is considered when its measured wait
is at least that long; a wait equal to the minimum counts. Decisions made faster, decisions
with no measured wait and automatic decisions are each counted apart and left out. `preflight`
takes the same flag with the same meaning.

A decision recorded in the same step as its question was never waiting on anyone. A minimum
such as `1s` keeps those out of the comparison.

A decision on a case with exactly one allowed option is never considered, whatever its wait.
The person could not have answered differently, so agreement there says nothing about whether
the advice can stand in for them. These decisions are counted apart, with how often the advice
agreed, abstained or was unusable, and they stay in the agreement table by decision kind, the
waiting time and the outcomes. `backtest` records the number of options on every result as
`option_count`; a free-text question has none and is still considered. A result written before
that field existed is treated as having a real choice, and the report says how many there are.
`backtest --resume` fills the field in from the case for such a result without running
anything again, and refuses a result whose count contradicts its case.

## Fixed-option decisions against the most common choice

For each decision kind with fixed options:

- **Advice against a baseline.** How often the advice agreed, beside how often always
  recommending one option would have agreed: the option chosen most often in these same
  decisions. That baseline is picked with the answers in hand, so it flatters the baseline,
  not the advice. `preflight` gives the version that uses only earlier decisions. When two
  options tie for most chosen there is no baseline.
- **What the person chose against what the advice said.** One row per chosen option, with a
  column for each recommended option, for abstentions, and for cases with no advice. Matched
  is the share of that option's choices where the advice recommended the same option. A low
  share on a rarely chosen option means the advice misses the rare choice.
- **Recommendations the person rejected.** For each option the advice recommended, how often
  the person chose another.

Both sides of every rate are considered decisions, and abstentions stay in the denominator.
A rate needs at least `--min-cases` decisions behind it: the considered decisions of the kind,
the times an option was chosen, or the times it was recommended.

A result that records a choice and an exact comparison must agree with itself: it needs a
recommended option, and its agreement must match whether the two options are the same. A
result that does not is refused, with the file named, instead of being counted.

A result by a person that does not say what they chose is counted apart and left out. It is
either a free-text decision of the same kind that was not compared, or a fixed-option result
written before `chosen_option` existed; run the backtest again to include those. A kind has
this section when at least one of its results records a choice or an exact comparison. A kind
whose results are all older abstentions or failures cannot be told from a free-text kind and
has no section.

## Agreement by stated confidence

Scored considered decisions, fixed-option and free-text together, grouped by the confidence
the advice stated. If agreement does not rise with confidence, the confidence cannot be used
to decide which advice to act on.

## Missing facts named by abstaining advice

How many considered decisions the advice abstained on, how many of those named a missing
fact, and the facts counted by label. The label is the text before the first colon when it is
one word of at most 64 letters, digits, dots, hyphens and underscores, followed by a colon and
a space, such as `deploy` in `deploy: which build is live`. The assessment prompt asks for
that form and for an evidence id from the case where one fits. Other facts are counted as
carrying no label. A label is shown as the runner wrote it; the rest of the fact is never
shown. Labels are ordered by the number of cases that named them, and Markdown shows the
first 20.

## The other sections

These cover every case, whatever its wait.


- **Agreements with a decision that later went wrong.** Of the cases where Dramaturg agreed
  with the person, how many of those decisions were later reopened, reverted or rolled back.
  Agreeing with a decision that went wrong is not a success.
- **Blocker keys.** How many distinct blocker keys the cases carry, and how many keys are shared
  by more than one case. Many cases behind few keys means one answer could unblock several.
- **Failures.** Failed cases counted by reason, most common first. A reason that is not one of
  the known categories is counted as `other`.
- **Runner time per case.** Median and 90th percentile over the cases where a runner was
  started. A case that never reached a runner, such as an automatic decision or an unusable
  case file, has no time: it is counted separately and never as zero.
- **How long decisions waited on a person.** Median and 90th percentile of the measured waits.
  A decision that was made automatically has no wait: it is counted as not applicable and is
  never treated as zero. A decision by a person whose wait was not recorded is counted as not
  known. When the decisions file carries documented hold intervals, where the host recorded
  that a question was deliberately held, the report adds the median and 90th percentile of
  the wait outside those holds and the number of decisions that had one. Only documented holds
  are subtracted: a question held without a record counts in full, and nothing is inferred
  from an abstention or a dependency. Held time is not time saved. `--min-human-wait` uses
  the full wait.
- **Usage from run records.** With `--records`, input tokens, output tokens and cost summed
  over the runs the results name, with the number of runs that reported each figure. A run
  that reported nothing adds nothing; it is not counted as free. A figure no run reported is
  shown as not reported, never as zero.

The median of an even number of values is the mean of the middle two. The 90th percentile is
the smallest value that at least 90% of the values do not exceed.

## JSON

`--format json` writes the same numbers with `schema_version` `v1`. A rate or a timing that
does not apply is absent, not zero.

## Questions still open

A report on decisions says nothing about the questions nobody has answered yet. Pass a
snapshot of the open questions with `--open FILE` to count them beside the results:

```json
{
  "as_of": "2026-04-10T12:00:00Z",
  "pending": [
    {
      "scope": "acme",
      "case_id": "case-acme-export-104",
      "case_revision": "plan-rev-1",
      "decision_kind": "plan_approval",
      "asked_at": "2026-04-08T09:00:00Z",
      "blocker_key": "deploy:R1",
      "blocked_items": 3,
      "hold": { "since": "2026-04-09T09:00:00Z", "revisit_at": "2026-04-20T00:00:00Z" },
      "holds": [{ "since": "2026-04-09T09:00:00Z", "until": "2026-04-10T12:00:00Z" }]
    }
  ]
}
```

Other fields are ignored, so a host's own list of pending questions can be passed as it is
when it carries these. The file the bundled Metronome exporter writes with `--pending-out`
is one. The report shows the snapshot time and two groups, each with its
count, oldest age and median age at the snapshot time, and the counts by decision kind:

- **Under a documented hold.** The host recorded that the question is deliberately held, and
  the hold is in force at `as_of`: `since` is at or before it and `revisit_at` is after it.
- **No documented hold.** Every other open question, including one whose hold has lapsed or
  has not started. This is not the same as waiting on a person: a hold nobody recorded is
  not known to the report.

Open questions are also grouped and ranked by the work they hold up, deterministically and
with no model or network call:

- Entries in the same `scope` that share a non-empty `blocker_key` and both carry
  `blocked_items` are grouped so a shared decision is counted once. Entries with no
  `blocker_key` or no `blocked_items` each form their own single-question group, and the
  report states how many open questions lacked `blocker_key` (`without_blocker_key`) and how
  many lacked `blocked_items` (`without_blocked_items`). An explicit `blocked_items` of `0` is
  preserved and is distinct from an absent count. When entries sharing a `blocker_key` carry
  differing `blocked_items` counts, the group sets `min_blocked_items` (`at least N` in
  Markdown, counted in `inconsistent_blocked_items`) to the largest stated count as a lower
  bound rather than summing potentially overlapping counts or sinking the shared blocker below
  smaller counts.
- Groups with no documented hold (`blockers`) are ranked by positive `blocked_items` /
  `min_blocked_items` descending first (exact counts ahead of equal lower bounds, followed by
  entries whose count is not known, and finally entries known to block `0` items), then by
  time waited outside documented holds (`wait_outside_holds_seconds`, subtracting the union of
  `holds` and `hold` intervals inside `[asked_at, as_of]`), alongside raw
  `oldest_age_seconds`. Snapshots that record only an active `hold` cannot subtract earlier
  cleared holds unless `holds` is also supplied.
- Questions under a documented hold (`held_blockers`) are listed apart below the active
  ranking: they never inflate an active group sharing the same `blocker_key` and are never
  ranked above questions with no documented hold.
- `--format json` carries `blockers` and `held_blockers` in the exact same groups and order
  as the Markdown tables, with untrusted `scope`, `blocker_key`, `case_id` and
  `case_revision` tokens shown as digests when they are not plain tokens.

Before anyone has decided, there are no results to report. `dramaturg report --open FILE`
on its own, or with a `--results` directory that exists and holds no result files, reports
only the open questions and says that it has no agreement, wait or outcome figures. Without
`--open`, an empty results directory is still an error.

`pending` must be present, and may be an empty list: a snapshot without it is refused, so
a missing list is never reported as nothing open. A decision kind that is not a plain token
is shown as a digest, as it is for results.

A question with no `asked_at` is counted in its group with its age not known. A question in
the snapshot that already has a decision in the results is counted apart and left out. An
open question is neither agreement nor disagreement, and its age is not time saved.
