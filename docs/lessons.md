# Proposed lessons

When a person decides differently from the advice, that is something a playbook could
learn. `dramaturg lessons` finds those decisions in a set of scored results and groups
them into proposals for the person to review. On its own it drafts no rule text and calls
no runner. With `--runner` it also [drafts the preference](#draft-the-preference-with-a-runner)
each proposal points to.

```sh
dramaturg lessons --results results --decisions decisions.json --out proposals.json
```

The command reads the results of a [backtest](../examples/backtest/README.md) or of
[recorded advice](recorded-advice.md), and the decisions file they were scored against.
It writes a [proposals file](../schemas/lessons.schema.json), or prints it when `--out` is
absent. With `--out` it only creates a new file. It never replaces an existing file, never
reads a playbook and never writes one.

## What counts as evidence

A case is examined when a person made the decision, more than one option was allowed, the
advice gave a recommendation that could be compared with the decision, and the decisions
file names the person who was asked. The file's `skipped` counts say how many results were
left out for each reason: simulated results, decisions that were not a person's, results
with no comparison, results with no scope, decisions with one allowed option, fixed-option
results that do not record how many options were allowed, results with no decision in the
file and decisions with no `asked_person_id`.

Pass the decisions file the results were scored against. When a decision in the file names
a different option or source than the result holds, or the result carries a
`decision_digest` that the decision no longer matches because the person asked or the time
changed, the command stops and names the case,
so a corrected or replaced file can never credit a person with a choice they did not make.
Score the results again against the new file first.

## What a proposal holds

A routed answer may come from a different person. The command excludes it from
the recipient's lessons and counts routed human answers under `skipped.routed`.
Cases are grouped by scope, decision kind and the person asked. Each option the person
chose against the advice becomes one proposal:

- `supporting` lists the cases where the advice recommended something else and the person
  chose this option, oldest first. `earliest` and `latest` are the first and last of them.
- `counterexamples` lists the cases in the same group where the person chose a different
  option. A rule that says "always choose this" has to survive them.
- `already_agreed` counts the cases where the advice already recommended this option.
- `examined` is the size of the group. An empty `counterexamples` list beside `examined`
  means none were found among that many cases.

For free-text answers the proposal has no `chosen_option`, and `counterexamples` is always
empty: telling which answers contradict a preference needs judgment the command does not
have.

`--min-cases N` leaves out proposals with fewer than `N` supporting cases and counts them
in `below_minimum`. The default is 1.

## Draft the preference with a runner

```sh
dramaturg lessons --results results --decisions decisions.json \
  --runner /path/to/my-runner --reasons reasons.json --out proposals.json
```

With `--runner`, the command asks the runner to state the preference behind each proposal.
It uses the same contract as [`assess`](../README.md#assess-a-case): the runner reads a
case and returns advice. The case has decision kind `lesson_draft` and one evidence item
for each of the 12 most recent supporting decisions and the 8 most recent counterexamples.
Each item says what the advice recommended and why, what the person chose, and their
stated reason when one was supplied. The runner's answer becomes the proposal's
`proposed_text`.

Give the runner as an absolute path or a command on `PATH`: it starts in a private working
directory, as it does for a backtest.

`--reasons FILE` supplies what the person said about a decision, in a
[reasons file](../schemas/reasons.schema.json): one entry per `scope`, `case_id` and
`case_revision` with the `reason` text. The host collects it. A reason is only ever shown
alongside the decisions of the person the proposal belongs to, and a reason for a decision
that is in no proposal is ignored.

The reasons file is trusted input. A reason is matched to a decision by scope, case and
revision only, and nothing in the file says who wrote it, so the command cannot check that
a reason came from the person who made the decision. Take it from the same host export as
the decisions file (for Metronome, pass `--reasons-out FILE` to
[`dramaturg-metronome-export`](../exporters/metronome/README.md#write-the-stated-reasons-file-with---reasons-out)).

The runner never receives the person's identifier, and never sees another person's
decisions or reasons.

Each proposal records how drafting went in `draft`:

| `status` | Meaning |
| --- | --- |
| `drafted` | The runner stated a preference. It is in `proposed_text`. |
| `abstained` | The runner found no consistent preference. There is no text. |
| `failed` | The call failed or returned invalid advice, or was never made. `failure` says how, and there is no text. |

A proposal is only sent to the runner when every decision shown for it carries a
`decision_digest`, which ties the result to the person asked and the time of the decision.
Without it the command cannot tell that a decisions file was changed to name someone else,
so the draft fails with `decision_not_bound` and no call is made. Results written before
the digest existed gain it when the matching backtest is run again with `--resume`.

Run records are kept apart from everything the command reads and writes. When the record
file is the decisions file, the reasons file, the output or a file in the results
directory, the command stops before any call. An existing `--out` file stops it the same
way, and so does a decision that has more than one result.

`stated_reasons` counts the shown decisions that had a stated reason, and `run_id` names
the [run record](run-records.md) of the call. Each call appends one record with command
`lessons`. A failed call is reported on standard error and does not stop the others.

`--runner-label`, `--runner-env`, `--timeout` and `--record` work as they do for `assess`,
and are only accepted with `--runner`.

Drafted text is a guess at what the decisions have in common. It can be wrong, too broad or
built on one unusual case. The status stays `proposed` whatever the runner returns.

## From a proposal to a rule

A proposal is evidence that a rule might be missing. Its status is always `proposed`, and
the [playbook](playbooks.md) loader does not accept a proposals file.

To turn one into a rule, the person it belongs to reads the supporting cases and the
counterexamples, writes the rule in their own words, or corrects the drafted text until it
says what they mean, and adds it to a playbook as an `approved` entry with the time they
approved it. Use an `approved_at` later than the
proposal's `latest`. A historical backtest only applies a rule to questions asked at or
after its approval, so a rule can never be scored against the decisions it was learned from.

A proposal is private to the person named in `person_id`. Their decisions say nothing
about what another person or another workstream would choose. Offer a rule more widely
only after the people it would apply to have reviewed it.

## Keep the file private

The file holds case identifiers, the opaque person identifier from the decisions file and
decision times. Without a runner it holds no question, answer or reason text. With a runner
it also holds the drafted text, which can restate what the advice and the person said.
Treat it like the results it was built from, and keep the reasons file as private as the
decisions it explains.
