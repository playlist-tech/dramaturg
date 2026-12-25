# Report

`dramaturg report` turns a directory of backtest results into the numbers that show whether
Dramaturg recommends what a person actually decided, and what that would have cost.

```sh
dramaturg report --results DIR [--records FILE] [--min-cases N] [--format markdown|json] [--out FILE]
```

| Flag | Effect |
| --- | --- |
| `--results DIR` | Read every `*.result.json` file in `DIR`. Required. |
| `--records FILE` | Add token and cost totals from a run record file. |
| `--min-cases N` | Fewest cases a decision kind needs before rates are shown. Default 10. |
| `--format` | `markdown` (default) or `json`. |
| `--out FILE` | Write the report to `FILE` and print nothing. |

The report holds counts, rates and timings. It never holds a question, an answer or a reason.
A decision kind that is not a plain name (letters, digits and `._:/+-`) is shown as a digest of
itself.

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

## The other sections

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
  known.
- **Usage from run records.** With `--records`, input tokens, output tokens and cost summed
  over the runs the results name, with the number of runs that reported each figure. A run
  that reported nothing adds nothing; it is not counted as free. A figure no run reported is
  shown as not reported, never as zero.

The median of an even number of values is the mean of the middle two. The 90th percentile is
the smallest value that at least 90% of the values do not exceed.

## JSON

`--format json` writes the same numbers with `schema_version` `v1`. A rate or a timing that
does not apply is absent, not zero.
