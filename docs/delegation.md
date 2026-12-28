# Delegation evidence

`dramaturg delegation` says whether the evidence supports handing a narrow decision over to
a rule, and drafts that rule when it does. It grants nothing. It writes to no host and
changes no playbook. An owner reads the draft and decides.

Only local human answers can support a delegation rule. Routed human answers are
counted under `routed` in the exclusions for each evidence set. Policy settlements
count as automatic.

```sh
dramaturg delegation --results recorded-results --results backtest-results \
  --outcomes outcomes.json --out delegation.json
```

Pass `--results` once for each directory of results: the results of
[recorded advice](recorded-advice.md), and optionally those of a
[backtest](../examples/backtest/README.md). Pass the [outcomes file](outcomes.md) for the
same decisions. The command writes a [delegation file](../schemas/delegation.schema.json),
or prints it when `--out` is absent. With `--out` it only creates a new file.

## What is assessed

Each assessment covers one scope, one decision kind and one recommended option: "in this
scope, when the advice for this kind of decision recommends this option". A rule that
narrow can be checked against what people actually chose.

Only decisions a person made with more than one allowed option, and advice that named an
option, are evidence. Everything else is counted by reason in `prospective_excluded` and
`backtest_excluded`: automatic decisions, decisions of unknown source, results with no
scope, decisions with one allowed option, free-text answers, results that do not record
how many options were allowed, abstentions, results with no comparison, and recorded
advice with no `advice_lead` to show it came before the decision. Simulated results are
counted in `counterfactual` and never used.

Evidence comes in two kinds, reported apart:

- `prospective` counts decisions where the advice was recorded before the person decided.
- `backtest` counts decisions where the advice was replayed afterwards. A decision that
  has both is counted as prospective only, and `backtest_also_recorded` says how many.

Each holds `recommended`, `agreed` and `disagreed`, so every figure has its denominator.
`prospective_agreed_outcomes` says what followed the prospective decisions that agreed:
`adverse`, `clean`, `pending` and `unknown`, out of `decisions`.

Agreement means the recorded option matched the recommendation. Delegation uses neither
display receipts nor responses. A display anywhere, even in a shared inbox, cannot tell
you who saw the advice. For that question, check a response from the intended recipient
before the decision and report it [separately from agreement](responses.md).

## Check one person's evidence

Without `--decisions`, each finding covers the whole scope. A team with enough evidence
may still have too few decisions from any one owner. To split the evidence, supply the
same decisions file used for scoring.

```sh
dramaturg delegation --results recorded-results --decisions decisions.json \
  --outcomes outcomes.json --for-person owner-a --min-prospective 20
```

With `--decisions`, the file has `by_person: true` and one assessment per scope, decision
kind, recommended option and `asked_person_id`. Every threshold applies within that group.
If 25 recommendations were recorded before decisions and only five were for owner-a,
owner-a falls short of the 20 required here. Other people's agreement and clean outcomes
cannot make up the difference. Each qualifying draft carries the same person ID as its
assessment.

Omit `--for-person` to see every person. With this filter, the file records `for_person`
and includes only that person's assessments. No match yields an empty list and no draft.
The exclusion counts include `no_person` for otherwise eligible decisions without an ID
and `other_person` for those outside the filter. Zero values are omitted.

Use stable, opaque IDs of 1 to 128 letters (A–Z or a–z), digits, underscores or hyphens.
Never supply names or email addresses. The ID identifies the person asked. The host must
verify who actually decided before using these findings. For recorded advice, use
[`--match-asked-person`](recorded-advice.md) when scoring to check the intended recipient.

The command checks the source and option against the decision with the same scope, case ID
and revision before filtering. A missing or inconsistent decision stops the command and
names the case. A [decision digest](../examples/backtest/README.md#reading-the-results)
also checks the person and decision time when available. `legacy_decisions` counts included
results without that digest. For those, the original recipient and time cannot be checked
independently. Use the original export and refresh older results with `--resume` before
relying on them for a personal rule.

## Thresholds

The finding is `not_enough_evidence` unless every threshold is met. Then it is
`supports_delegation`. `reasons` lists each threshold that was missed.

| Flag | Default | Reason when missed |
| --- | --- | --- |
| `--min-decisions` | 30 | `too_few_decisions`: fewer considered decisions, prospective and backtest together |
| `--min-prospective` | 20 | `too_few_prospective`, or `no_prospective_evidence` when there are none |
| `--min-agreement` | 95 | `agreement_below_threshold` on all considered decisions, `prospective_agreement_below_threshold` on the prospective ones |
| `--min-mature` | 10 | `outcomes_immature`: fewer prospective agreed decisions whose follow-up window closed with no adverse outcome |
| `--max-adverse` | 0 | `adverse_outcomes`: more of those decisions have a linked adverse outcome |

Without `--outcomes` the reason is `outcomes_not_supplied`. Backtest evidence alone never
supports delegation, whatever its size. A pending or unobserved decision does not count as
mature, and neither does one with an adverse outcome: an adverse outcome is known as soon
as it is linked, so it says nothing about whether the follow-up window has closed. It
counts against `--max-adverse` whether or not the window has closed.

The defaults are deliberately strict. Lower them only with a reason you can state, and
keep the file: it records the thresholds that were used.

## The draft rule

A supported assessment carries a `draft_rule` with `status: "draft"`:

- `scope`, `decision_kind` and `recommended_option` say what it covers.
- `conditions` say when it applies, and `limits` say what it never covers.
- `expires_after` is how long it lasts once granted (`--expires-after`, default `720h`).
- `audit_sample_percent` is the share of delegated decisions the owner still reviews
  (`--audit-sample`, default 20).
- `restore_review_when` lists what sends every decision back to the owner.

Granting, storing, enforcing and revoking a rule belong to the owner and the host.
Dramaturg only drafts it. The [playbook](playbooks.md) loader does not accept a delegation
file.

## Keep the file private

The file holds scopes, decision kinds, option identifiers, optional recipient IDs and counts. It holds no question,
answer or reason text. Small counts can still describe a person's decisions, so treat it
like the results it was built from.
