# Proposed lessons

When a person decides differently from the advice, that is something a playbook could
learn. `dramaturg lessons` finds those decisions in a set of scored results and groups
them into proposals for the person to review. It drafts no rule text and calls no runner.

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
a different option or source than the result holds, the command stops and names the case,
so a corrected or replaced file can never credit a person with a choice they did not make.
Score the results again against the new file first.

## What a proposal holds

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

## From a proposal to a rule

A proposal is evidence that a rule might be missing. Its status is always `proposed`, and
the [playbook](playbooks.md) loader does not accept a proposals file.

To turn one into a rule, the person it belongs to reads the supporting cases and the
counterexamples, writes the rule in their own words and adds it to a playbook as an
`approved` entry with the time they approved it. Use an `approved_at` later than the
proposal's `latest`. A historical backtest only applies a rule to questions asked at or
after its approval, so a rule can never be scored against the decisions it was learned from.

A proposal is private to the person named in `person_id`. Their decisions say nothing
about what another person or another workstream would choose. Offer a rule more widely
only after the people it would apply to have reviewed it.

## Keep the file private

The file holds case identifiers, the opaque person identifier from the decisions file and
decision times. It holds no question, answer or reason text. Treat it like the results it
was built from.
