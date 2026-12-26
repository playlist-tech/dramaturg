# Score recorded advice

A backtest replays a past decision and produces advice now. A pilot does the reverse: it
produces advice while the question is open, a person decides, and afterwards you measure what
the person did. `backtest --attachments` scores the advice that was already recorded. It never
assesses a case again.

```sh
dramaturg backtest --cases DIR --decisions FILE --attachments DIR --runner CMD --out DIR
```

| Flag | Meaning |
| --- | --- |
| `--cases DIR` | Every question in the cohort, including those nobody assessed. |
| `--decisions FILE` | What each person chose, exported after they decided. |
| `--attachments DIR` | The `NAME.attachment.json` files written when each question was assessed, and the snapshot each was assessed on as `NAME.case.json`. |
| `--match-asked-person` | With `--attachments`, require the recipient key to match the resolved decision's `asked_person_id`. |
| `--runner CMD` | Used only to compare a free-text recommendation with the person's answer. |

`--attachments` cannot be combined with `--playbook` or `--counterfactual`. The rules that
applied are the ones named in each attachment. Rules written into a case are accepted on the
same terms as `assess` accepts them.

## The pilot loop

1. **Assess.** For each open question, save the case as `NAME.case.json` and run
   `assess --bind-to KEY --out NAME.attachment.json` in the same private directory. Use a new
   name for each attempt.
2. **Show.** The host [checks the attachment still applies](attachments.md) and presents the
   advice. The person decides in the usual way. Nothing acts on the advice.
3. **Export.** Later, export the cohort's cases and the recorded decisions.
4. **Score.** Run `backtest --attachments` over the whole cohort.
5. **Report.** Run `report` on the results.

## Check the recipient after reassignment

If you use the pending `asked_person_id` as the `assess --bind-to` key, pass
`--match-asked-person` when scoring. For example, one person can receive advice and
then hand the question to someone who decides before the next assessment. Even a single
saved attempt needs a recipient check in that situation.

```sh
dramaturg backtest --cases cohort --decisions decisions.json \
  --attachments attempts --match-asked-person --runner CMD --out checked-results
```

Use the same stable opaque IDs across exports. The scorer compares the scoped digest
of the resolved ID with the attachment. The ID must follow the same
[key format](attachments.md#save-one-assessment) as `--bind-to`. Use a new results
directory when changing modes. Hosts with separate keys for delivery and decisions
can omit this flag and verify their mapping independently. A match cannot establish
that the person saw the advice.

## Which advice is scored

For each case, Dramaturg takes the attachments with the same scope, case id and revision and
uses the latest one assessed strictly before the decision. Later attachments are ignored.

The attachment is checked in full against the snapshot saved beside it. That snapshot must have
the same case id, revision, decision kind and option ids as the cohort's case. An open question
can gain evidence after it was asked, so the snapshot may hold evidence the exported case does
not. When no snapshot was saved, the attachment is checked in full against the cohort's case.

A case stays in every denominator. It is counted as failed, with one of these reasons, when
there is no advice to score:

| Reason | Meaning |
| --- | --- |
| `no_advice` | No attachment exists for this case and revision. |
| `advice_after_decision` | Every attachment was assessed at or after the decision. |
| `invalid_advice` | The attachment does not match its snapshot, or the snapshot is not this question. |
| `recipient_changed` | Attachments assessed before the decision were bound to different recipients. |
| `recipient_unverified` | With `--match-asked-person`, the resolved recipient ID is absent, invalid or does not match the binding. |

## What the results say

Each result has `recorded_advice: true`, the run id and rule identity from the attachment, and
`advice_lead`: how long the advice existed before the decision. `report` heads these results
as recorded advice and refuses a directory that mixes them with replays or simulations.

The assessment time comes from the attachment, which is a local file. The check keeps an honest
pilot honest. It does not prove anything about a file someone has edited.

A match means the person chose what the advice said. It does not show that they saw the advice
or were swayed by it. The host knows what it displayed. A short `advice_lead` is a sign the
advice arrived too late to be read.

## Before a pilot starts

Write these down first, as [INTENT.md](../INTENT.md) asks:

- the decision kind and the scope
- the comparison: the same decisions before the pilot, or a group that sees no advice
- how long after a decision its outcome is followed
- the limits that stop the pilot, such as accepted recommendations whose work was later
  reopened or reverted, or a rising share of recommendations the person rejects

Keep every eligible question in the cohort, including those where Dramaturg abstained or
produced nothing.
