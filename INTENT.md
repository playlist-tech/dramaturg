# Dramaturg

Dramaturg helps software teams spend less time waiting for decisions. It finds the question
holding work up, weighs the available evidence and recommends what to do next.
Over time, it helps teams identify which decisions still need a person.

The goal is faster delivery with fewer interruptions and no loss of quality. A useful
recommendation might unblock several changes. An even better outcome is a change to a rule
or an earlier step that makes the question unnecessary next time.

## A decision in practice

Four changes are waiting for access to an external service. Two can be tested with local
fixtures. One needs a live compatibility check. The fourth has no documented test plan.

Dramaturg recommends running the two offline tests, cites the relevant acceptance criteria,
identifies who can answer the access question and flags the missing test plan. The owner can
correct the grouping or accept the recommendation. Permission to use fixtures settles one
question. Each change still has its own approval and release requirements.

If the same question keeps coming up, the team can put the offline testing rule in its
planning guidance and check whether future changes get through with fewer interruptions.

## How the work is divided

- **The host** tracks work and wakes Dramaturg when something changes or a follow-up is due.
  It supplies current, authorized evidence, records open commitments and schedules the next
  check. A restart must preserve the obligation to follow up.
- **Dramaturg** assesses a scoped snapshot. It groups related blockers, ranks them by the
  work they hold up and returns a recommendation, reasons, evidence, missing facts and a
  suggested next step. It can recommend asking another owner or abstain. Run deterministic
  checks first. Call a configured reasoning tool only when the question needs judgment.
- **The host** attaches advice to the relevant request. It can present the same choice in
  a terminal, on a board or through a configured notification channel. It checks the
  recipient, revision and authority again before acting. It owns claims, limits, approvals,
  dispatch and the record of what actually happened.
- **Runners** carry out authorized work. Their results tell the host whether the blocker
  cleared, the work resumed and the change ultimately succeeded.

The assessment is stateless. A host such as Metronome can keep this loop running while
each assessment is short-lived. A person can also run a single assessment on a file.
Both paths use the same versioned case and advice formats. The choice of model, messaging
service and workflow engine belongs to the operator. Dramaturg ships no model and never
holds credentials for writing to the host or approving work.

## Learn without inheriting authority

A playbook is a set of preferences and precedents supplied through a provider. Keep an
individual's playbook private. Offer a proposed update when someone edits advice, explains
a rejection or reports an outcome. Carry only confirmed preferences into another workstream.
Promote team conventions through review. Retire temporary exceptions with the work they cover.

Preferences guide recommendations. Only an authorized person or an explicit host policy can
allow an action. A high acceptance rate, a model's confidence and a person's silence grant
no permission. Treat missing evidence and changed circumstances as reasons to reassess.

## Start small and earn each reduction in human review

Start with a read-only backtest of one recurring decision in one workstream. Reconstruct
each case using only evidence and preferences available at the time. Withhold the human
answer and subsequent events until scoring. Report exact option matches separately from
judgments about free text. Show counts for failures, abstentions and unscored cases.
Agreement measures how well the advice predicts a person's choice. Later outcomes tell
us whether that choice worked.

Next, show the recommendation before the person decides. Let them accept, edit or reject
it. Keep the ordinary decision path usable when advice is unavailable. Record corrections
and follow the work through to its outcome.

Where the evidence supports a change, a responsible owner can delegate a narrow action under
a revocable policy with explicit conditions, limits and an expiry. Prefer a deterministic
check when it can settle the question. Sample automated decisions for review and restore
human review if outcomes deteriorate or the conditions stop holding.

## How we will know it helps

Before a pilot, choose a decision kind, a comparable baseline, a follow-up window and the
quality limits that would stop the experiment. Compare similar work by risk and scope.
Include all eligible cases, even when Dramaturg abstains or nobody responds.

| Question | Evidence |
| --- | --- |
| Does work move sooner? | Median and 90th percentile time from request to decision and from blocker to resumed work. Check end-to-end delivery time and throughput for the same cohort. |
| Are people interrupted less? | Human decisions per completed change, repeat requests and the share of eligible decisions resolved without a person. Separate policy decisions from work that no longer needs a decision. |
| Is the advice useful? | How often advice was shown, accepted unchanged, edited, rejected or left unanswered. Count a shared decision once and link the affected changes separately. |
| Is the speedup safe and worth its cost? | Reopened work, reversals, defects and rollbacks within the follow-up window, plus assessment latency and cost. Report missing outcomes separately. |

Report sample sizes, denominators and the age of outstanding work. Measure actual elapsed
time even when a policy decides. Track review results on a sample after delegation.

From the first assessment, make a local, versioned run record available with the decision
kind, input and playbook revisions, runner, duration, validation result and resource usage
when known. The host links recommendations to decisions and later outcomes with scoped
identifiers. Retries must not inflate decision counts. Keep content out of telemetry.
Faster answers alone do not demonstrate faster delivery.
