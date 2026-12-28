# Decision follow-up

To check how decisions turned out, choose a follow-up window before collecting outcomes.
A linked defect or rollback is a reason to investigate. Timing alone cannot tell you
whether a recommendation caused it.

```sh
dramaturg validate --outcomes examples/outcomes.json
dramaturg report --results results --outcomes outcomes.json --format json
```

The [fictional example](../examples/outcomes.json) uses a seven-day window. A defect and
a rollback are linked to the same decision on the export feature. They count once.
The queue decision has seven complete days of observation. The store decision has one
day, so it remains pending.

## Collecting observations

The host prepares the [v1 outcomes file](../schemas/outcomes.schema.json) (for Metronome,
pass `--outcomes-out FILE --outcomes-horizon DURATION` to
[`dramaturg-metronome-export`](../exporters/metronome/README.md#write-the-follow-up-outcomes-file-with---outcomes-out)).
Set `observed_through` to the last time covered by the collection and `horizon` to a
positive elapsed duration such as `168h`. All timestamps use RFC 3339.

Include a decision only when its observation history is available through the cutoff.
Use its original `scope`, `case_id`, `case_revision` and `decided_at`. Each key can
appear once. Use `signals: []` for an observed decision with no linked adverse events.
Omit decisions whose linkage or collection is incomplete. The host supplies the decision
time because backtest results carry only the case identity and wait duration.

Each signal has a `kind` of `reopened`, `reverted`, `defect` or `rolled_back`, and an
`observed_at` time. Only link a signal when the host has evidence for that specific
decision. A shared release or a nearby incident is insufficient. Decisions after the
cutoff and signals outside the period from decision to cutoff are invalid.

## Reading the report

Every human or automatic decision in the results goes into one group.

| Group | What it means |
| --- | --- |
| Adverse | At least one explicitly linked signal was observed from the decision through the end of its window, including both boundaries. |
| Mature and clean | Observation reached the end of the window with no adverse signal in it. A later signal cannot change this window. |
| Pending | The window is still open and no linked adverse signal has been observed. |
| Unknown | No row matches all three identity fields. |

The JSON `follow_up` section contains counts overall and by decision kind. Each group
includes all decisions, then separate counts for recommendations that agreed, disagreed
or could not be scored. Abstentions and missing advice count only in the overall totals
and the corresponding decision kind. `outside_cohort` counts observation rows without
a decision in these results.

The original outcome labels remain in their own section. They do not fill gaps in the
follow-up data. A replay can compare predictions to actual decisions, but only the
decisions actually made have observed outcomes.
